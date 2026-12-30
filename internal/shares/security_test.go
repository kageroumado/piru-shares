package shares

// Adversarial tests: each claim the README's "What the server sees" and "Limits" sections make
// has a test here that tries to break it over real HTTP.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kageroumado/piru-shares/internal/store"
	"github.com/kageroumado/piru-shares/wire"
)

// exchange sends request, then body, on a connection of its own and returns everything the
// server answers until it closes the connection. The request must ask for that (Connection:
// close) or be one the server refuses without reading its body.
func (e *env) exchange(request string, body []byte) string {
	e.t.Helper()
	conn, err := net.Dial("tcp", e.srv.Listener.Addr().String())
	if err != nil {
		e.t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := conn.Write(append([]byte(request), body...)); err != nil {
		e.t.Fatal(err)
	}
	answered, err := io.ReadAll(conn)
	if err != nil && len(answered) == 0 {
		e.t.Fatalf("reading the answer: %v", err)
	}
	return string(answered)
}

var dateLine = regexp.MustCompile(`(?m)^Date: [^\r\n]*\r\n`)

// answerTo sends a request's head on a connection of its own, and no body, and returns the
// answer's status and whether it says the connection ends with it.
func (e *env) answerTo(head string) (status int, closes bool) {
	e.t.Helper()
	conn, err := net.Dial("tcp", e.srv.Listener.Addr().String())
	if err != nil {
		e.t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := conn.Write([]byte(head)); err != nil {
		e.t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		e.t.Fatalf("no answer to a request whose body has not arrived: %v", err)
	}
	resp.Body.Close()
	return resp.StatusCode, resp.Close
}

// undated is a raw answer without its Date header, the one line that differs between two
// answers a second apart.
func undated(raw string) string { return dateLine.ReplaceAllString(raw, "") }

func statusOf(t *testing.T, raw string) int {
	t.Helper()
	fields := strings.Fields(raw)
	if len(fields) < 2 {
		t.Fatalf("not an HTTP answer: %q", raw)
	}
	n, err := strconv.Atoi(fields[1])
	if err != nil {
		t.Fatalf("not an HTTP answer: %q", raw)
	}
	return n
}

// An id that never existed, one whose lifetime ran out, one nobody opened for 30 days, one its
// owner revoked and one the operator took down answer the same bytes, before and after the
// janitor has removed their rows: headers included, apart from Date. Nobody can tell from an
// answer which of them an id is.
func TestGoneIDsAreIndistinguishable(t *testing.T) {
	e := newEnv(t, nil)
	c := e.anyone()
	never, timed, idle, revoked, taken := newLink(), newLink(), newLink(), newLink(), newLink()
	c.mustCreate(timed, timed.small(t), "3600")
	c.mustCreate(idle, idle.small(t), "0")
	c.mustCreate(revoked, revoked.small(t), "0")
	c.mustCreate(taken, taken.small(t), "86400")
	want(t, "the owner's delete", c.delete(revoked), http.StatusNoContent)
	if a := e.adminDo("DELETE", "/admin/s/"+taken.id, ""); a.status != http.StatusNoContent {
		t.Fatalf("takedown: %d", a.status)
	}
	e.clock.Advance(31 * day)

	gone := map[string]link{"never existed": never, "expired": timed, "idle for 30 days": idle, "revoked": revoked, "taken down": taken}
	requests := map[string]func(l link) string{
		"GET": func(l link) string {
			return e.exchange("GET /api/s/"+l.id+" HTTP/1.1\r\nHost: shares.example.org\r\nConnection: close\r\n\r\n", nil)
		},
		"HEAD": func(l link) string {
			return e.exchange("HEAD /api/s/"+l.id+" HTTP/1.1\r\nHost: shares.example.org\r\nConnection: close\r\n\r\n", nil)
		},
		"conditional GET": func(l link) string {
			return e.exchange("GET /api/s/"+l.id+" HTTP/1.1\r\nHost: shares.example.org\r\nIf-None-Match: *\r\nConnection: close\r\n\r\n", nil)
		},
		"the owner's DELETE": func(l link) string {
			return e.exchange("DELETE /api/s/"+l.id+" HTTP/1.1\r\nHost: shares.example.org\r\nAuthorization: "+l.bearer()+"\r\nConnection: close\r\n\r\n", nil)
		},
		"the owner's PUT": func(l link) string {
			return e.exchange("PUT /api/s/"+l.id+" HTTP/1.1\r\nHost: shares.example.org\r\nAuthorization: "+l.bearer()+
				"\r\nContent-Length: 4125\r\nConnection: close\r\n\r\n", l.small(t))
		},
	}
	// What a 404 is, spelled out once: no body, no type, and the headers every answer has.
	const expected = "HTTP/1.1 404 Not Found\r\n" +
		"Cache-Control: no-store\r\n" +
		"Content-Security-Policy: " + contentSecurityPolicy + "\r\n" +
		"Cross-Origin-Opener-Policy: same-origin\r\n" +
		"Cross-Origin-Resource-Policy: same-origin\r\n" +
		"Referrer-Policy: no-referrer\r\n" +
		"X-Content-Type-Options: nosniff\r\n" +
		"X-Robots-Tag: noindex, nofollow, noarchive\r\n" +
		"Content-Length: 0\r\n" +
		"Connection: close\r\n\r\n"
	// Each kind of request is compared with the answer an id that never existed gets.
	reference := map[string]string{}
	for request, send := range requests {
		reference[request] = undated(send(never))
	}
	if reference["GET"] != expected {
		t.Fatalf("a 404 is\n%q\nwant\n%q", reference["GET"], expected)
	}
	check := func(when string) {
		for request, send := range requests {
			for what, l := range gone {
				raw := send(l)
				if !strings.Contains(raw, "\r\nDate: ") {
					t.Errorf("%s, %s of an id that %s: no Date header in %q", when, request, what, raw)
				}
				if got := undated(raw); got != reference[request] || statusOf(t, raw) != http.StatusNotFound {
					t.Errorf("%s, %s of an id that %s answered\n%q\nwant\n%q", when, request, what, got, reference[request])
				}
			}
		}
		// An id of the wrong shape reads as one that is not there.
		for _, id := range []string{"short", never.id + "A", "has.a.dot.in.it."} {
			if got := undated(requests["GET"](link{id: id})); got != expected {
				t.Errorf("%s, GET of the malformed id %q answered\n%q", when, id, got)
			}
		}
	}
	check("before the janitor ran")
	swept, err := e.shares.Sweep()
	if err != nil || swept.Timed != 1 || swept.Idle != 1 {
		t.Fatalf("sweep: %+v, %v", swept, err)
	}
	if tot, _ := e.store.Totals(); tot.Shares != 0 {
		t.Fatalf("%d shares left after the sweep", tot.Shares)
	}
	check("after the janitor ran")
}

// Reading a share writes to the database at most once per UTC day, and only for a share that
// ends when idle: the first view of a day moves its day forward, and every other read, 304s
// included, writes nothing. The server keeps no count of views and no time of one.
func TestOneWriteADay(t *testing.T) {
	e := newEnv(t, func(l *Limits) { l.RequestsPerMinute = 10000 })
	c := e.anyone()
	idle, fixed := newLink(), newLink()
	tag := c.mustCreate(idle, idle.small(t), "0").header.Get("ETag")
	c.mustCreate(fixed, fixed.small(t), "31536000")

	reads := func(l link, etag string) {
		t.Helper()
		for i := 0; i < 8; i++ {
			want(t, "read", c.get(l.id), http.StatusOK)
			want(t, "conditional read", c.getIfNoneMatch(l.id, etag), http.StatusNotModified)
			want(t, "HEAD", c.do("HEAD", "/api/s/"+l.id, nil, nil), http.StatusOK)
			want(t, "read of an absent id", c.get(newLink().id), http.StatusNotFound)
		}
	}
	base := e.changes()
	// The day of creation is already recorded.
	reads(idle, tag)
	if got := e.changes(); got != base {
		t.Fatalf("%d writes for reads on the day of creation, want 0", got-base)
	}
	// The next day: one write for the first read, none after.
	e.clock.Advance(day)
	want(t, "the first read of the next day", c.get(idle.id), http.StatusOK)
	if got := e.changes(); got != base+1 {
		t.Fatalf("%d writes for the first read of a day, want 1", got-base)
	}
	reads(idle, tag)
	if got := e.changes(); got != base+1 {
		t.Fatalf("%d writes after a day of reads, want 1", got-base)
	}
	// A 304 is a view too: it moves the day, once.
	e.clock.Advance(day)
	a := c.getIfNoneMatch(idle.id, tag)
	want(t, "a conditional read on the third day", a, http.StatusNotModified)
	if got, wantEnd := intHeader(t, a, headerIdleExpires), store.DayOf(e.now())+2592000; got != wantEnd {
		t.Fatalf("%s %d after a 304 on a new day, want %d", headerIdleExpires, got, wantEnd)
	}
	if got := e.changes(); got != base+2 {
		t.Fatalf("%d writes after a 304 on a new day, want 2", got-base)
	}
	reads(idle, tag)
	// Many first reads at once still make one write.
	e.clock.Advance(day)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.get(idle.id)
		}()
	}
	wg.Wait()
	if got := e.changes(); got != base+3 {
		t.Fatalf("%d writes after 16 reads at once on a new day, want 3", got-base)
	}
	// A share with a fixed lifetime is never written by a read, on any day.
	fixedTag := c.get(fixed.id).header.Get("ETag")
	for i := 0; i < 5; i++ {
		e.clock.Advance(day)
		reads(fixed, fixedTag)
	}
	if got := e.changes(); got != base+3 {
		t.Fatalf("%d writes after reads of a share with a fixed lifetime, want 3", got-base)
	}
	if st, _ := e.shares.Stats(); st.ViewWrites != 3 {
		t.Fatalf("%d view writes counted, want 3", st.ViewWrites)
	}
	// The 304 on the third day kept the share alive: it is day 9, 30 days after creation is
	// long gone for a share nobody opened, and this one was opened on day 4.
	e.clock.Advance(24 * day)
	want(t, "29 days after the last view", c.get(idle.id), http.StatusOK)
}

