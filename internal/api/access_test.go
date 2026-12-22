package api

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OMG-Software/OMGMedia/internal/store"
)

// held is a request that's missing its last byte.
type held struct {
	*testing.T
	conn net.Conn
	last string
}

func (c *client) hold(server *httptest.Server, method, path, kind, body string) *held {
	c.Helper()
	conn, err := net.Dial("tcp", server.Listener.Addr().String())
	if err != nil {
		c.Fatal(err)
	}
	c.Cleanup(func() { conn.Close() })
	last := len(body) - 1
	fmt.Fprintf(conn, "%s %s HTTP/1.1\r\nHost: 127.0.0.1\r\nCookie: %s=%s\r\nContent-Type: %s\r\nContent-Length: %d\r\n\r\n%s",
		method, path, cookieName, c.cookie.Value, kind, len(body), body[:last])
	return &held{c.T, conn, body[last:]}
}

func (h *held) finish() int {
	h.Helper()
	if _, err := h.conn.Write([]byte(h.last)); err != nil {
		h.Fatal(err)
	}
	answer, err := http.ReadResponse(bufio.NewReader(h.conn), nil)
	if err != nil {
		h.Fatal(err)
	}
	answer.Body.Close()
	return answer.StatusCode
}

// Holding back the end of a request must not let someone make it after they've
// lost the right to.
func TestHeldRequests(t *testing.T) {
	f := newFixture(t)
	admin := f.admin()
	server := httptest.NewServer(f.handler)
	defer server.Close()
	var eve, sam userJSON
	admin.want(201, "POST", "/api/v1/users", `{"name":"eve","password":"password2","role":"admin"}`, &eve)
	admin.want(201, "POST", "/api/v1/users", `{"name":"sam","password":"password2","role":"admin"}`, &sam)
	login := func(name string) *client {
		c := f.client()
		c.want(200, "POST", "/api/v1/login", fmt.Sprintf(`{"name":%q,"password":"password2"}`, name), nil)
		return c
	}
	gone, demoted := login("eve"), login("sam")
	user := `{"name":"mallory","password":"password2","role":"admin"}`
	byGone := gone.hold(server, "POST", "/api/v1/users", "application/json", user)
	byDemoted := demoted.hold(server, "POST", "/api/v1/users", "application/json", user)
	picture := demoted.hold(server, "PUT", "/api/v1/items/1/artwork", "image/png", "not a picture")
	time.Sleep(50 * time.Millisecond) // for the server to be waiting. If it isn't, this only proves less
	admin.want(204, "DELETE", fmt.Sprintf("/api/v1/users/%d", eve.ID), "", nil)
	admin.want(204, "PATCH", fmt.Sprintf("/api/v1/users/%d", sam.ID), `{"role":"viewer"}`, nil)
	for _, tt := range []struct {
		held *held
		want int
	}{{byGone, 401}, {byDemoted, 403}, {picture, 403}} {
		if got := tt.held.finish(); got != tt.want {
			t.Errorf("got %d, want %d", got, tt.want)
		}
	}

	// A password that an admin has set wins from one that was on its way.
	var kim userJSON
	admin.want(201, "POST", "/api/v1/users", `{"name":"kim","password":"password2","role":"viewer"}`, &kim)
	thief := login("kim")
	reset := thief.hold(server, "PUT", "/api/v1/me/password", "application/json", `{"current":"password2","password":"password9"}`)
	time.Sleep(50 * time.Millisecond)
	admin.want(204, "PATCH", fmt.Sprintf("/api/v1/users/%d", kim.ID), `{"password":"password3"}`, nil)
	if got := reset.finish(); got != 401 {
		t.Errorf("changing the password got %d", got)
	}
	f.client().want(200, "POST", "/api/v1/login", `{"name":"kim","password":"password3"}`, nil)
}

// An admin sets a new password to keep someone out. So nobody may slip in with
// the old one while that happens, and their music apps have to go too.
func TestNewPasswordKeepsPeopleOut(t *testing.T) {
	f := newFixture(t)
	admin := f.admin()
	var sam userJSON
	admin.want(201, "POST", "/api/v1/users", `{"name":"sam","password":"password0","role":"viewer"}`, &sam)
	for round := range 3 {
		old, next := fmt.Sprintf(`{"name":"sam","password":"password%d"}`, round), fmt.Sprintf(`{"password":"password%d"}`, round+1)
		c := f.client()
		c.want(200, "POST", "/api/v1/login", old, nil)
		app := c.app("sam")
		app.ask("ping")

		var tokens []*client
		var mu sync.Mutex
		var wg sync.WaitGroup
		started := make(chan bool, 100)
		for i := range 2 {
			wg.Go(func() {
				for range 8 {
					c := f.client()
					c.from = fmt.Sprintf("192.168.1.%d:5000", 50+i)
					if c.do("POST", "/api/v1/login", old).Code == 200 {
						mu.Lock()
						tokens = append(tokens, c)
						mu.Unlock()
					}
					started <- true
				}
			})
		}
		<-started
		admin.want(204, "PATCH", fmt.Sprintf("/api/v1/users/%d", sam.ID), next, nil)
		wg.Wait()
		for _, c := range append(tokens, c) {
			c.want(401, "GET", "/api/v1/me", "", nil)
		}
		app.from = fmt.Sprintf("192.168.2.%d:5000", round)
		app.refused(40, "ping")
	}
	if err := f.server.Store.AddSession(t.Context(), []byte("x"), store.User{ID: sam.ID, PasswordHash: "old"}, time.Now().Add(time.Hour)); err == nil {
		t.Error("a session was made for an old password")
	}
}

func TestLargeLogins(t *testing.T) {
	f := newFixture(t)
	f.admin()
	body := `{"name":"jo","password":"` + strings.Repeat("x", maxLogin) + `"}`
	f.client().want(413, "POST", "/api/v1/login", body, nil)
	f.client().want(413, "POST", "/api/v1/setup", body, nil)
}

// Each thing has to be looked up, so an app can't ask for any number of them.
func TestLargeRequestsFromApps(t *testing.T) {
	f := newFixture(t)
	a := f.admin().app("jo")
	a.refused(0, "search3", "query", strings.Repeat("a ", 200))
	q := url.Values{"id": {}}
	for i := range 1001 {
		q.Add("id", fmt.Sprintf("i%d", i+1))
	}
	for _, method := range []string{"star", "unstar", "scrobble"} {
		form := a.login()
		form["id"] = q["id"]
		w := a.do("POST", "/rest/"+method, form.Encode(), "Content-Type", "application/x-www-form-urlencoded")
		if e := f.decode(w).Error; e == nil || e.Code != 0 {
			t.Errorf("%s: got %s", method, w.Body)
		}
	}
}
