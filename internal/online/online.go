// Package online gets posters and album covers from the internet, for libraries
// where an admin has asked for them. It's the only part of the server that
// contacts anything outside the network at home.
//
// It sends as little as it can: the titles and years of films, the names of
// series, and the artists and names of albums. It sends nothing for a library
// without the tick box, nothing about what has a picture already, and never the
// same question twice without a reason.
//
//   - Albums: MusicBrainz knows them, and the Cover Art Archive has the pictures.
//   - Series: TVmaze.
//   - Films: TMDB, with a key that the admin has got there. What comes from TMDB
//     may be kept for six months at most, and goes when the key does.
//
// The database remembers what came of each question. A picture always goes
// through artwork.ImportOnline before it's kept, so that nothing reaches a
// browser or a TV as it came.
package online

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/artwork"
	"github.com/OMG-Software/OMGMedia/internal/store"
)

// Config is what a Manager needs.
type Config struct {
	Store   *store.Store
	Artwork *artwork.Cache // with a folder for Online
	KeyFile string         // for the key for TMDB
	// Quiet returns once nobody is waiting for the computer. It may be nil.
	Quiet func(context.Context) error
	// Changed is called when there's news, and says whether any picture is
	// another now. It must not block, and may be nil.
	Changed func(pictures bool)
	Log     *slog.Logger
}

const (
	day = 24 * time.Hour

	// TMDB lets nobody keep anything for more than six months. So we ask again
	// after five, and forget what we have if that hasn't worked in time.
	refreshAfter = 150 * day
	forgetAfter  = 175 * day
	askAgain     = 90 * day // about what wasn't found

	firstRetry  = time.Hour // for one question
	lastRetry   = 30 * day
	firstPause  = time.Minute      // for a service
	shortPause  = 10 * time.Second // for one that says when to come back, as MusicBrainz does when it's busy
	lastPause   = 3 * time.Hour
	manyFaults  = 5 // in a row, after which it's likely the service, and not the questions
	tidyEvery   = 6 * time.Hour
	troubleWait = 10 * time.Minute
)

// pace is how fast it all goes. Only tests have another.
type pace struct {
	settle time.Duration // the longest wait after the start, so that not all servers ask when the power comes back
	gap    float64       // times the usual time between two requests
	news   time.Duration // the least time between two calls of Changed
}

var usual = pace{settle: 30 * time.Second, gap: 1, news: 5 * time.Second}

// Manager asks for pictures, one at a time, in the background.
type Manager struct {
	Config
	ask  asker
	pace pace
	wake chan struct{} // holds one signal

	// answering is held while an answer is saved, and by whoever makes it
	// unwanted. So nothing is saved for a library just after it was unticked.
	answering sync.Mutex

	mu         sync.Mutex
	dirty      bool // the libraries may have changed
	untidy     bool // there may be pictures that nobody needs
	key        apiKey
	keyRefused bool
	turns      map[*service]*turn
	stop       context.CancelFunc // ends what's being asked now; nil if that's nothing
	trouble    string             // of our own, or ""
	clockRight bool               // as someone's certificate was valid

	// Only Run uses these.
	news, pictures bool
	told, tidied   time.Time
}

// turn says when a service may be asked next.
type turn struct {
	next   time.Time // because of the gap
	paused time.Time // until then, because something went wrong
	asked  bool      // the service itself said how long to pause
	faults int       // in a row
	last   string    // the last one, for people, or "" once it works again
}

// New makes a manager. It asks nothing before Run.
func New(c Config) *Manager {
	m := &Manager{Config: c, pace: usual, wake: make(chan struct{}, 1), dirty: true, untidy: true, turns: map[*service]*turn{}}
	m.ask = asker{client: newClient(pretend{}), wait: m.wait}
	pretendIfBuiltTo(m)
	key, err := loadKey(c.KeyFile)
	if err != nil {
		c.Log.Warn("can't use the key for TMDB, so films get no posters", "error", err)
	}
	m.key = key
	return m
}

func (m *Manager) signal() {
	select {
	case m.wake <- struct{}{}:
	default: // it will look anyway
	}
}