// A blob is one of three lengths and starts with the version byte. Anything else is refused,
// by its declared length before a byte of it is read and by its real length when it declares
// none, and nothing is stored.
func TestOnlyWireBlobsAreStored(t *testing.T) {
	e := newEnv(t, func(l *Limits) {
		l.PoWBits, l.CreatesPerHour, l.CreatesPerDay, l.BytesPerDay = 0, 1000, 1000, 1<<30
	})
	c := e.anyone()
	headers := func(l link) map[string]string {
		return map[string]string{"If-None-Match": "*", "Authorization": l.bearer()}
	}
	for _, size := range []int{0, 1, 29, 4096, 4124, 4126, 8192, 16384, 16412, 16414, 65536, 65564} {
		l := newLink()
		body := make([]byte, size)
		if size > 0 {
			body[0] = wire.Version
		}
		if a := c.do("PUT", "/api/s/"+l.id, headers(l), body); a.status != http.StatusBadRequest {
			t.Errorf("a declared %d-byte body: %d %s, want 400", size, a.status, a.body)
		}
		if a := c.send(e.srv.URL, "PUT", "/api/s/"+l.id, headers(l), body, -1); a.status != http.StatusBadRequest {
			t.Errorf("a %d-byte body without a length: %d %s, want 400", size, a.status, a.body)
		}
	}
	for _, size := range []int{65566, 65565 + 4096, 1 << 20} {
		l := newLink()
		body := make([]byte, size)
		body[0] = wire.Version
		if a := c.do("PUT", "/api/s/"+l.id, headers(l), body); a.status != http.StatusRequestEntityTooLarge {
			t.Errorf("a declared %d-byte body: %d %s, want 413", size, a.status, a.body)
		}
		if a := c.send(e.srv.URL, "PUT", "/api/s/"+l.id, headers(l), body, -1); a.status != http.StatusRequestEntityTooLarge {
			t.Errorf("a %d-byte body without a length: %d %s, want 413", size, a.status, a.body)
		}
	}
	for _, version := range []byte{0x00, 0x02, 0x7b, 0xff} {
		for _, size := range wire.Buckets {
			l := newLink()
			body := make([]byte, size+wire.Overhead)
			body[0] = version
			a := c.do("PUT", "/api/s/"+l.id, headers(l), body)
			if a.status != http.StatusBadRequest || !strings.Contains(a.errorText(), "version byte") {
				t.Errorf("a %d-byte body starting with %#02x: %d %s, want 400", len(body), version, a.status, a.body)
			}
		}
	}
	// The same rules hold for an owner's update.
	l := newLink()
	blob := l.small(t)
	want(t, "create", c.do("PUT", "/api/s/"+l.id, headers(l), blob), http.StatusCreated)
	for name, body := range map[string][]byte{
		"a short body":         blob[:4124],
		"a long body":          append(bytes.Clone(blob), 0),
		"another version byte": append([]byte{0x02}, blob[1:]...),
		"no body":              {},
	} {
		if a := c.update(l, body, ""); a.status != http.StatusBadRequest {
			t.Errorf("an update with %s: %d %s, want 400", name, a.status, a.body)
		}
	}
	if a := c.update(l, make([]byte, 65566), ""); a.status != http.StatusRequestEntityTooLarge {
		t.Errorf("an oversized update: %d, want 413", a.status)
	}
	if a := c.get(l.id); !bytes.Equal(a.body, blob) {
		t.Fatal("a refused update changed the blob")
	}
	if tot, _ := e.store.Totals(); tot.Shares != 1 || tot.Bytes != 4125 {
		t.Fatalf("stored %d shares, %d bytes; want the one accepted", tot.Shares, tot.Bytes)
	}
	// A body without a length is charged as the largest until it has arrived, then as itself.
	chunked := newLink()
	a := c.send(e.srv.URL, "PUT", "/api/s/"+chunked.id, headers(chunked), chunked.small(t), -1)
	want(t, "a good body without a length", a, http.StatusCreated)
}

// A request whose body is longer than the length it declared stores the declared length and no
// more: the rest is never read as part of the blob.
func TestBodyLongerThanDeclared(t *testing.T) {
	e := newEnv(t, func(l *Limits) { l.PoWBits = 0 })
	l := newLink()
	blob := l.small(t)
	extra := append(bytes.Repeat([]byte{0xee}, 64), "\r\n\r\n"...)
	raw := e.exchange("PUT /api/s/"+l.id+" HTTP/1.1\r\nHost: shares.example.org\r\nIf-None-Match: *\r\n"+
		"Authorization: "+l.bearer()+"\r\nContent-Length: 4125\r\n\r\n", append(bytes.Clone(blob), extra...))
	if statusOf(t, raw) != http.StatusCreated {
		t.Fatalf("answered %q", raw)
	}
	// What followed the body is not a request, and the connection ends there.
	if !strings.Contains(raw, "HTTP/1.1 400 Bad Request") {
		t.Errorf("the bytes after the declared body were not refused: %q", raw)
	}
	a := e.anyone().get(l.id)
	if a.status != http.StatusOK || !bytes.Equal(a.body, blob) {
		t.Fatalf("stored %d bytes, want the 4125 declared", len(a.body))
	}
	if tot, _ := e.store.Totals(); tot.Bytes != 4125 {
		t.Fatalf("%d bytes stored", tot.Bytes)
	}
}

// A request that will be refused is answered from its headers, at once: the server does not
// wait for the body, and the handler never reads it.
func TestRefusalsDoNotReadTheBody(t *testing.T) {
	e := newEnv(t, func(l *Limits) { l.UpdatesPerHour = 1 })
	c := e.anyone()
	l, absent := newLink(), newLink()
	c.mustCreate(l, l.small(t), "")
	want(t, "the one update of the hour", c.update(l, l.small(t), ""), http.StatusOK)
	fresh := newLink()
	proof := c.proof(fresh.id)
	wrong := 0
	for wire.CheckPoW(proof[headerPoWChallenge], fresh.id, strconv.Itoa(wrong), testBits) {
		wrong++
	}
	create := "If-None-Match: *\r\nAuthorization: " + fresh.bearer() + "\r\n"
	for name, c2 := range map[string]struct {
		id, headers string
		length      int
		status      int
	}{
		"a malformed id":                {"nope", create, 4125, 400},
		"no token":                      {fresh.id, "", 4125, 401},
		"a create with another's token": {fresh.id, "If-None-Match: *\r\nAuthorization: " + l.bearer() + "\r\n", 4125, 403},
		"a length that is no blob's":    {fresh.id, create, 5000, 400},
		"a length past the largest":     {fresh.id, create, 65566, 413},
		"a bad lifetime":                {fresh.id, create + headerTTL + ": 12\r\n", 4125, 400},
		"a create without a token":      {fresh.id, "If-None-Match: *\r\n", 4125, 401},
		"no proof of work":              {fresh.id, create, 4125, 400},
		"a wrong solution": {fresh.id, create + headerPoWChallenge + ": " + proof[headerPoWChallenge] + "\r\n" +
			headerPoWSolution + ": " + strconv.Itoa(wrong) + "\r\n", 4125, 400},
		"an update without a token":     {l.id, "Authorization: Bearer\r\n", 4125, 401},
		"an update with a wrong token":  {l.id, "Authorization: " + absent.bearer() + "\r\n", 4125, 401},
		"an update of an absent id":     {absent.id, "Authorization: " + absent.bearer() + "\r\n", 4125, 404},
		"an update past the hour's":     {l.id, "Authorization: " + l.bearer() + "\r\n", 4125, 429},
		"a method that is not allowed":  {l.id, "", 4125, 405},
		"a delete with a declared body": {absent.id, "Authorization: " + absent.bearer() + "\r\n", 4125, 404},
	} {
		method := "PUT"
		switch name {
		case "a method that is not allowed":
			method = "POST"
		case "a delete with a declared body":
			method = "DELETE"
		}
		// No body follows: an answer can only come from the headers.
		started := time.Now()
		status, closes := e.answerTo(method + " /api/s/" + c2.id + " HTTP/1.1\r\nHost: shares.example.org\r\n" + c2.headers +
			"Content-Length: " + strconv.Itoa(c2.length) + "\r\n\r\n")
		if status != c2.status {
			t.Errorf("%s: %d, want %d", name, status, c2.status)
		}
		if !closes {
			t.Errorf("%s: the connection stays open with a body unread", name)
		}
		if took := time.Since(started); took > 3*time.Second {
			t.Errorf("%s: answered after %v", name, took)
		}
	}
	if held := e.shares.uploads.holding(); held != 0 {
		t.Fatalf("%d upload bytes reserved by refused requests", held)
	}
}

