package shares

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/kageroumado/piru-shares/internal/store"
)

func TestAdminStats(t *testing.T) {
	e := newEnv(t, nil)
	empty := e.adminDo("GET", "/admin/stats", "")
	want(t, "stats", empty, http.StatusOK)
	if !strings.Contains(string(empty.body), `"oldestDay":null,"newestDay":null`) || !strings.Contains(string(empty.body), `"shares":0`) {
		t.Fatalf("stats of an empty store: %s", empty.body)
	}
	c := e.anyone()
	a, b, gone := newLink(), newLink(), newLink()
	c.mustCreate(a, a.small(t), "0")
	e.clock.Advance(3 * day)
	c.mustCreate(b, b.sealed(t, 65536, snapshotJSON), "")
	c.mustCreate(gone, gone.small(t), "")
	want(t, "delete", c.delete(gone), http.StatusNoContent)
	want(t, "read", c.get(a.id), http.StatusOK)
	want(t, "conditional read", c.getIfNoneMatch(a.id, "*"), http.StatusNotModified)
	want(t, "absent read", c.get(gone.id), http.StatusNotFound)
	want(t, "wrong token", c.delete(link{id: a.id, token: make([]byte, 32)}), http.StatusUnauthorized)

	answer := e.adminDo("GET", "/admin/stats", "")
	want(t, "stats", answer, http.StatusOK)
	if got := answer.header.Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type %q", got)
	}
	var st Stats
	if err := json.Unmarshal(answer.body, &st); err != nil {
		t.Fatal(err)
	}
	if st.Release != Release || st.Shares != 2 || st.Indefinite != 1 || st.Bytes != 4125+65565 ||
		st.BySize["4125"] != 1 || st.BySize["65565"] != 1 || len(st.BySize) != 2 || st.DatabaseBytes < st.Bytes {
		t.Errorf("what is stored: %s", answer.body)
	}
	if st.OldestDay == nil || st.NewestDay == nil || *st.OldestDay != store.DayOf(t0) || *st.NewestDay != store.DayOf(t0)+3*86400 {
		t.Errorf("oldest and newest day: %s", answer.body)
	}
	if st.Created != 3 || st.Deleted != 1 || st.Read != 1 || st.NotModified != 1 || st.ViewWrites != 1 ||
		st.NotFound != 1 || st.AuthFailures != 1 || st.Takedowns != 0 || st.Errors != 0 {
		t.Errorf("counters: %s", answer.body)
	}
	for _, reason := range []string{"ip_rate", "create_rate", "create_day", "update_rate", "daily_bytes", "challenge", "pow",
		"uploads", "reads", "store_budget", "disk_floor"} {
		if n, ok := st.Refused[reason]; !ok || n != 0 {
			t.Errorf("refused[%s] = %d, %v", reason, n, ok)
		}
	}
	if len(st.Refused) != int(refusalCount)-1 {
		t.Errorf("%d refusal reasons in the stats, want %d", len(st.Refused), refusalCount-1)
	}
	want(t, "HEAD of the stats", e.adminDo("HEAD", "/admin/stats", ""), http.StatusOK)
}

func TestAdminTakedown(t *testing.T) {
	e := newEnv(t, nil)
	c := e.anyone()
	l, other := newLink(), newLink()
	c.mustCreate(l, l.small(t), "0")
	c.mustCreate(other, other.small(t), "")
	a := e.adminDo("DELETE", "/admin/s/"+l.id, "")
	if a.status != http.StatusNoContent || len(a.body) != 0 {
		t.Fatalf("takedown: %d %q", a.status, a.body)
	}
	want(t, "a read after the takedown", c.get(l.id), http.StatusNotFound)
	want(t, "the owner's update after the takedown", c.update(l, l.small(t), ""), http.StatusNotFound)
	want(t, "the other share", c.get(other.id), http.StatusOK)
	for _, path := range []string{"/admin/s/" + l.id, "/admin/s/" + newLink().id, "/admin/s/short", "/admin/s/", "/admin/s/" + other.id + "/"} {
		if a := e.adminDo("DELETE", path, ""); a.status != http.StatusNotFound || len(a.body) != 0 {
			t.Errorf("DELETE %s: %d %q, want an empty 404", path, a.status, a.body)
		}
	}
	// The id can be shared again by whoever creates it next.
	want(t, "a create over a taken-down id", c.create(l, l.small(t), ""), http.StatusCreated)
	if st, _ := e.shares.Stats(); st.Takedowns != 1 || st.Shares != 2 {
		t.Errorf("stats: %+v", st)
	}
	if n := strings.Count(e.log.String(), `msg="admin takedown"`); n != 6 {
		t.Errorf("%d takedown lines logged, want 6", n)
	}
}