// Look makes the manager look at the libraries again. Call it when something in
// them has changed.
func (m *Manager) Look() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.dirty, m.untidy = true, true
	m.mu.Unlock()
	m.signal()
}

func (m *Manager) tell(pictures bool) {
	if m.Changed != nil {
		m.Changed(pictures)
	}
}

func (m *Manager) turnOf(s *service) *turn { // call it with mu held
	t := m.turns[s]
	if t == nil {
		t = &turn{}
		m.turns[s] = t
	}
	return t
}

// wait returns once a service may be asked again. It leaves a little more time
// than it has to, and not always the same.
func (m *Manager) wait(ctx context.Context, s *service) error {
	m.mu.Lock()
	t := m.turnOf(s)
	now := time.Now()
	at := now
	if t.next.After(now) {
		at = t.next
	}
	gap := float64(s.gap) * m.pace.gap
	t.next = at.Add(time.Duration(gap * (1 + rand.Float64()/2)))
	m.mu.Unlock()
	return sleep(ctx, at.Sub(now))
}

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func around(d time.Duration) time.Duration { return d + rand.N(d/5+1) }

// Run asks for pictures until ctx is cancelled.
func (m *Manager) Run(ctx context.Context) error {
	settled := time.Now()
	if m.pace.settle > 0 {
		settled = settled.Add(rand.N(m.pace.settle))
	}
	for ctx.Err() == nil {
		wait := m.turn(ctx, settled)
		if m.news && (wait > 0 || time.Since(m.told) >= m.pace.news) {
			m.tell(m.pictures)
			m.news, m.pictures, m.told = false, false, time.Now()
		}
		if wait == 0 {
			continue
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
		case <-m.wake:
		case <-timer.C:
		}
		timer.Stop()
	}
	return nil
}

// turn does the next thing that there is to do, and returns how long to wait
// before the one after it.
func (m *Manager) turn(ctx context.Context, settled time.Time) (wait time.Duration) {
	if err := m.tidy(ctx); err != nil {
		return m.fail(ctx, "look after pictures from the internet", err)
	}
	if early := time.Until(settled); early > 0 {
		return early
	}
	asked := false
	for _, kind := range []store.OnlineKind{store.OnlineFilm, store.OnlineSeries, store.OnlineAlbum} { // in turn, as there may be thousands of one
		if !m.mayAsk(kind) {
			continue
		}
		q, err := m.Store.NextOnline(ctx, kind, time.Now())
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err == nil {
			asked = true
			err = m.one(ctx, q)
		}
		if err != nil {
			return m.fail(ctx, "get a picture from the internet", err)
		}
	}
	m.mu.Lock()
	m.trouble = ""
	m.mu.Unlock()
	if asked {
		return 0
	}
	return m.idle(ctx)
}

// fail is for trouble of our own, like a full drive.
func (m *Manager) fail(ctx context.Context, what string, err error) time.Duration {
	if ctx.Err() == nil {
		m.Log.Error("couldn't "+what, "error", err)
		m.mu.Lock()
		m.news = m.news || m.trouble == ""
		m.trouble = "This server couldn't " + what + ". Its log says why."
		m.mu.Unlock()
	}
	return troubleWait
}

// idle returns how long there's nothing to do.
func (m *Manager) idle(ctx context.Context) time.Duration {
	now := time.Now()
	next := now.Add(tidyEvery)
	if due, err := m.Store.OnlineDue(ctx, now); err == nil && !due.IsZero() && due.Before(next) {
		next = due
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.turns {
		if t.paused.After(now) && t.paused.Before(next) {
			next = t.paused
		}
	}
	return max(next.Sub(now), time.Second)
}

// servicesFor says who's asked about a kind of thing.
var servicesFor = map[store.OnlineKind][]*service{
	store.OnlineAlbum: {musicBrainz, coverArt}, store.OnlineSeries: {tvMaze}, store.OnlineFilm: {tmdb},
}

func (m *Manager) mayAsk(kind store.OnlineKind) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if kind == store.OnlineFilm && (m.key == apiKey{} || m.keyRefused) {
		return false
	}
	now := time.Now()
	return !slices.ContainsFunc(servicesFor[kind], func(s *service) bool { return m.turnOf(s).paused.After(now) })
}