// A create needs a proof of work for its own id against a challenge this process minted less
// than 120 s ago. One solution buys one create.
func TestProofOfWork(t *testing.T) {
	e := newEnv(t, func(l *Limits) { l.CreatesPerHour, l.CreatesPerDay = 4, 3 })
	c := e.anyone()
	attempt := func(l link, proof map[string]string) answer {
		t.Helper()
		h := map[string]string{"If-None-Match": "*", "Authorization": l.bearer()}
		for name, value := range proof {
			h[name] = value
		}
		return c.do("PUT", "/api/s/"+l.id, h, l.small(t))
	}
	refused := func(what string, a answer, text string) {
		t.Helper()
		if a.status != http.StatusBadRequest || a.errorText() != text {
			t.Errorf("%s: %d %s, want 400 %q", what, a.status, a.body, text)
		}
	}
	first := newLink()
	proof := c.proof(first.id)
	challenge, solution := proof[headerPoWChallenge], proof[headerPoWSolution]

	refused("no proof", attempt(newLink(), nil), errChallenge)
	refused("a solution without a challenge", attempt(first, map[string]string{headerPoWSolution: solution}), errChallenge)
	refused("a challenge without a solution", attempt(first, map[string]string{headerPoWChallenge: challenge}), errChallenge)
	refused("a challenge sent twice", attempt(first, map[string]string{headerPoWChallenge: challenge, headerPoWChallenge + "+": challenge, headerPoWSolution: solution}), errChallenge)
	refused("a challenge nobody minted", attempt(first, map[string]string{headerPoWChallenge: wire.Encode(make([]byte, challengeLen)), headerPoWSolution: solution}), errChallenge)
	refused("a challenge that is not base64url", attempt(first, map[string]string{headerPoWChallenge: "challenge", headerPoWSolution: solution}), errChallenge)

	// A challenge with its expiry moved a day out no longer carries this server's MAC.
	raw, _ := wire.Decode(challenge)
	later := bytes.Clone(raw)
	later[5]++
	forged := wire.Encode(later)
	refused("a challenge with a later expiry", attempt(first, map[string]string{
		headerPoWChallenge: forged, headerPoWSolution: wire.SolvePoW(forged, first.id, testBits),
	}), errChallenge)

	// A solution that falls short, or is not written as digits.
	short := 0
	for wire.CheckPoW(challenge, first.id, strconv.Itoa(short), testBits) {
		short++
	}
	for _, bad := range []string{strconv.Itoa(short), "", "+" + solution, "0x10", "1e3", strings.Repeat("9", 21)} {
		a := attempt(first, map[string]string{headerPoWChallenge: challenge, headerPoWSolution: bad})
		if bad == "" {
			refused("an empty solution", a, errChallenge)
		} else {
			refused(fmt.Sprintf("the solution %q", bad), a, errProofOfWork)
		}
	}

	// The solution for one id is not a solution for another.
	second := newLink()
	for wire.CheckPoW(challenge, second.id, solution, testBits) {
		second = newLink()
	}
	want(t, "the create the solution was found for", attempt(first, proof), http.StatusCreated)
	refused("the same solution for a second id", attempt(second, proof), errProofOfWork)
	// For its own id it can be sent again, and finds the id taken.
	want(t, "the same solution for the same id", attempt(first, proof), http.StatusConflict)

	// None of the refusals above spent the address's creates: of the hour's four, the first
	// create and the one that found its id taken spent two, and two are left.
	want(t, "a second create", c.create(second, second.small(t), ""), http.StatusCreated)

	// A challenge is good until the second it expires.
	third := newLink()
	old := c.proof(third.id)
	e.clock.Advance(119 * time.Second)
	e.clock.Advance(time.Second)
	refused("a challenge 120 s old", attempt(third, old), errChallenge)
	e.clock.Advance(-time.Second)
	want(t, "a challenge 119 s old", attempt(third, old), http.StatusCreated)

	// Another process, which a restart is, has another key: its challenges mean nothing here.
	other := newEnv(t, nil)
	foreign := newLink()
	refused("a challenge from before a restart", attempt(foreign, other.anyone().proof(foreign.id)), errChallenge)

	st, err := e.shares.Stats()
	if err != nil {
		t.Fatal(err)
	}
	if st.Refused["challenge"] != 10 || st.Refused["pow"] != 6 || st.Created != 3 {
		t.Errorf("refusals counted: challenge %d, pow %d; created %d", st.Refused["challenge"], st.Refused["pow"], st.Created)
	}
}

// With -pow-bits 0 a create needs no proof, and proof headers are not read.
func TestProofOfWorkOff(t *testing.T) {
	e := newEnv(t, func(l *Limits) { l.PoWBits = 0 })
	c := e.anyone()
	a := c.do("GET", "/api/s/challenge", nil, nil)
	if a.status != http.StatusOK || !strings.Contains(string(a.body), `"bits":0`) {
		t.Fatalf("challenge with proof of work off: %d %s", a.status, a.body)
	}
	if h := c.do("GET", "/api/s/health", nil, nil); !strings.Contains(string(h.body), `"powBits":0`) {
		t.Fatalf("health: %s", h.body)
	}
	l := newLink()
	h := map[string]string{"If-None-Match": "*", "Authorization": l.bearer()}
	want(t, "a create without proof", c.do("PUT", "/api/s/"+l.id, h, l.small(t)), http.StatusCreated)
	l = newLink()
	h = map[string]string{"If-None-Match": "*", "Authorization": l.bearer(), headerPoWChallenge: "x", headerPoWSolution: "y"}
	want(t, "a create with proof headers nobody reads", c.do("PUT", "/api/s/"+l.id, h, l.small(t)), http.StatusCreated)
}

