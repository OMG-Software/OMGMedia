package library

import "github.com/OMG-Software/OMGMedia/internal/store"

// matcher decides which known file each file on disk is, so that items keep
// their IDs when files are renamed, moved or replaced.
type matcher struct {
	known   []store.File
	byPath  map[string]*store.File
	claimed map[int64]bool
}

func newMatcher(known []store.File) *matcher {
	m := &matcher{known: known, byPath: make(map[string]*store.File, len(known)), claimed: make(map[int64]bool, len(known))}
	for i := range known {
		f := &known[i]
		// At most one present file has a path. Otherwise the newest missing
		// one is the likeliest to have come back.
		if old := m.byPath[f.Path]; old == nil || old.Missing {
			m.byPath[f.Path] = f
		}
	}
	return m
}

// at returns the known file at path, or nil.
func (m *matcher) at(path string) *store.File { return m.byPath[path] }

// claim marks f as accounted for. A nil f is allowed.
func (m *matcher) claim(f *store.File) {
	if f != nil {
		m.claimed[f.ID] = true
	}
}

func (m *matcher) unclaimed() []*store.File {
	var left []*store.File
	for i := range m.known {
		if !m.claimed[m.known[i].ID] {
			left = append(left, &m.known[i])
		}
	}
	return left
}

type match struct {
	entry entry
	file  *store.File // nil if new
}

// match pairs new and changed entries with unclaimed known files, claiming
// them. In order of preference, an entry is:
//
//  1. the file at the same path, if the content is the same;
//  2. a file that went from elsewhere, if exactly one had this content and
//     exactly one entry has it now;
//  3. the file at the same path, with new content;
//  4. new.
//
// Taking 2 before 3 is what makes renaming one file over another, or swapping
// two, follow the content.
func (m *matcher) match(entries []entry, prints map[string]string) []match {
	matches := make([]match, len(entries))
	pair := func(i int, f *store.File) {
		matches[i].file = f
		m.claim(f)
	}
	for i, e := range entries {
		matches[i].entry = e
		if f := m.at(e.path); f != nil && !m.claimed[f.ID] && f.Fingerprint == prints[e.path] {
			pair(i, f)
		}
	}

	entriesWith := map[string]int{}
	for i, e := range entries {
		if matches[i].file == nil {
			entriesWith[prints[e.path]]++
		}
	}
	filesWith := map[string][]*store.File{}
	for _, f := range m.unclaimed() {
		filesWith[f.Fingerprint] = append(filesWith[f.Fingerprint], f)
	}
	for i, e := range entries {
		print := prints[e.path]
		if matches[i].file == nil && entriesWith[print] == 1 && len(filesWith[print]) == 1 {
			pair(i, filesWith[print][0])
		}
	}

	for i, e := range entries {
		if f := m.at(e.path); matches[i].file == nil && f != nil && !m.claimed[f.ID] {
			pair(i, f)
		}
	}
	return matches
}