// tidy brings the questions up to date with the libraries, and gets rid of what
// may no longer be kept.
func (m *Manager) tidy(ctx context.Context) (err error) {
	m.mu.Lock()
	dirty, untidy := m.dirty, m.untidy || time.Since(m.tidied) >= tidyEvery
	m.dirty, m.untidy = false, false
	m.mu.Unlock()
	defer func() {
		if err != nil {
			m.mu.Lock()
			m.dirty, m.untidy = m.dirty || dirty, m.untidy || untidy
			m.mu.Unlock()
		}
	}()
	if dirty {
		if err := m.relink(ctx); err != nil {
			return err
		}
	}
	if !untidy {
		return nil
	}
	if err := m.expire(ctx); err != nil {
		return err
	}
	wanted, err := m.Store.OnlineHashes(ctx)
	if err != nil {
		return err
	}
	lost, err := m.Artwork.Keep(wanted)
	if err != nil {
		return err
	}
	if len(lost) > 0 { // such as after restoring a backup, which has none of them
		if err := m.Store.LostOnline(ctx, lost); err != nil {
			return err
		}
		m.news, m.pictures = true, true
	}
	m.tidied = time.Now()
	return nil
}

// relink works out what there is to ask about everything in the libraries.
func (m *Manager) relink(ctx context.Context) error {
	all, err := m.Store.OnlineSubjects(ctx)
	if err != nil {
		return err
	}
	var links []store.OnlineLink
	for _, o := range all {
		if k := key(o); k != o.Question {
			links = append(links, store.OnlineLink{Subject: o, Key: k})
		}
	}
	if len(links) > 0 {
		if err := m.Store.LinkOnline(ctx, links); err != nil {
			return err
		}
		m.news, m.pictures = true, true
	}
	return m.Store.TidyOnline(ctx)
}

// expire forgets what came from TMDB once it's too old, or there's no key.
func (m *Manager) expire(ctx context.Context) error {
	m.mu.Lock()
	from, to := time.Now().Add(-forgetAfter), time.Unix(1<<40, 0)
	if m.clockRight {
		to = time.Now().Add(day) // later than that, the clock was wrong when it was written down
	}
	if m.key == (apiKey{}) {
		from, to = everything()
	}
	m.mu.Unlock()
	forgot, err := m.Store.ForgetOnline(ctx, store.OnlineFilm, from, to)
	if forgot {
		m.news, m.pictures = true, true
	}
	return err
}

// everything returns a time between which there's nothing, for ForgetOnline.
func everything() (from, to time.Time) { return time.Unix(1, 0), time.Unix(0, 0) }

// one asks one question, and saves what comes of it. Its error is trouble of our
// own.
func (m *Manager) one(ctx context.Context, q store.OnlineQuestion) error {
	asking, cancel := context.WithCancel(ctx)
	defer cancel()
	m.mu.Lock()
	m.stop = cancel
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.stop = nil
		m.mu.Unlock()
	}()
	if m.Quiet != nil {
		if err := m.Quiet(asking); err != nil {
			return unless(asking, err)
		}
	}
	// Whoever changes their mind from here on uses stop.
	if wanted, err := m.Store.OnlineWanted(asking, q.ID); err != nil || !wanted {
		return unless(asking, err)
	}
	m.mu.Lock()
	key := m.key
	m.mu.Unlock()
	if q.Kind == store.OnlineFilm && key == (apiKey{}) {
		return nil
	}

	answer, err := m.answer(asking, q, key)
	if p, ok := errors.AsType[*problem](err); ok {
		return m.putOff(ctx, asking, q, p)
	}
	if err != nil {
		return unless(asking, err)
	}
	m.answering.Lock()
	defer m.answering.Unlock()
	if asking.Err() != nil {
		return nil // and the picture that was just saved may be tidied away
	}
	wanted, err := m.Store.AnswerOnline(asking, q.ID, answer, time.Now())
	if err != nil {
		return unless(asking, err)
	}
	m.news, m.pictures = true, m.pictures || answer.Hash != q.Hash
	if !wanted || q.Hash != "" && q.Hash != answer.Hash {
		m.mu.Lock()
		m.untidy = true
		m.mu.Unlock()
	}
	return nil
}