// stalledCreate starts a create from ip whose body never arrives, and returns once its bytes
// are reserved in the upload pool. A negative length sends none.
func stalledCreate(t *testing.T, e *env, ip string, length int64) {
	t.Helper()
	l := newLink()
	pr, pw := io.Pipe()
	t.Cleanup(func() { pw.Close() })
	req, _ := http.NewRequest("PUT", e.srv.URL+"/api/s/"+l.id, pr)
	req.ContentLength = length
	req.Header.Set("If-None-Match", "*")
	req.Header.Set("Authorization", l.bearer())
	req.Header.Set(proxyHeader, ip)
	before := e.shares.uploads.holding()
	go func() {
		resp, err := (&http.Client{}).Do(req)
		if err == nil {
			resp.Body.Close()
		}
	}()
	deadline := time.Now().Add(2 * time.Second)
	for e.shares.uploads.holding() == before {
		if time.Now().After(deadline) {
			t.Fatal("the slow upload was never reserved")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A body that never arrives holds only its reservation in the upload pool, capped per address
// and in bytes, and only until its read deadline. It stores nothing and costs its sender's day
// nothing.
func TestSlowUploadsAreBounded(t *testing.T) {
	e := newEnvBehind(t, func(l *Limits) {
		l.PoWBits = 0
		l.UploadsPerIP = 1
		l.UploadGrace = 800 * time.Millisecond
		l.UploadMinRate = 1 << 30 // every deadline is the grace alone
		l.UploadBudget = wire.MaxWire + 4125 + 4124
		l.HeavyWait = 100 * time.Millisecond
		l.CreatesPerDay = 2
	}, true)
	a, b := e.at("192.0.2.1"), e.at("198.51.100.2")
	create := func(c caller) answer {
		l := newLink()
		return c.do("PUT", "/api/s/"+l.id, map[string]string{"If-None-Match": "*", "Authorization": l.bearer()}, l.small(t))
	}
	stalledCreate(t, e, "192.0.2.1", 4125)
	refused := create(a)
	if refused.status != http.StatusServiceUnavailable || refused.header.Get("Retry-After") != "5" || refused.errorText() != "busy" {
		t.Fatalf("a second upload from the same address: %d %s, want 503 busy", refused.status, refused.body)
	}
	want(t, "a read from the address holding an upload", a.get(newLink().id), http.StatusNotFound)
	want(t, "an upload from another address", create(b), http.StatusCreated)
	// A body without a length reserves the largest blob's bytes; with the pool's room taken by
	// the two slow uploads, nothing more fits.
	stalledCreate(t, e, "203.0.113.3", -1)
	want(t, "an upload past the pool", create(b), http.StatusServiceUnavailable)
	// The read deadline ends both slow uploads and frees their bytes.
	deadline := time.Now().Add(5 * time.Second)
	for e.shares.uploads.holding() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("slow uploads still hold %d bytes past their deadline", e.shares.uploads.holding())
		}
		time.Sleep(20 * time.Millisecond)
	}
	// The stalled create and the refused one gave the address's day back: both of its two
	// creates are still there.
	want(t, "a create once the slow upload ended", create(a), http.StatusCreated)
	want(t, "the address's second create of the day", create(a), http.StatusCreated)
	want(t, "the address's third create of the day", create(a), http.StatusTooManyRequests)
	if tot, _ := e.store.Totals(); tot.Shares != 3 {
		t.Fatalf("%d shares stored, want the three that arrived", tot.Shares)
	}
	st, _ := e.shares.Stats()
	if st.Refused["uploads"] != 2 || st.Refused["create_day"] != 1 {
		t.Errorf("refusals counted: %v", st.Refused)
	}
}

// A body that stops halfway is answered 400 at its deadline, and nothing of it is stored.
func TestTruncatedUpload(t *testing.T) {
	e := newEnv(t, func(l *Limits) {
		l.PoWBits = 0
		l.UploadGrace = 300 * time.Millisecond
		l.UploadMinRate = 1 << 30
	})
	l := newLink()
	started := time.Now()
	raw := e.exchange("PUT /api/s/"+l.id+" HTTP/1.1\r\nHost: shares.example.org\r\nIf-None-Match: *\r\n"+
		"Authorization: "+l.bearer()+"\r\nContent-Length: 4125\r\n\r\n", l.small(t)[:2000])
	if statusOf(t, raw) != http.StatusBadRequest || !strings.Contains(raw, "unreadable body") {
		t.Fatalf("answered %q", raw)
	}
	if took := time.Since(started); took < 250*time.Millisecond || took > 5*time.Second {
		t.Errorf("answered after %v, want the 300 ms deadline", took)
	}
	want(t, "a read of the id", e.anyone().get(l.id), http.StatusNotFound)
	if tot, _ := e.store.Totals(); tot.Shares != 0 {
		t.Fatal("a truncated body was stored")
	}
}

// Without -client-ip-header the caller is the socket peer, whatever headers it sends: changing
// X-Forwarded-For or CF-Connecting-IP buys no new budget.
func TestAddressHeadersAreIgnoredByDefault(t *testing.T) {
	e := newEnv(t, func(l *Limits) { l.PoWBits, l.CreatesPerHour = 0, 2 })
	create := func(headers map[string]string) answer {
		l := newLink()
		h := map[string]string{"If-None-Match": "*", "Authorization": l.bearer()}
		for name, value := range headers {
			h[name] = value
		}
		return e.anyone().do("PUT", "/api/s/"+l.id, h, l.small(t))
	}
	want(t, "first", create(map[string]string{"X-Forwarded-For": "192.0.2.1"}), http.StatusCreated)
	want(t, "second", create(map[string]string{"CF-Connecting-IP": "192.0.2.2"}), http.StatusCreated)
	for i, headers := range []map[string]string{
		{"X-Forwarded-For": "192.0.2.3"}, {"CF-Connecting-IP": "192.0.2.4"}, {"X-Real-IP": "192.0.2.5"},
		{"Forwarded": "for=192.0.2.6"}, {"True-Client-IP": "192.0.2.7"}, nil,
	} {
		a := create(headers)
		if a.status != http.StatusTooManyRequests {
			t.Errorf("create %d with %v: %d, want 429", i+3, headers, a.status)
		}
	}
	if st, _ := e.shares.Stats(); st.ClientIPHeaderUnread != 0 {
		t.Errorf("%d unread headers counted with no header configured", st.ClientIPHeaderUnread)
	}
}

// With -client-ip-header the caller is the last address of that header, the one the nearest
// proxy wrote: what a client puts before it is not read. An IPv6 caller is its /48, an
// IPv4-mapped address is the IPv4 address, and a request without a readable header is counted
// and falls back to the socket peer.
func TestClientAddressHeader(t *testing.T) {
	e := newEnvBehind(t, func(l *Limits) { l.PoWBits, l.CreatesPerHour = 0, 1 }, true)
	create := func(c caller, extra map[string]string) int {
		l := newLink()
		h := map[string]string{"If-None-Match": "*", "Authorization": l.bearer()}
		for name, value := range extra {
			h[name] = value
		}
		return c.do("PUT", "/api/s/"+l.id, h, l.small(t)).status
	}
	for _, step := range []struct {
		what   string
		ip     string
		extra  map[string]string
		status int
	}{
		{"an address's first create", "192.0.2.1", nil, 201},
		{"its second", "192.0.2.1", nil, 429},
		{"the same address behind one a client wrote", "203.0.113.50, 192.0.2.1", nil, 429},
		{"the same address behind a header line a client wrote", "203.0.113.51", map[string]string{proxyHeader + "+": "192.0.2.1"}, 429},
		{"the same address, IPv4-mapped", "::ffff:192.0.2.1", nil, 429},
		{"the same address with spaces", "  192.0.2.1  ", nil, 429},
		{"the same address in another header", "192.0.2.1", map[string]string{"X-Forwarded-For": "203.0.113.52"}, 429},
		{"another address written last", "192.0.2.1, 198.51.100.1", nil, 201},
		{"an IPv6 address", "2001:db8:1:2::3", nil, 201},
		{"another address of its /48", "2001:db8:1:ffff::9", nil, 429},
		{"an address of another /48", "2001:db8:2::1", nil, 201},
		{"an address with a zone", "fe80::1%eth0", nil, 201},
		{"the same address with another zone", "fe80::1%eth1", nil, 429},
	} {
		if got := create(e.at(step.ip), step.extra); got != step.status {
			t.Errorf("%s (%s): %d, want %d", step.what, step.ip, got, step.status)
		}
	}
	// Without a readable header the caller is the socket peer: one budget for all of them.
	if got := create(e.anyone(), nil); got != 201 {
		t.Errorf("a request without the header: %d, want 201", got)
	}
	for _, garbage := range []string{"not an address", "192.0.2.300", "192.0.2.9:443", "[2001:db8::1]:443", "192.0.2.9, "} {
		if got := create(e.at(garbage), nil); got != 429 {
			t.Errorf("a request with the header %q: %d, want 429 as the socket peer", garbage, got)
		}
	}
	if st, _ := e.shares.Stats(); st.ClientIPHeaderUnread != 6 {
		t.Errorf("%d unread headers counted, want 6", st.ClientIPHeaderUnread)
	}
}

// An address's network, the IPv4 /24 or the IPv6 /40, gets four times an address's budget, so
// many addresses of one network do not multiply it.
func TestNetworkBudgets(t *testing.T) {
	e := newEnvBehind(t, func(l *Limits) { l.PoWBits, l.CreatesPerHour = 0, 1 }, true)
	create := func(ip string) int {
		l := newLink()
		h := map[string]string{"If-None-Match": "*", "Authorization": l.bearer()}
		return e.at(ip).do("PUT", "/api/s/"+l.id, h, l.small(t)).status
	}
	for i := 1; i <= 4; i++ {
		if got := create(fmt.Sprintf("192.0.2.%d", i)); got != 201 {
			t.Fatalf("address %d of the /24: %d, want 201", i, got)
		}
	}
	if got := create("192.0.2.5"); got != 429 {
		t.Errorf("a fifth address of the /24: %d, want 429", got)
	}
	if got := create("192.0.3.1"); got != 201 {
		t.Errorf("an address of the next /24: %d, want 201", got)
	}
	for i := 1; i <= 4; i++ {
		if got := create(fmt.Sprintf("2001:db8:%x::1", i)); got != 201 {
			t.Fatalf("/48 number %d of the /40: %d, want 201", i, got)
		}
	}
	if got := create("2001:db8:ff::1"); got != 429 {
		t.Errorf("a fifth /48 of the /40: %d, want 429", got)
	}
	if got := create("2001:db8:100::1"); got != 201 {
		t.Errorf("a /48 of the next /40: %d, want 201", got)
	}
	// The key of each kind of address.
	for ip, keys := range map[string]ipKeys{
		"192.0.2.77":         {narrow: "192.0.2.77", wide: "192.0.2.0/24"},
		"::ffff:192.0.2.77":  {narrow: "192.0.2.77", wide: "192.0.2.0/24"},
		"2001:db8:12:34::5":  {narrow: "2001:db8:12::/48", wide: "2001:db8::/40"},
		"2001:db8:ab12::1":   {narrow: "2001:db8:ab12::/48", wide: "2001:db8:ab00::/40"},
		"fe80::1%en0":        {narrow: "fe80::/48", wide: "fe80::/40"},
		"not an address":     {narrow: "invalid", wide: "invalid"},
		"127.0.0.1":          {narrow: "127.0.0.1", wide: "127.0.0.0/24"},
		"[2001:db8::1]:8080": {narrow: "invalid", wide: "invalid"},
	} {
		r, _ := http.NewRequest("GET", "/", nil)
		r.RemoteAddr = "not an address"
		r.Header.Set(proxyHeader, ip)
		if got := e.shares.clientKeys(r); got != keys {
			t.Errorf("%s: keys %+v, want %+v", ip, got, keys)
		}
	}
	r, _ := http.NewRequest("GET", "/", nil)
	r.RemoteAddr = "[2001:db8:5:6::7]:55555"
	if got := e.shares.clientKeys(r); got.narrow != "2001:db8:5::/48" {
		t.Errorf("a socket peer's key: %+v", got)
	}
}

// Each of an address's limits refuses with 429 and the seconds until it has room again, and
// counts the refusal.
func TestRateLimits(t *testing.T) {
	t.Run("requests a minute", func(t *testing.T) {
		e := newEnv(t, func(l *Limits) { l.RequestsPerMinute = 6 })
		c := e.anyone()
		for i := 0; i < 6; i++ {
			want(t, "a request within the burst", c.do("GET", "/api/s/health", nil, nil), http.StatusOK)
		}
		a := c.get(newLink().id)
		if a.status != http.StatusTooManyRequests || a.header.Get("Retry-After") != "10" || a.errorText() != "rate limited" {
			t.Fatalf("the seventh request: %d %s, Retry-After %q", a.status, a.body, a.header.Get("Retry-After"))
		}
		// The viewer's files are served from memory and spend none of it.
		for i := 0; i < 20; i++ {
			want(t, "the page", c.do("GET", "/s/", nil, nil), http.StatusOK)
		}
		e.clock.Advance(10 * time.Second)
		want(t, "a request ten seconds later", c.do("GET", "/api/s/health", nil, nil), http.StatusOK)
		want(t, "the next", c.do("GET", "/api/s/health", nil, nil), http.StatusTooManyRequests)
		if st, _ := e.shares.Stats(); st.Refused["ip_rate"] != 2 {
			t.Errorf("refusals counted: %v", st.Refused)
		}
	})
	t.Run("creates an hour", func(t *testing.T) {
		e := newEnv(t, func(l *Limits) { l.PoWBits = 0 })
		c := e.anyone()
		create := func() answer { l := newLink(); return c.create(l, l.small(t), "") }
		for i := 0; i < 10; i++ {
			want(t, "a create within the hour's ten", create(), http.StatusCreated)
		}
		a := create()
		if a.status != http.StatusTooManyRequests || a.header.Get("Retry-After") != "360" {
			t.Fatalf("the eleventh create: %d, Retry-After %q; want 429 and 360", a.status, a.header.Get("Retry-After"))
		}
		e.clock.Advance(6 * time.Minute)
		want(t, "a create six minutes later", create(), http.StatusCreated)
		want(t, "the next", create(), http.StatusTooManyRequests)
	})
	t.Run("creates a day", func(t *testing.T) {
		e := newEnv(t, func(l *Limits) { l.PoWBits, l.CreatesPerHour = 0, 1000 })
		c := e.anyone()
		create := func() answer { l := newLink(); return c.create(l, l.small(t), "") }
		for i := 0; i < 30; i++ {
			want(t, "a create within the day's thirty", create(), http.StatusCreated)
		}
		a := create()
		// t0 is 52,000 s before the next midnight (UTC).
		if a.status != http.StatusTooManyRequests || a.header.Get("Retry-After") != "52000" {
			t.Fatalf("the 31st create: %d, Retry-After %q; want 429 and 52000", a.status, a.header.Get("Retry-After"))
		}
		e.clock.Advance(52000 * time.Second)
		want(t, "a create after midnight", create(), http.StatusCreated)
		if st, _ := e.shares.Stats(); st.Refused["create_day"] != 1 {
			t.Errorf("refusals counted: %v", st.Refused)
		}
	})
	t.Run("updates an hour", func(t *testing.T) {
		e := newEnv(t, func(l *Limits) { l.PoWBits = 0 })
		c := e.anyone()
		l := newLink()
		c.mustCreate(l, l.small(t), "")
		for i := 0; i < 60; i++ {
			want(t, "an update within the hour's sixty", c.update(l, l.small(t), ""), http.StatusOK)
		}
		a := c.update(l, l.small(t), "")
		if a.status != http.StatusTooManyRequests || a.header.Get("Retry-After") != "60" {
			t.Fatalf("the 61st update: %d, Retry-After %q; want 429 and 60", a.status, a.header.Get("Retry-After"))
		}
		// A request with a wrong token is refused before it can spend the owner's updates.
		e.clock.Advance(time.Minute)
		stranger := link{id: l.id, token: make([]byte, 32)}
		for i := 0; i < 5; i++ {
			want(t, "a stranger's update", c.update(stranger, l.small(t), ""), http.StatusUnauthorized)
		}
		want(t, "the owner's update a minute later", c.update(l, l.small(t), ""), http.StatusOK)
		if st, _ := e.shares.Stats(); st.Refused["update_rate"] != 1 {
			t.Errorf("refusals counted: %v", st.Refused)
		}
	})
}

// An address may add 4 MiB to storage in a UTC day: a create is charged its blob, an update
// what it grows by, and a request that stores nothing is charged nothing.
func TestDailyBytes(t *testing.T) {
	e := newEnv(t, func(l *Limits) {
		l.PoWBits, l.CreatesPerHour, l.CreatesPerDay, l.UpdatesPerHour = 0, 1000, 1000, 1000
		l.BytesPerDay = 65565 + 16413 + 4125
	})
	c := e.anyone()
	a, b := newLink(), newLink()
	c.mustCreate(a, a.sealed(t, 65536, snapshotJSON), "")
	c.mustCreate(b, b.small(t), "")
	// 16,413 bytes of the day are left. A create over an id that is taken stores nothing and
	// is charged nothing.
	for i := 0; i < 3; i++ {
		want(t, "a create over a live id", c.create(a, a.small(t), ""), http.StatusConflict)
	}
	// An update that does not grow is free, however often.
	for i := 0; i < 20; i++ {
		want(t, "an update of the same size", c.update(a, a.sealed(t, 65536, snapshotJSON), ""), http.StatusOK)
		want(t, "an update of the same size", c.update(b, b.small(t), ""), http.StatusOK)
	}
	// Growing from 4,125 to 16,413 bytes costs 12,288.
	want(t, "an update that grows", c.update(b, b.sealed(t, 16384, snapshotJSON), ""), http.StatusOK)
	extra := newLink()
	refused := c.create(extra, extra.sealed(t, 16384, snapshotJSON), "")
	if refused.status != http.StatusTooManyRequests || refused.header.Get("Retry-After") != "52000" {
		t.Fatalf("a create past the day's bytes: %d, Retry-After %q", refused.status, refused.header.Get("Retry-After"))
	}
	grow := c.update(b, b.sealed(t, 65536, snapshotJSON), "")
	want(t, "an update growing past the day's bytes", grow, http.StatusTooManyRequests)
	// 4,125 bytes are left: the smallest blob fits, once.
	want(t, "a create that fits what is left", c.create(extra, extra.small(t), ""), http.StatusCreated)
	more := newLink()
	want(t, "a create with nothing left", c.create(more, more.small(t), ""), http.StatusTooManyRequests)
	// Shrinking gives nothing back, and reads and deletes are never charged.
	want(t, "an update that shrinks", c.update(a, a.small(t), ""), http.StatusOK)
	want(t, "a create after a shrink", c.create(more, more.small(t), ""), http.StatusTooManyRequests)
	want(t, "a read", c.get(a.id), http.StatusOK)
	want(t, "a delete", c.delete(b), http.StatusNoContent)
	e.clock.Advance(52000 * time.Second)
	want(t, "a create after midnight", c.create(more, more.sealed(t, 65536, snapshotJSON), ""), http.StatusCreated)
	if st, _ := e.shares.Stats(); st.Refused["daily_bytes"] != 4 {
		t.Errorf("refusals counted: %v", st.Refused)
	}
}

// The database never grows past its budget and the disk never fills past its floor: a create
// or a growing update is refused with 503, a check that cannot be made refuses too, and
// reading, replacing and deleting what is stored go on working.
func TestStoreBudgetAndDiskFloor(t *testing.T) {
	const budget = 256 << 10
	e := newEnv(t, func(l *Limits) {
		l.PoWBits, l.CreatesPerHour, l.CreatesPerDay, l.StoreBudget = 0, 1000, 1000, budget
	})
	c := e.anyone()
	var stored []link
	var refused answer
	for i := 0; i < 20; i++ {
		l := newLink()
		a := c.create(l, l.sealed(t, 65536, snapshotJSON), "")
		if a.status != http.StatusCreated {
			refused = a
			break
		}
		stored = append(stored, l)
	}
	if refused.status != http.StatusServiceUnavailable || refused.header.Get("Retry-After") != "300" || refused.errorText() != "storage is full" {
		t.Fatalf("a create past the store budget: %d %s, Retry-After %q", refused.status, refused.body, refused.header.Get("Retry-After"))
	}
	if len(stored) == 0 || len(stored) > 3 {
		t.Fatalf("%d blobs of 64 KiB stored under a 256 KiB budget", len(stored))
	}
	if used, _ := e.store.Used(); used > budget {
		t.Fatalf("the database holds %d bytes, past its budget of %d", used, budget)
	}
	l := stored[0]
	want(t, "a read with the store full", c.get(l.id), http.StatusOK)
	want(t, "an update of the same size with the store full", c.update(l, l.sealed(t, 65536, snapshotJSON), ""), http.StatusOK)
	want(t, "a delete with the store full", c.delete(stored[len(stored)-1]), http.StatusNoContent)
	if st, _ := e.shares.Stats(); st.Refused["store_budget"] != 1 {
		t.Errorf("refusals counted: %v", st.Refused)
	}

	var mu sync.Mutex
	free, failing := int64(10<<30), false
	e2 := newEnv(t, func(l *Limits) { l.PoWBits = 0 })
	e2.shares.free = func() (int64, error) {
		mu.Lock()
		defer mu.Unlock()
		if failing {
			return 0, errors.New("statfs failed")
		}
		return free, nil
	}
	c = e2.anyone()
	small := newLink()
	want(t, "a create with room on disk", c.create(small, small.small(t), ""), http.StatusCreated)
	mu.Lock()
	free = e2.shares.lim.MinFreeBytes + 4124
	mu.Unlock()
	l = newLink()
	a := c.create(l, l.small(t), "")
	if a.status != http.StatusServiceUnavailable || a.header.Get("Retry-After") != "300" {
		t.Fatalf("a create that would leave less than the floor: %d", a.status)
	}
	want(t, "an update that grows below the floor", c.update(small, small.sealed(t, 16384, snapshotJSON), ""), http.StatusServiceUnavailable)
	want(t, "an update of the same size below the floor", c.update(small, small.small(t), ""), http.StatusOK)
	mu.Lock()
	free = e2.shares.lim.MinFreeBytes + 4125
	mu.Unlock()
	want(t, "a create that leaves exactly the floor", c.create(l, l.small(t), ""), http.StatusCreated)
	mu.Lock()
	failing = true
	mu.Unlock()
	l = newLink()
	want(t, "a create with the disk check failing", c.create(l, l.small(t), ""), http.StatusServiceUnavailable)
	want(t, "a read with the disk check failing", c.get(small.id), http.StatusOK)
	st, _ := e2.shares.Stats()
	if st.Refused["disk_floor"] != 3 || st.Shares != 2 {
		t.Errorf("refusals counted: %v; %d shares", st.Refused, st.Shares)
	}
}

// The defaults bound memory, and are the numbers the README gives.
func TestDefaultLimits(t *testing.T) {
	l := DefaultLimits()
	if l.UploadBudget > 8<<20 || int64(l.ReadConcurrency)*wire.MaxWire > 16<<20 || l.UploadsPerIP > 4 || l.ReadsPerIP > 32 {
		t.Fatalf("memory limits drifted: %+v", l)
	}
	if l.PoWBits != 16 || l.ChallengeTTL != 120*time.Second || l.DefaultTTL != 30*day || l.MinTTL != time.Hour ||
		l.MaxTTL != 365*day || !l.AllowIndefinite || l.IdleTTL != 30*day || l.RequestsPerMinute != 300 ||
		l.CreatesPerHour != 10 || l.CreatesPerDay != 30 || l.UpdatesPerHour != 60 || l.BytesPerDay != 4<<20 ||
		l.StoreBudget != 512<<20 || l.MinFreeBytes != 4<<30 {
		t.Fatalf("protocol limits drifted: %+v", l)
	}
	// The largest body's deadline: 5 s and its length at 16 KiB a second.
	if got := l.UploadGrace + time.Duration(wire.MaxWire)*time.Second/time.Duration(l.UploadMinRate); got > 10*time.Second {
		t.Fatalf("the largest body may take %v", got)
	}
}

func (s *slots) tryAcquire(weight int64, keys ...slotCap) (func(), bool) {
	return s.acquire(context.Background(), 0, weight, keys...)
}

func waitQueued(t *testing.T, s *slots, n int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		s.mu.Lock()
		queued := len(s.queue)
		s.mu.Unlock()
		if queued == n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d waiters queued, want %d", queued, n)
		}
		time.Sleep(time.Millisecond)
	}
}