func TestAdminMethodsAndPaths(t *testing.T) {
	e := newEnv(t, nil)
	l := newLink()
	e.anyone().mustCreate(l, l.small(t), "")
	for _, c := range []struct {
		method, path string
		status       int
		allow        string
	}{
		{"POST", "/admin/stats", 405, "GET, HEAD"},
		{"DELETE", "/admin/stats", 405, "GET, HEAD"},
		{"GET", "/admin/s/" + l.id, 405, "DELETE"},
		{"PUT", "/admin/s/" + l.id, 405, "DELETE"},
		{"GET", "/admin", 404, ""},
		{"GET", "/admin/", 404, ""},
		{"GET", "/admin/stats/", 404, ""},
		{"GET", "/", 404, ""},
		// The admin listener is not the service.
		{"GET", "/api/s/health", 404, ""},
		{"GET", "/api/s/" + l.id, 404, ""},
		{"GET", "/s/", 404, ""},
	} {
		a := e.adminDo(c.method, c.path, "")
		if a.status != c.status || a.header.Get("Allow") != c.allow {
			t.Errorf("%s %s: %d, Allow %q; want %d, %q", c.method, c.path, a.status, a.header.Get("Allow"), c.status, c.allow)
		}
		if a.header.Get("X-Content-Type-Options") != "nosniff" || a.header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s %s: headers %v", c.method, c.path, a.header)
		}
	}
	want(t, "the share after refused requests", e.anyone().get(l.id), http.StatusOK)
}

// The admin listener answers only to a Host that names this machine by a loopback address, so a
// web page cannot reach it through a name its author has pointed at 127.0.0.1.
func TestAdminAnswersToLoopbackHostsOnly(t *testing.T) {
	e := newEnv(t, nil)
	l := newLink()
	e.anyone().mustCreate(l, l.small(t), "")
	for _, host := range []string{"rebound.example.org", "rebound.example.org:8790", "127.0.0.1.example.org", "localhost.example.org",
		"192.0.2.1:8790", "[2001:db8::1]:8790", "0.0.0.0:8790"} {
		for _, request := range [][2]string{{"DELETE", "/admin/s/" + l.id}, {"GET", "/admin/stats"}} {
			a := e.adminDo(request[0], request[1], host)
			if a.status != http.StatusForbidden || strings.Contains(string(a.body), "shares") {
				t.Errorf("%s %s with Host %s: %d %s, want 403", request[0], request[1], host, a.status, a.body)
			}
		}
	}
	want(t, "the share after refused takedowns", e.anyone().get(l.id), http.StatusOK)
	for _, host := range []string{"127.0.0.1:8790", "127.0.0.1", "localhost:8790", "LOCALHOST", "[::1]:8790", "127.8.9.10:1"} {
		want(t, "stats with Host "+host, e.adminDo("GET", "/admin/stats", host), http.StatusOK)
	}
	for host, loopback := range map[string]bool{
		"": false, "::1": true, "[::1]": true, "[::ffff:127.0.0.1]:80": true, "localhost.": false, "127.0.0.1:": true,
		"127.1": false, "2130706433": false, "localhost:8790:1": false,
	} {
		if got := loopbackHost(host); got != loopback {
			t.Errorf("loopbackHost(%q) = %v", host, got)
		}
	}
}