// unless returns err, or nil if it's only because we stopped.
func unless(stopped context.Context, err error) error {
	if stopped.Err() != nil {
		return nil
	}
	return err
}

func (m *Manager) answer(ctx context.Context, q store.OnlineQuestion, key apiKey) (store.OnlineAnswer, error) {
	c, v, err := m.ask.find(ctx, q, key)
	if err != nil {
		return store.OnlineAnswer{}, err
	}
	m.worked(servicesFor[q.Kind][0])
	switch v {
	case unsure:
		return store.OnlineAnswer{State: store.OnlineUnsure, Again: time.Now().Add(around(askAgain))}, nil
	case certain:
		if c.picture == "" {
			break
		}
		data, err := m.ask.fetch(ctx, q.Kind, c)
		if err != nil {
			return store.OnlineAnswer{}, err
		}
		if data == nil {
			break
		}
		from := servicesFor[q.Kind][len(servicesFor[q.Kind])-1]
		m.worked(from)
		jpeg, err := m.Artwork.ImportOnline(ctx, data)
		if errors.Is(err, artwork.ErrNotPicture) {
			return store.OnlineAnswer{}, &problem{from: from, text: "What " + from.name + " sent isn't a picture.", status: http.StatusUnsupportedMediaType}
		}
		if err != nil {
			return store.OnlineAnswer{}, err
		}
		hash, err := m.Artwork.Online.Save(jpeg)
		if err != nil {
			return store.OnlineAnswer{}, err
		}
		found := store.OnlineAnswer{State: store.OnlineFound, Hash: hash}
		if q.Kind == store.OnlineFilm {
			found.Again = time.Now().Add(refreshAfter + rand.N(14*day))
		}
		return found, nil
	}
	return store.OnlineAnswer{State: store.OnlineNone, Again: time.Now().Add(around(askAgain))}, nil
}

func (m *Manager) worked(s *service) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.clockRight = true
	t := m.turnOf(s)
	t.faults, t.last, t.paused = 0, "", time.Time{}
}

// putOff is for when there was no good answer. If that's likely to go for every
// question, the service is left alone for a while.
func (m *Manager) putOff(ctx, asking context.Context, q store.OnlineQuestion, p *problem) error {
	if asking.Err() != nil {
		return nil
	}
	m.Log.Info("couldn't get a picture from the internet", "kind", q.Kind, "problem", p.text)
	m.mu.Lock()
	t := m.turnOf(p.from)
	m.news = m.news || t.last != p.text
	t.last = p.text
	switch {
	case p.from == tmdb && p.refused():
		m.keyRefused = true
	case p.passing() || t.faults >= manyFaults:
		first := firstPause
		if t.asked = p.wait > 0; t.asked {
			first = shortPause
		}
		pause := min(first<<min(t.faults, 10), lastPause)
		t.paused = time.Now().Add(max(around(pause), p.wait))
	}
	t.faults++
	m.mu.Unlock()
	if p.passing() {
		return nil
	}
	again := around(min(firstRetry<<(2*min(q.Attempts, 10)), lastRetry))
	m.news = true
	return m.Store.PutOffOnline(ctx, q.ID, p.text, time.Now().Add(again))
}

// interrupt stops what's being asked now, and has pictures that nobody needs
// deleted. It's asked again if it's still wanted. Call it once the store knows,
// with answering held.
func (m *Manager) interrupt() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.untidy = true
	if m.stop != nil {
		m.stop()
	}
}