// The pools: a total, a cap per key, a short queue per key, and waiters served in order.
func TestSlots(t *testing.T) {
	s := newSlots(10)
	a := slotCap{key: "a", cap: 2}
	r1, ok1 := s.tryAcquire(4, a)
	r2, ok2 := s.tryAcquire(4, a)
	if !ok1 || !ok2 || s.holding() != 8 {
		t.Fatalf("two holders of 4 in a pool of 10: %v %v, holding %d", ok1, ok2, s.holding())
	}
	if _, ok := s.tryAcquire(1, a); ok {
		t.Fatal("a third holder under a cap of two")
	}
	if _, ok := s.tryAcquire(3, slotCap{key: "b", cap: 2}); ok {
		t.Fatal("3 more in a pool of 10 holding 8")
	}
	r3, ok := s.tryAcquire(2, slotCap{key: "b", cap: 2})
	if !ok || s.holding() != 10 {
		t.Fatal("2 more in a pool of 10 holding 8")
	}
	// A waiter gets the room a release makes, and a release counts once.
	got := make(chan func(), 1)
	go func() {
		release, ok := s.acquire(context.Background(), 5*time.Second, 4, slotCap{key: "c", cap: 1})
		if ok {
			got <- release
		}
	}()
	waitQueued(t, s, 1)
	r1()
	r1()
	r4 := <-got
	if s.holding() != 10 {
		t.Fatalf("holding %d after a waiter took a released slot", s.holding())
	}
	// A waiter gives up when its request ends.
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan bool, 1)
	go func() {
		_, ok := s.acquire(ctx, 5*time.Second, 4, slotCap{key: "d", cap: 1})
		done <- ok
	}()
	waitQueued(t, s, 1)
	cancel()
	if <-done {
		t.Fatal("a waiter whose request ended was granted")
	}
	waitQueued(t, s, 0)
	// One key queues at most maxQueuedPerKey waiters; the next is refused at once.
	for i := 0; i < maxQueuedPerKey; i++ {
		go s.acquire(context.Background(), time.Second, 4, slotCap{key: "e", cap: 9})
	}
	waitQueued(t, s, maxQueuedPerKey)
	started := time.Now()
	if _, ok := s.acquire(context.Background(), 5*time.Second, 4, slotCap{key: "e", cap: 9}); ok || time.Since(started) > time.Second {
		t.Fatal("a waiter past its key's queue was not refused at once")
	}
	// A waiter blocked by its own cap does not hold up the one behind it.
	waitQueued(t, s, 0)
	r2()
	r3()
	r4()
	if s.holding() != 0 || len(s.keys) != 0 {
		t.Fatalf("holding %d under %d keys after every release", s.holding(), len(s.keys))
	}
	one := slotCap{key: "f", cap: 1}
	hold, _ := s.tryAcquire(1, one)
	go s.acquire(context.Background(), 2*time.Second, 1, one)
	waitQueued(t, s, 1)
	if release, ok := s.tryAcquire(1, slotCap{key: "g", cap: 1}); !ok {
		t.Fatal("a waiter behind one blocked by its own cap was not served")
	} else {
		release()
	}
	hold()
}

// The reads' pool refuses with 503 when it is full, and every read gives its slot back.
func TestReadPool(t *testing.T) {
	e := newEnv(t, func(l *Limits) { l.ReadConcurrency, l.ReadsPerIP, l.HeavyWait = 2, 1, 50*time.Millisecond })
	c := e.anyone()
	l := newLink()
	c.mustCreate(l, l.small(t), "")
	for i := 0; i < 10; i++ {
		want(t, "a read", c.get(l.id), http.StatusOK)
	}
	if held := e.shares.reads.holding(); held != 0 {
		t.Fatalf("%d read slots held after the reads ended", held)
	}
	// With the address's one slot taken, its next read waits HeavyWait and is refused.
	release, ok := e.shares.reads.tryAcquire(1, ipCaps(ipKeys{narrow: "127.0.0.1", wide: "127.0.0.0/24"}, 1)...)
	if !ok {
		t.Fatal("no slot")
	}
	a := c.get(l.id)
	if a.status != http.StatusServiceUnavailable || a.header.Get("Retry-After") != "5" {
		t.Fatalf("a read past the address's slots: %d", a.status)
	}
	release()
	want(t, "a read once the slot is back", c.get(l.id), http.StatusOK)
	if st, _ := e.shares.Stats(); st.Refused["reads"] != 1 {
		t.Errorf("refusals counted: %v", st.Refused)
	}
}