// SetLibrary says whether pictures for a library may come from the internet. If
// not, nothing more is asked for it from now on, and those that it had go.
func (m *Manager) SetLibrary(ctx context.Context, libraryID int64, on bool) error {
	m.answering.Lock()
	defer m.answering.Unlock()
	if err := m.Store.SetOnlinePictures(ctx, libraryID, on); err != nil {
		return err
	}
	if !on {
		m.interrupt()
	}
	m.Look()
	m.tell(!on)
	return nil
}

// Refuse records that the picture that a question led to is wrong.
func (m *Manager) Refuse(ctx context.Context, id int64) error {
	m.answering.Lock()
	defer m.answering.Unlock()
	if err := m.Store.RefuseOnline(ctx, id); err != nil {
		return err
	}
	m.interrupt()
	m.signal()
	m.tell(true)
	return nil
}

// Again asks a question again, even if a user refused what it led to.
func (m *Manager) Again(ctx context.Context, id int64) error {
	return m.retry(m.Store.AskOnline(ctx, id))
}

// AgainFor asks again about everything in a library that came to nothing.
func (m *Manager) AgainFor(ctx context.Context, libraryID int64) error {
	return m.retry(m.Store.AskAgain(ctx, libraryID))
}

// retry ends the pauses that we made up ourselves, as someone may just have put
// things right.
func (m *Manager) retry(err error) error {
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.keyRefused = false
	for _, t := range m.turns {
		if !t.asked {
			t.paused = time.Time{}
		}
	}
	m.mu.Unlock()
	m.signal()
	m.tell(false)
	return nil
}

// KeyError is why a key can't be used, for people.
type KeyError string

func (e KeyError) Error() string { return string(e) }

// SetKey asks TMDB whether a key is any good, and keeps it if so.
func (m *Manager) SetKey(ctx context.Context, text string) error {
	key, ok := readKey(text)
	if !ok {
		return KeyError("That isn't a key from TMDB. Copy the API key or the API read access token from your account's settings there.")
	}
	values := url.Values{}
	key.add(values)
	_, err := m.ask.get(ctx, tmdb, url.URL{Scheme: "https", Host: "api.themoviedb.org", Path: "/3/authentication", RawQuery: values.Encode()}, key.token(), false)
	if p, ok := errors.AsType[*problem](err); ok {
		if p.refused() {
			return KeyError("TMDB doesn't accept this key. Was all of it copied?")
		}
		return KeyError("The key couldn't be tested, so it wasn't saved. " + p.text)
	}
	if err != nil {
		return err
	}
	m.answering.Lock()
	defer m.answering.Unlock()
	if err := saveKey(m.KeyFile, key); err != nil {
		return err
	}
	m.worked(tmdb)
	m.mu.Lock()
	m.key, m.keyRefused = key, false
	m.mu.Unlock()
	m.signal()
	m.tell(false)
	return nil
}

// RemoveKey forgets the key, and with it all that came from TMDB.
func (m *Manager) RemoveKey(ctx context.Context) error {
	m.answering.Lock()
	defer m.answering.Unlock()
	if err := os.Remove(m.KeyFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	m.mu.Lock()
	m.key, m.keyRefused = apiKey{}, false
	*m.turnOf(tmdb) = turn{next: m.turnOf(tmdb).next}
	m.mu.Unlock()
	m.interrupt()
	from, to := everything()
	if _, err := m.Store.ForgetOnline(ctx, store.OnlineFilm, from, to); err != nil {
		return err
	}
	m.signal()
	m.tell(true)
	return nil
}

// Status is how things are going, for an admin.
type Status struct {
	Key      bool     // there's one for TMDB
	Problems []string // whatever is wrong now
}

// Status returns how things are going.
func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := Status{Key: m.key != apiKey{}}
	if m.trouble != "" {
		s.Problems = append(s.Problems, m.trouble)
	}
	if m.keyRefused {
		s.Problems = append(s.Problems, "TMDB doesn't accept the key any more.")
	}
	for _, by := range []*service{tmdb, tvMaze, musicBrainz, coverArt} {
		t := m.turnOf(by)
		if t.last != "" && !(by == tmdb && m.keyRefused) && !slices.Contains(s.Problems, t.last) {
			s.Problems = append(s.Problems, t.last)
		}
	}
	return s
}