// The server keeps and tells the time of a write to the hour, as the sealed session does: a
// later visitor learns from no header, no stored column, no stats count and no log line the
// minute a share was made or replaced.
func TestWritesAreKnownToTheHour(t *testing.T) {
	e := newEnv(t, nil)
	owner, visitor := e.anyone(), e.anyone()
	midnight := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC).Unix()
	at := func(h, m, s int64) int64 { return midnight + h*3600 + m*60 + s }
	const month = int64(2592000)
	made := at(14, 37, 12)
	e.advanceTo(made)

	fixed, idle, twin := newLink(), newLink(), newLink()
	blob := fixed.small(t)
	created := owner.mustCreate(fixed, blob, "")
	owner.mustCreate(idle, idle.small(t), "0")
	if got := intHeader(t, created, headerUpdated); got != at(14, 0, 0) {
		t.Fatalf("a create at 14:37:12 answers %s %d, want 14:00:00 (%d)", headerUpdated, got, at(14, 0, 0))
	}
	if got := intHeader(t, created, headerExpires); got != at(15, 0, 0)+month {
		t.Fatalf("a create at 14:37:12 for 30 days answers %s %d, want 15:00:00 thirty days on (%d)", headerExpires, got, at(15, 0, 0)+month)
	}

	// The entity tag is the blob's alone: the same bytes under another id, made in another
	// hour, carry the same one.
	tag := `"` + wire.Encode(sha256Of(blob)[:12]) + `"`
	if created.header.Get("ETag") != tag {
		t.Fatalf("the entity tag %s is not the blob's hash %s", created.header.Get("ETag"), tag)
	}
	e.advanceTo(at(15, 20, 3))
	if a := owner.mustCreate(twin, blob, "7200"); a.header.Get("ETag") != tag {
		t.Fatalf("the same blob under another id an hour later: entity tag %s, want %s", a.header.Get("ETag"), tag)
	}

	// What a visitor is told, and what it is never told.
	seconds := []int64{made, made + month, at(15, 20, 3), at(15, 20, 3) + 7200}
	told := func(what string, a answer) {
		t.Helper()
		if a.header.Get("Last-Modified") != "" {
			t.Errorf("%s: Last-Modified %q", what, a.header.Get("Last-Modified"))
		}
		for name, values := range a.header {
			if name == "Date" {
				continue
			}
			for _, v := range values {
				for _, sec := range seconds {
					if strings.Contains(v, strconv.FormatInt(sec, 10)) {
						t.Errorf("%s: %s %q holds the second of a write", what, name, v)
					}
				}
			}
		}
		for _, name := range []string{headerUpdated, headerExpires} {
			if v := a.header.Get(name); v != "" && intHeader(t, a, name)%3600 != 0 {
				t.Errorf("%s: %s %s is not a whole hour", what, name, v)
			}
		}
		if v := a.header.Get(headerIdleExpires); v != "" && intHeader(t, a, headerIdleExpires)%86400 != 0 {
			t.Errorf("%s: %s %s is not a midnight", what, headerIdleExpires, v)
		}
	}
	read := visitor.get(fixed.id)
	want(t, "read", read, http.StatusOK)
	told("read", read)
	if got := intHeader(t, read, headerUpdated); got != at(14, 0, 0) {
		t.Fatalf("read: %s %d, want 14:00:00", headerUpdated, got)
	}
	told("conditional read", visitor.getIfNoneMatch(fixed.id, tag))
	told("HEAD", visitor.do("HEAD", "/api/s/"+fixed.id, nil, nil))
	told("read of the idle-ended share", visitor.get(idle.id))
	told("read of the twin", visitor.get(twin.id))
	told("the page", visitor.do("GET", "/s/"+fixed.id, nil, nil))
	told("an asset", visitor.do("GET", "/s/assets/app.js", nil, nil))

	// An update moves the hour only when the hour has changed.
	for _, u := range []struct {
		h, m, s int64
		hour    int64
	}{
		{15, 52, 40, at(15, 0, 0)},
		{15, 59, 59, at(15, 0, 0)},
		{16, 0, 0, at(16, 0, 0)},
		{16, 37, 12, at(16, 0, 0)},
	} {
		e.advanceTo(at(u.h, u.m, u.s))
		if e.now() != u.hour {
			seconds = append(seconds, e.now())
		}
		a := owner.update(fixed, fixed.small(t), "")
		want(t, "update", a, http.StatusOK)
		told("update", a)
		read := visitor.get(fixed.id)
		told("read after an update", read)
		if intHeader(t, a, headerUpdated) != u.hour || intHeader(t, read, headerUpdated) != u.hour {
			t.Fatalf("an update at %02d:%02d:%02d: %s %s, read as %s, want %d", u.h, u.m, u.s,
				headerUpdated, a.header.Get(headerUpdated), read.header.Get(headerUpdated), u.hour)
		}
		if got := intHeader(t, read, headerExpires); got != at(15, 0, 0)+month {
			t.Fatalf("an update without a lifetime moved the end to %d", got)
		}
	}
	// A lifetime named on an update ends on a whole hour too.
	e.advanceTo(at(17, 12, 40))
	seconds = append(seconds, e.now(), e.now()+7200)
	a := owner.update(fixed, fixed.small(t), "7200")
	told("update with a lifetime", a)
	if got := intHeader(t, a, headerExpires); got != at(20, 0, 0) {
		t.Fatalf("an update at 17:12:40 for two hours ends at %d, want 20:00:00 (%d)", got, at(20, 0, 0))
	}

	// What is stored: every integer column but the blob's size is a whole hour, and the day
	// a share was made is a midnight.
	db, err := sql.Open("sqlite", "file:"+filepath.Join(e.dir, "shares.db")+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var columns []string
	info, err := db.Query(`SELECT name FROM pragma_table_info('shares') WHERE type = 'INTEGER' AND name != 'size_bytes'`)
	if err != nil {
		t.Fatal(err)
	}
	for info.Next() {
		var name string
		if err := info.Scan(&name); err != nil {
			t.Fatal(err)
		}
		columns = append(columns, name)
	}
	info.Close()
	if len(columns) != 4 {
		t.Fatalf("time columns %v, want four", columns)
	}
	for _, column := range columns {
		var fine, rows int64
		if err := db.QueryRow(`SELECT COUNT(*) FILTER (WHERE `+column+` % 3600 != 0), COUNT(*) FROM shares`).Scan(&fine, &rows); err != nil {
			t.Fatal(err)
		}
		if fine != 0 || rows != 3 {
			t.Errorf("%s: %d of %d rows hold a time finer than the hour", column, fine, rows)
		}
	}
	var createdDay, updatedHour, expiresAt int64
	if err := db.QueryRow(`SELECT created_day, updated_hour, expires_at FROM shares WHERE id = ?`, fixed.id).
		Scan(&createdDay, &updatedHour, &expiresAt); err != nil {
		t.Fatal(err)
	}
	if createdDay != midnight || updatedHour != at(17, 0, 0) || expiresAt != at(20, 0, 0) {
		t.Errorf("stored: created_day %d, updated_hour %d, expires_at %d", createdDay, updatedHour, expiresAt)
	}

	// The stats and the log.
	stats := e.adminDo("GET", "/admin/stats", "")
	want(t, "stats", stats, http.StatusOK)
	var st Stats
	if err := json.Unmarshal(stats.body, &st); err != nil || st.OldestDay == nil || *st.OldestDay != midnight || *st.NewestDay != midnight {
		t.Errorf("stats: %s, %v", stats.body, err)
	}
	e.shares.LogStats()
	for _, sec := range seconds {
		if n := strconv.FormatInt(sec, 10); strings.Contains(string(stats.body), n) || strings.Contains(e.log.String(), n) {
			t.Errorf("the stats or the log hold the second of a write, %s", n)
		}
	}

	// The share ends on the hour it said, to the second.
	e.advanceTo(at(20, 0, 0) - 1)
	want(t, "a second before the end", visitor.get(fixed.id), http.StatusOK)
	e.clock.Advance(time.Second)
	want(t, "at the end", visitor.get(fixed.id), http.StatusNotFound)
}

func sha256Of(b []byte) []byte {
	sum := sha256.Sum256(b)
	return sum[:]
}

// adminDo sends one request to the admin listener. A non-empty host replaces the Host header.
func (e *env) adminDo(method, path, host string) answer {
	e.t.Helper()
	req, err := http.NewRequest(method, e.admin.URL+path, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	if host != "" {
		req.Host = host
	}
	resp, err := e.admin.Client().Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return answer{status: resp.StatusCode, header: resp.Header, body: body}
}

// No log line, error body or stats answer names a share or a caller: not an id, a manage token
// or its hash, a key, or an address. This runs every kind of request, failures of the store
// included, and reads everything the server wrote.
func TestNothingIdentifyingIsLoggedOrAnswered(t *testing.T) {
	e := newEnvBehind(t, func(l *Limits) {
		l.CreatesPerHour = 5
		l.StoreBudget = 300 << 10
	}, true)
	addresses := []string{"192.0.2.44", "198.51.100.77", "2001:db8:aaaa:bbbb::cafe"}
	var secrets []string
	for _, ip := range addresses {
		secrets = append(secrets, ip)
	}
	secrets = append(secrets, "192.0.2.", "198.51.100.", "2001:db8")
	note := func(l link) link {
		hash := wire.ManageHash(l.token)
		secrets = append(secrets,
			l.id, wire.Encode(l.token), hex.EncodeToString(l.token), hex.EncodeToString(hash[:]), wire.Encode(hash[:]),
			wire.Encode(l.key), hex.EncodeToString(l.key), hex.EncodeToString([]byte(l.id)))
		return l
	}
	var answers []answer
	record := func(a answer) answer {
		answers = append(answers, a)
		return a
	}
	owner, viewer, stranger := e.at(addresses[0]), e.at(addresses[1]), e.at(addresses[2])

	a, b, c, d := note(newLink()), note(newLink()), note(newLink()), note(newLink())
	record(owner.mustCreate(a, a.small(t), "0"))
	record(owner.mustCreate(b, b.sealed(t, 65536, snapshotJSON), "3600"))
	record(owner.mustCreate(c, c.small(t), ""))
	record(owner.mustCreate(d, d.small(t), "86400"))
	record(owner.create(a, a.small(t), ""))              // 409
	record(owner.create(note(newLink()), nil, ""))       // 400: no body
	record(owner.create(note(newLink()), []byte{2}, "")) // 400: one byte
	extra := note(newLink())
	record(owner.create(extra, extra.small(t), ""))                                                                                                                                         // 429: creates an hour
	record(viewer.do("PUT", "/api/s/"+extra.id, map[string]string{"If-None-Match": "*"}, nil))                                                                                              // 401: no token
	record(viewer.do("PUT", "/api/s/"+a.id, map[string]string{"If-None-Match": "*", "Authorization": extra.bearer()}, nil))                                                                 // 403: another id's token
	record(viewer.do("PUT", "/api/s/"+extra.id, map[string]string{"If-None-Match": "*", "Authorization": extra.bearer(), headerPoWChallenge: "x", headerPoWSolution: "1"}, extra.small(t))) // 400: challenge
	big := note(newLink())
	for i := 0; i < 8; i++ {
		record(viewer.create(big, big.sealed(t, 65536, snapshotJSON), "")) // 201, 409 …
		big = note(newLink())
	}
	record(viewer.get(a.id))
	record(viewer.getIfNoneMatch(a.id, "*"))
	record(viewer.get(extra.id))                                                                             // 404
	record(viewer.do("GET", "/api/s/"+a.id+"/"+b.id, nil, nil))                                              // 404
	record(viewer.do("POST", "/api/s/"+a.id, nil, nil))                                                      // 405
	record(stranger.update(link{id: a.id, token: extra.token}, a.small(t), ""))                              // 401
	record(stranger.delete(link{id: a.id, token: extra.token}))                                              // 401
	record(stranger.do("DELETE", "/api/s/"+a.id, map[string]string{"Authorization": "Bearer " + a.id}, nil)) // 401
	record(owner.update(a, a.sealed(t, 16384, snapshotJSON), ""))
	record(owner.update(a, a.small(t)[:100], "")) // 400
	record(owner.delete(c))
	record(owner.delete(c)) // 404
	record(viewer.do("GET", "/s/"+a.id, nil, nil))
	record(viewer.do("GET", "/s/"+a.id+"x", nil, nil)) // 404
	record(e.adminDo("DELETE", "/admin/s/"+d.id, ""))
	record(e.adminDo("DELETE", "/admin/s/"+d.id, ""))                    // 404
	record(e.adminDo("DELETE", "/admin/s/"+extra.id, ""))                // 404
	record(e.adminDo("DELETE", "/admin/s/"+a.id+"/"+b.id, ""))           // 404
	record(e.adminDo("DELETE", "/admin/s/"+a.id, "rebound.example.org")) // 403
	record(e.adminDo("GET", "/admin/s/"+a.id, ""))                       // 405
	stats := record(e.adminDo("GET", "/admin/stats", ""))
	if stats.status != http.StatusOK {
		t.Fatalf("stats: %d", stats.status)
	}

	// The janitor, as the process runs it, with something to remove.
	e.clock.Advance(2 * time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	janitor := make(chan struct{})
	go func() {
		e.shares.RunJanitor(ctx, 10*time.Millisecond)
		close(janitor)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(e.log.String(), "msg=janitor") {
		if time.Now().After(deadline) {
			t.Fatal("the janitor logged nothing")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-janitor
	e.shares.LogStats()

	// Every operation with the database failing under it.
	e.store.Close()
	record(viewer.get(a.id))
	record(owner.update(a, a.small(t), ""))
	record(owner.delete(a))
	fresh := note(newLink())
	record(stranger.create(fresh, fresh.small(t), ""))
	record(e.adminDo("DELETE", "/admin/s/"+a.id, ""))
	record(e.adminDo("GET", "/admin/stats", ""))
	if _, err := e.shares.Sweep(); err == nil {
		t.Fatal("a sweep of a closed store succeeded")
	}
	e.shares.LogStats()

	logged := e.log.String()
	for _, line := range []string{"msg=\"admin takedown\" removed=true", "msg=\"admin takedown\" removed=false", "msg=stats", "msg=janitor",
		"msg=\"request failed\" op=read", "op=owner", "op=takedown", "op=stats", "msg=\"storage check failed\"", "msg=\"stats failed\""} {
		if !strings.Contains(logged, line) {
			t.Errorf("the log lacks %q; the scenario did not reach it", line)
		}
	}
	for _, secret := range secrets {
		if strings.Contains(logged, secret) {
			t.Errorf("the log contains %q", secret)
		}
	}
	statuses := map[int]int{}
	for _, a := range answers {
		statuses[a.status]++
		// A blob and the viewer's page are what was asked for; every other answer is
		// checked whole.
		text := string(a.body)
		if a.status == http.StatusOK && a.header.Get("Content-Type") != "application/json" {
			text = ""
		}
		for name, values := range a.header {
			text += "\n" + name + ": " + strings.Join(values, ", ")
		}
		for _, secret := range secrets {
			if strings.Contains(text, secret) {
				t.Errorf("a %d answer contains %q: %s", a.status, secret, text)
			}
		}
	}
	for _, status := range []int{200, 201, 204, 304, 400, 401, 403, 404, 405, 409, 429, 500, 503} {
		if statuses[status] == 0 {
			t.Errorf("the scenario produced no %d answer: %v", status, statuses)
		}
	}
	if t.Failed() {
		t.Logf("the log:\n%s", logged)
	}
}
