package shares

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/kageroumado/piru-shares/internal/store"
	"github.com/kageroumado/piru-shares/wire"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// syncBuffer is a log sink that a test reads while handlers write to it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

const (
	day = 24 * time.Hour
	// t0 is 2025-12-07 09:33:20 UTC, nine and a half hours into its day.
	t0 = int64(1_765_100_000)
	// testBits keeps the tests' proof of work to a few hundred hashes.
	testBits = 8
	// proxyHeader is the header the tests' reverse proxy would set.
	proxyHeader = "CF-Connecting-IP"
)

// testViewer stands in for the embedded viewer.
var testViewer = fstest.MapFS{
	"index.html":               {Data: []byte("<!doctype html><title>Shared Piru Session</title><script src=\"/s/assets/app.js\"></script>")},
	"assets/app.js":            {Data: []byte("console.log('viewer')")},
	"assets/app.css":           {Data: []byte("body{margin:0}")},
	"assets/icons/mark.svg":    {Data: []byte("<svg xmlns=\"http://www.w3.org/2000/svg\"/>")},
	"assets/font.woff2":        {Data: []byte{0x77, 0x4f, 0x46, 0x32}},
	"assets/data.bin":          {Data: []byte{0, 1, 2}},
	"not-served.txt":           {Data: []byte("a file beside index.html")},
	"assets/i18n/zh-Hans.json": {Data: []byte("{}")},
}

type env struct {
	t      *testing.T
	dir    string // the data directory
	srv    *httptest.Server
	admin  *httptest.Server
	shares *Server
	store  *store.Store
	clock  *fakeClock
	log    *syncBuffer
}

func newEnv(t *testing.T, tweak func(*Limits)) *env {
	return newEnvBehind(t, tweak, false)
}

// newEnvBehind is newEnv with the server set to read client addresses from the header a reverse
// proxy would set.
func newEnvBehind(t *testing.T, tweak func(*Limits), behind bool) *env {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	lim := DefaultLimits()
	lim.PoWBits = testBits
	if tweak != nil {
		tweak(&lim)
	}
	clock := &fakeClock{now: time.Unix(t0, 0)}
	logs := &syncBuffer{}
	header := ""
	if behind {
		header = proxyHeader
	}
	s, err := New(Options{
		Store: st, Clock: clock, Limits: lim, ClientIPHeader: header, Static: testViewer,
		Logger: slog.New(slog.NewTextHandler(logs, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	admin := httptest.NewServer(s.Admin())
	t.Cleanup(admin.Close)
	return &env{t: t, dir: dir, srv: srv, admin: admin, shares: s, store: st, clock: clock, log: logs}
}

func (e *env) now() int64 { return e.clock.Now().Unix() }

// advanceTo moves the clock forward to second sec.
func (e *env) advanceTo(sec int64) {
	e.t.Helper()
	d := time.Unix(sec, 0).Sub(e.clock.Now())
	if d < 0 {
		e.t.Fatalf("the clock is already %s past second %d", -d, sec)
	}
	e.clock.Advance(d)
}

// answer is one response, read whole.
type answer struct {
	status int
	header http.Header
	body   []byte
}

func (a answer) errorText() string {
	var e struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(a.body, &e)
	return e.Error
}

// caller makes requests as one client address. With an empty ip it is the socket peer.
type caller struct {
	e  *env
	ip string
}

func (e *env) at(ip string) caller { return caller{e: e, ip: ip} }

// anyone is a caller with no address header: the socket peer, 127.0.0.1.
func (e *env) anyone() caller { return caller{e: e} }

// do sends one request. A header whose name ends in "+" is added beside an earlier one of the
// same name.
func (c caller) do(method, path string, headers map[string]string, body []byte) answer {
	c.e.t.Helper()
	return c.send(c.e.srv.URL, method, path, headers, body, int64(len(body)))
}

func (c caller) send(base, method, path string, headers map[string]string, body []byte, length int64) answer {
	c.e.t.Helper()
	var reader io.Reader
	if body != nil {
		// Hidden from net/http, which would otherwise read the length off a *bytes.Reader.
		reader = struct{ io.Reader }{bytes.NewReader(body)}
	}
	req, err := http.NewRequest(method, base+path, reader)
	if err != nil {
		c.e.t.Fatal(err)
	}
	if body != nil {
		req.ContentLength = length
	}
	if c.ip != "" {
		req.Header.Set(proxyHeader, c.ip)
	}
	for name, value := range headers {
		if !strings.HasSuffix(name, "+") {
			req.Header.Set(name, value)
		}
	}
	for name, value := range headers {
		if strings.HasSuffix(name, "+") {
			req.Header.Add(strings.TrimSuffix(name, "+"), value)
		}
	}
	resp, err := c.e.srv.Client().Do(req)
	if err != nil {
		c.e.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		c.e.t.Fatalf("%s %s: reading the answer: %v", method, path, err)
	}
	return answer{status: resp.StatusCode, header: resp.Header, body: data}
}

// link is what the app keeps about one share.
type link struct {
	id    string
	key   []byte
	token []byte
}

func newLink() link {
	token, id := wire.NewToken()
	l := link{id: id, key: make([]byte, wire.KeyLen), token: token}
	_, _ = rand.Read(l.key)
	return l
}

func (l link) bearer() string { return "Bearer " + wire.Encode(l.token) }

// sealed returns a wire blob for l whose frame is bucket bytes, holding snapshot.
func (l link) sealed(t *testing.T, bucket int, snapshot string) []byte {
	t.Helper()
	deflated := wire.Deflate([]byte(snapshot))
	frame := make([]byte, bucket)
	binary.BigEndian.PutUint32(frame, uint32(len(deflated)))
	copy(frame[4:], deflated)
	nonce := make([]byte, wire.NonceLen)
	_, _ = rand.Read(nonce)
	blob, err := wire.Seal(l.id, l.key, nonce, frame)
	if err != nil {
		t.Fatal(err)
	}
	return blob
}

const snapshotJSON = `{"v":1,"kind":"piru-public-session","title":"Saturday session"}`

// small is a wire blob of the smallest size for l.
func (l link) small(t *testing.T) []byte { return l.sealed(t, 4096, snapshotJSON) }

// proof asks for a challenge and solves it for id.
func (c caller) proof(id string) map[string]string {
	c.e.t.Helper()
	a := c.do("GET", "/api/s/challenge", nil, nil)
	if a.status != http.StatusOK {
		c.e.t.Fatalf("challenge: %d %s", a.status, a.body)
	}
	var ch struct {
		Challenge string `json:"challenge"`
		Bits      int    `json:"bits"`
	}
	if err := json.Unmarshal(a.body, &ch); err != nil {
		c.e.t.Fatal(err)
	}
	return map[string]string{
		headerPoWChallenge: ch.Challenge,
		headerPoWSolution:  wire.SolvePoW(ch.Challenge, id, ch.Bits),
	}
}

// createHeaders are the headers of a create for l with a fresh proof of work. ttl is the
// X-TTL-Seconds value, or "" to send none.
func (c caller) createHeaders(l link, ttl string) map[string]string {
	h := c.proof(l.id)
	h["If-None-Match"] = "*"
	h["Authorization"] = l.bearer()
	if ttl != "" {
		h[headerTTL] = ttl
	}
	return h
}

func (c caller) create(l link, blob []byte, ttl string) answer {
	c.e.t.Helper()
	return c.do("PUT", "/api/s/"+l.id, c.createHeaders(l, ttl), blob)
}

// mustCreate creates a share and fails the test unless the answer is 201.
func (c caller) mustCreate(l link, blob []byte, ttl string) answer {
	c.e.t.Helper()
	a := c.create(l, blob, ttl)
	if a.status != http.StatusCreated {
		c.e.t.Fatalf("create: %d %s", a.status, a.body)
	}
	return a
}

func (c caller) update(l link, blob []byte, ttl string) answer {
	c.e.t.Helper()
	h := map[string]string{"Authorization": l.bearer()}
	if ttl != "" {
		h[headerTTL] = ttl
	}
	return c.do("PUT", "/api/s/"+l.id, h, blob)
}

func (c caller) get(id string) answer {
	c.e.t.Helper()
	return c.do("GET", "/api/s/"+id, nil, nil)
}

func (c caller) getIfNoneMatch(id, tag string) answer {
	c.e.t.Helper()
	return c.do("GET", "/api/s/"+id, map[string]string{"If-None-Match": tag}, nil)
}

func (c caller) delete(l link) answer {
	c.e.t.Helper()
	return c.do("DELETE", "/api/s/"+l.id, map[string]string{"Authorization": l.bearer()}, nil)
}

func (e *env) changes() int64 {
	e.t.Helper()
	n, err := e.store.Changes()
	if err != nil {
		e.t.Fatal(err)
	}
	return n
}

func intHeader(t *testing.T, a answer, name string) int64 {
	t.Helper()
	v, err := strconv.ParseInt(a.header.Get(name), 10, 64)
	if err != nil {
		t.Fatalf("header %s = %q", name, a.header.Get(name))
	}
	return v
}

func want(t *testing.T, what string, a answer, status int) {
	t.Helper()
	if a.status != status {
		t.Fatalf("%s: %d %s, want %d", what, a.status, a.body, status)
	}
}

func TestHealth(t *testing.T) {
	e := newEnv(t, func(l *Limits) { l.PoWBits = 16 })
	a := e.anyone().do("GET", "/api/s/health", nil, nil)
	want(t, "health", a, http.StatusOK)
	const body = `{"version":1,"release":"1.0.0","maxBytes":65565,"powBits":16,"defaultTTLSeconds":2592000,` +
		`"maxTTLSeconds":31536000,"allowsIndefinite":true,"inactivityExpirySeconds":2592000}` + "\n"
	if string(a.body) != body {
		t.Fatalf("health answered\n%s\nwant\n%s", a.body, body)
	}
	if got := a.header.Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type %q", got)
	}
	if Release != "1.0.0" || wire.ProtocolVersion != 1 {
		t.Errorf("release %s, protocol %d: the pinned answer above goes with 1.0.0 and 1", Release, wire.ProtocolVersion)
	}
}

// A share is created, read by anyone with its id, replaced and revoked by the holder of its
// token, and what is read opens with the key the server never saw.
func TestALinksLife(t *testing.T) {
	e := newEnv(t, nil)
	owner, viewer := e.anyone(), e.anyone()
	l := newLink()
	first := l.small(t)

	created := owner.mustCreate(l, first, "86400")
	if len(created.body) != 0 {
		t.Errorf("a create answered a body: %q", created.body)
	}
	ends := store.HourAfter(t0 + 86400)
	if got := intHeader(t, created, headerExpires); got != ends {
		t.Errorf("create: %s %d, want %d", headerExpires, got, ends)
	}

	read := viewer.get(l.id)
	want(t, "read", read, http.StatusOK)
	if !bytes.Equal(read.body, first) {
		t.Fatal("the blob read is not the blob stored")
	}
	for name, value := range map[string]string{
		"Content-Type":   "application/octet-stream",
		"Content-Length": "4125",
		"Cache-Control":  "no-store",
		"ETag":           created.header.Get("ETag"),
		headerUpdated:    strconv.FormatInt(store.HourOf(t0), 10),
		headerExpires:    strconv.FormatInt(ends, 10),
	} {
		if got := read.header.Get(name); got != value {
			t.Errorf("read: %s %q, want %q", name, got, value)
		}
	}
	if read.header.Get(headerIdleExpires) != "" {
		t.Errorf("a share with a fixed lifetime carries %s", headerIdleExpires)
	}
	if plain, err := wire.OpenSnapshot(l.id, l.key, read.body); err != nil || string(plain) != snapshotJSON {
		t.Fatalf("the blob read does not open: %v", err)
	}

	// An update may change the blob's size, and every seal has its own entity tag.
	e.clock.Advance(90 * time.Second)
	second := l.sealed(t, 16384, `{"v":1,"kind":"piru-public-session","title":"Updated"}`)
	updated := owner.update(l, second, "")
	want(t, "update", updated, http.StatusOK)
	if updated.header.Get("ETag") == created.header.Get("ETag") || updated.header.Get("ETag") == "" {
		t.Errorf("the update's entity tag %q, the create's %q", updated.header.Get("ETag"), created.header.Get("ETag"))
	}
	read = viewer.get(l.id)
	if !bytes.Equal(read.body, second) || read.header.Get("Content-Length") != "16413" {
		t.Fatal("the update is not what is read")
	}
	if got := intHeader(t, read, headerUpdated); got != store.HourOf(t0+90) {
		t.Errorf("%s %d after the update, want %d", headerUpdated, got, store.HourOf(t0+90))
	}
	if got := intHeader(t, read, headerExpires); got != ends {
		t.Errorf("an update without %s moved the expiry to %d", headerTTL, got)
	}

	want(t, "delete", owner.delete(l), http.StatusNoContent)
	want(t, "read after the delete", viewer.get(l.id), http.StatusNotFound)
	want(t, "update after the delete", owner.update(l, second, ""), http.StatusNotFound)
	want(t, "a second delete", owner.delete(l), http.StatusNotFound)

	st, err := e.shares.Stats()
	if err != nil {
		t.Fatal(err)
	}
	if st.Created != 1 || st.Updated != 1 || st.Deleted != 1 || st.Read != 2 || st.Shares != 0 {
		t.Errorf("stats %+v", st)
	}
}

// Every size a blob can have is stored and read back whole.
func TestEveryBucket(t *testing.T) {
	e := newEnv(t, nil)
	c := e.anyone()
	for _, bucket := range wire.Buckets {
		l := newLink()
		blob := l.sealed(t, bucket, snapshotJSON)
		c.mustCreate(l, blob, "")
		a := c.get(l.id)
		if a.status != http.StatusOK || !bytes.Equal(a.body, blob) || len(a.body) != bucket+wire.Overhead {
			t.Fatalf("bucket %d: %d, %d bytes", bucket, a.status, len(a.body))
		}
	}
}

func TestPutRefusals(t *testing.T) {
	e := newEnv(t, func(l *Limits) { l.PoWBits = 0 })
	c := e.anyone()
	l := newLink()
	blob := l.small(t)
	good := func() map[string]string {
		return map[string]string{"If-None-Match": "*", "Authorization": l.bearer()}
	}
	with := func(name, value string) map[string]string {
		h := good()
		if value == "" {
			delete(h, name)
		} else {
			h[name] = value
		}
		return h
	}
	stranger, hash := newLink(), wire.ManageHash(l.token)
	for name, c2 := range map[string]struct {
		path    string
		headers map[string]string
		status  int
	}{
		"a 15-character id":           {"/api/s/AAECAwQFBgcICQo", good(), 400},
		"a 17-character id":           {"/api/s/AAECAwQFBgcICQoLA", good(), 400},
		"an id with a dot":            {"/api/s/AAECAwQFBgcICQ.L", good(), 400},
		"an id with a percent escape": {"/api/s/%41AECAwQFBgcICQoL", good(), 400},
		"no id":                       {"/api/s/", good(), 400},
		"If-None-Match of a tag":      {"/api/s/" + l.id, with("If-None-Match", `"abc"`), 400},
		"If-None-Match twice":         {"/api/s/" + l.id, with("If-None-Match+", "*"), 400},
		"a lifetime under an hour":    {"/api/s/" + l.id, with(headerTTL, "3599"), 400},
		"a lifetime over a year":      {"/api/s/" + l.id, with(headerTTL, "31536001"), 400},
		"a negative lifetime":         {"/api/s/" + l.id, with(headerTTL, "-1"), 400},
		"a lifetime with a zero":      {"/api/s/" + l.id, with(headerTTL, "086400"), 400},
		"a lifetime in words":         {"/api/s/" + l.id, with(headerTTL, "30d"), 400},
		"a lifetime with a fraction":  {"/api/s/" + l.id, with(headerTTL, "86400.0"), 400},
		"an empty lifetime":           {"/api/s/" + l.id, map[string]string{"If-None-Match": "*", "Authorization": l.bearer(), headerTTL: ""}, 400},
		"two lifetimes":               {"/api/s/" + l.id, map[string]string{"If-None-Match": "*", "Authorization": l.bearer(), headerTTL: "3600", headerTTL + "+": "7200"}, 400},
	} {
		if a := c.do("PUT", c2.path, c2.headers, blob); a.status != c2.status || a.errorText() == "" {
			t.Errorf("%s: %d %s, want %d with an error", name, a.status, a.body, c2.status)
		}
	}
	// A create carries the token whose id it names; anything else is refused before the body.
	for name, c2 := range map[string]struct {
		headers map[string]string
		status  int
	}{
		"no token":                 {with("Authorization", ""), 401},
		"a malformed token":        {with("Authorization", "Bearer "+wire.Encode(l.token)[:42]), 401},
		"two tokens":               {with("Authorization+", l.bearer()), 401},
		"the token's hash":         {with("Authorization", "Bearer "+wire.Encode(hash[:])), 403},
		"another link's token":     {with("Authorization", stranger.bearer()), 403},
		"a token without a create": {with("If-None-Match", ""), 404},
	} {
		if a := c.do("PUT", "/api/s/"+l.id, c2.headers, blob); a.status != c2.status || a.errorText() == "" && c2.status != 404 {
			t.Errorf("%s: %d %s, want %d", name, a.status, a.body, c2.status)
		}
	}
	if tot, _ := e.store.Totals(); tot.Shares != 0 {
		t.Fatalf("%d shares stored by refused requests", tot.Shares)
	}
	// The edges of the lifetime are accepted.
	for _, ttl := range []string{"0", "3600", "31536000"} {
		l := newLink()
		want(t, "a lifetime of "+ttl, c.create(l, l.small(t), ttl), http.StatusCreated)
	}
	// An id that is taken answers 409 to its own token, and 403 to every other.
	c.mustCreate(l, blob, "")
	want(t, "a second create with the same token", c.create(l, l.small(t), ""), http.StatusConflict)
	other := link{id: l.id, key: l.key, token: bytes.Repeat([]byte{9}, 32)}
	a := c.create(other, other.small(t), "")
	want(t, "a create over a live id with another token", a, http.StatusForbidden)
	if read := c.get(l.id); !bytes.Equal(read.body, blob) {
		t.Fatal("the refused create replaced the blob")
	}
	want(t, "the first owner's delete after a refused create", c.delete(l), http.StatusNoContent)
}

// A server that allows no idle-ended shares refuses a lifetime of 0 and says so in health.
func TestIndefiniteCanBeTurnedOff(t *testing.T) {
	e := newEnv(t, func(l *Limits) { l.AllowIndefinite = false })
	c := e.anyone()
	l := newLink()
	want(t, "a lifetime of 0", c.create(l, l.small(t), "0"), http.StatusBadRequest)
	if a := c.do("GET", "/api/s/health", nil, nil); !strings.Contains(string(a.body), `"allowsIndefinite":false`) {
		t.Fatalf("health: %s", a.body)
	}
}

// A share with a fixed lifetime answers until the first whole hour at or after its lifetime
// has passed; one without X-TTL-Seconds lives 30 days.
func TestFixedLifetimes(t *testing.T) {
	e := newEnv(t, nil)
	c := e.anyone()
	hour, month := newLink(), newLink()
	a := c.mustCreate(hour, hour.small(t), "3600")
	hourEnds := store.HourAfter(t0 + 3600)
	if got := intHeader(t, a, headerExpires); got != hourEnds || hourEnds < t0+3600 || hourEnds >= t0+7200 {
		t.Fatalf("a create for an hour ends at %d, want %d", got, hourEnds)
	}
	a = c.mustCreate(month, month.small(t), "")
	monthEnds := store.HourAfter(t0 + 2592000)
	if got := intHeader(t, a, headerExpires); got != monthEnds {
		t.Fatalf("a create without a lifetime ends at %d, want %d", got, monthEnds)
	}
	e.clock.Advance(3600 * time.Second)
	want(t, "when the lifetime has passed", c.get(hour.id), http.StatusOK)
	e.advanceTo(hourEnds - 1)
	want(t, "a second before the end", c.get(hour.id), http.StatusOK)
	e.clock.Advance(time.Second)
	want(t, "at the end", c.get(hour.id), http.StatusNotFound)
	want(t, "the owner's update at the end", c.update(hour, hour.small(t), "86400"), http.StatusNotFound)
	want(t, "the owner's delete at the end", c.delete(hour), http.StatusNotFound)
	// Views do not extend a fixed lifetime.
	e.advanceTo(monthEnds - 1)
	want(t, "a second before the 30 days end", c.get(month.id), http.StatusOK)
	e.clock.Advance(time.Second)
	want(t, "when the 30 days end", c.get(month.id), http.StatusNotFound)
	// The id of a share that ended can be created again before the janitor has run.
	again := link{id: hour.id, key: hour.key, token: hour.token}
	want(t, "a create over an ended id", c.create(again, again.small(t), "3600"), http.StatusCreated)
}

// A share with lifetime 0 ends 30 days after the midnight (UTC) that began the day of its last
// view, and each view moves that day forward.
func TestIdleLifetime(t *testing.T) {
	e := newEnv(t, nil)
	c := e.anyone()
	l := newLink()
	created := c.mustCreate(l, l.small(t), "0")
	midnight := store.DayOf(t0)
	if got := intHeader(t, created, headerIdleExpires); got != midnight+2592000 {
		t.Fatalf("%s %d at creation, want %d", headerIdleExpires, got, midnight+2592000)
	}
	if created.header.Get(headerExpires) != "" {
		t.Fatalf("an idle-ended share carries %s", headerExpires)
	}
	// Opened on day 20, it lives to day 50.
	e.clock.Advance(20 * day)
	a := c.get(l.id)
	want(t, "a view on day 20", a, http.StatusOK)
	if got := intHeader(t, a, headerIdleExpires); got != midnight+int64(50*day/time.Second) {
		t.Fatalf("%s %d after a view on day 20, want %d", headerIdleExpires, got, midnight+int64(50*day/time.Second))
	}
	e.clock.Advance(time.Unix(midnight, 0).Add(50*day).Sub(e.clock.Now()) - time.Second)
	want(t, "a second before the idle end", c.get(l.id), http.StatusOK)
	// That view was on day 49, so the end moved to day 79.
	e.clock.Advance(29 * day)
	want(t, "29 days after the last view", c.get(l.id), http.StatusOK)
	e.clock.Advance(31 * day)
	want(t, "31 days after the last view", c.get(l.id), http.StatusNotFound)
}

// X-TTL-Seconds on an update restarts the lifetime from the update, and can change a share
// between a fixed lifetime and an idle one.
func TestUpdateLifetime(t *testing.T) {
	e := newEnv(t, nil)
	c := e.anyone()
	l := newLink()
	c.mustCreate(l, l.small(t), "3600")
	e.clock.Advance(30 * time.Minute)
	a := c.update(l, l.small(t), "7200")
	want(t, "an update with a lifetime", a, http.StatusOK)
	if got := intHeader(t, a, headerExpires); got != store.HourAfter(t0+1800+7200) {
		t.Fatalf("%s %d, want %d", headerExpires, got, store.HourAfter(t0+1800+7200))
	}
	a = c.update(l, l.small(t), "0")
	want(t, "an update to idle-ended", a, http.StatusOK)
	if a.header.Get(headerExpires) != "" || intHeader(t, a, headerIdleExpires) != store.DayOf(t0)+2592000 {
		t.Fatalf("after the update to idle-ended: %v", a.header)
	}
	e.clock.Advance(10 * day)
	want(t, "an idle-ended share past its old expiry", c.get(l.id), http.StatusOK)
	want(t, "an update with a bad lifetime", c.update(l, l.small(t), "60"), http.StatusBadRequest)
}

// An owner's update counts as a view: it moves the day of an idle-ended share forward.
func TestUpdateRefreshesTheDay(t *testing.T) {
	e := newEnv(t, nil)
	c := e.anyone()
	l := newLink()
	c.mustCreate(l, l.small(t), "0")
	e.clock.Advance(25 * day)
	a := c.update(l, l.small(t), "")
	want(t, "update", a, http.StatusOK)
	if got, wantEnd := intHeader(t, a, headerIdleExpires), store.DayOf(e.now())+2592000; got != wantEnd {
		t.Fatalf("%s %d after an update on day 25, want %d", headerIdleExpires, got, wantEnd)
	}
	e.clock.Advance(25 * day)
	want(t, "25 days after the update, 50 after creation", c.get(l.id), http.StatusOK)
}

func TestConditionalRead(t *testing.T) {
	e := newEnv(t, nil)
	c := e.anyone()
	l := newLink()
	tag := c.mustCreate(l, l.small(t), "0").header.Get("ETag")
	if len(tag) != 18 || tag[0] != '"' || tag[17] != '"' {
		t.Fatalf("entity tag %q, want 16 characters in quotes", tag)
	}
	for _, condition := range []string{tag, "W/" + tag, `"other", ` + tag, `"a" ,W/` + tag + ` , "b"`, "*"} {
		a := c.getIfNoneMatch(l.id, condition)
		want(t, "If-None-Match: "+condition, a, http.StatusNotModified)
		if len(a.body) != 0 {
			t.Errorf("If-None-Match %s: a 304 with a body", condition)
		}
		if a.header.Get("ETag") != tag || a.header.Get(headerIdleExpires) == "" || a.header.Get("Cache-Control") != "no-store" {
			t.Errorf("If-None-Match %s: the 304 lacks the share's headers: %v", condition, a.header)
		}
	}
	for _, condition := range []string{`"other"`, strings.Trim(tag, `"`), `W/"other"`, ""} {
		a := c.getIfNoneMatch(l.id, condition)
		want(t, "If-None-Match: "+condition, a, http.StatusOK)
	}
	// After an update the old tag gets the new blob.
	next := l.small(t)
	want(t, "update", c.update(l, next, ""), http.StatusOK)
	a := c.getIfNoneMatch(l.id, tag)
	if a.status != http.StatusOK || !bytes.Equal(a.body, next) {
		t.Fatalf("a read with the old tag after an update: %d", a.status)
	}
	want(t, "a conditional read of an id that is not there", c.getIfNoneMatch(newLink().id, "*"), http.StatusNotFound)
}

func TestHeadAnswersWithoutABody(t *testing.T) {
	e := newEnv(t, nil)
	c := e.anyone()
	l := newLink()
	c.mustCreate(l, l.small(t), "")
	a := c.do("HEAD", "/api/s/"+l.id, nil, nil)
	if a.status != http.StatusOK || len(a.body) != 0 || a.header.Get("Content-Length") != "4125" || a.header.Get("ETag") == "" {
		t.Fatalf("HEAD: %d, %d bytes, %v", a.status, len(a.body), a.header)
	}
	want(t, "HEAD of health", c.do("HEAD", "/api/s/health", nil, nil), http.StatusOK)
}

// Only the holder of the manage token changes or removes a share.
func TestOwnerOnly(t *testing.T) {
	e := newEnv(t, nil)
	c := e.anyone()
	l := newLink()
	blob := l.small(t)
	c.mustCreate(l, blob, "")
	stranger := link{id: l.id, key: l.key, token: bytes.Repeat([]byte{7}, 32)}
	path := "/api/s/" + l.id
	token := wire.Encode(l.token)
	hash := wire.ManageHash(l.token)
	for name, headers := range map[string]map[string]string{
		"another token":              {"Authorization": stranger.bearer()},
		"the token's hash in hex":    {"Authorization": "Bearer " + wire.Encode(hash[:])},
		"the token in hex":           {"Authorization": "Bearer " + strings.Repeat("00", 32)},
		"a short token":              {"Authorization": "Bearer " + token[:42]},
		"a token with padding":       {"Authorization": "Bearer " + token + "="},
		"Basic":                      {"Authorization": "Basic " + token},
		"no scheme":                  {"Authorization": token},
		"two spaces":                 {"Authorization": "Bearer  " + token},
		"two Authorization headers":  {"Authorization": l.bearer(), "Authorization+": l.bearer()},
		"a token and something else": {"Authorization": l.bearer() + " x"},
	} {
		for _, method := range []string{"PUT", "DELETE"} {
			var body []byte
			if method == "PUT" {
				body = stranger.small(t)
			}
			a := c.do(method, path, headers, body)
			if a.status != http.StatusUnauthorized || a.header.Get("WWW-Authenticate") != "Bearer" || a.errorText() != "unauthorized" {
				t.Errorf("%s with %s: %d %s %v", method, name, a.status, a.body, a.header)
			}
		}
	}
	a := c.do("DELETE", path, nil, nil)
	want(t, "a delete with no token", a, http.StatusUnauthorized)
	if read := c.get(l.id); read.status != http.StatusOK || !bytes.Equal(read.body, blob) {
		t.Fatal("a refused request changed the share")
	}
	// A well-formed token for an id with no share is told there is none.
	absent := newLink()
	want(t, "an update of an id that is not there", c.update(absent, absent.small(t), ""), http.StatusNotFound)
	want(t, "a delete of an id that is not there", c.delete(absent), http.StatusNotFound)
	want(t, "a delete of a malformed id", c.do("DELETE", "/api/s/short", map[string]string{"Authorization": l.bearer()}, nil), http.StatusNotFound)
	// The scheme's name is not case-sensitive.
	want(t, "bearer in lower case", c.do("DELETE", path, map[string]string{"Authorization": "bearer " + token}, nil), http.StatusNoContent)
	if st, _ := e.shares.Stats(); st.AuthFailures != 21 {
		t.Errorf("%d authentication failures counted, want 21", st.AuthFailures)
	}
}

func TestMethodsAndPaths(t *testing.T) {
	e := newEnv(t, nil)
	c := e.anyone()
	l := newLink()
	for path, allow := range map[string]string{
		"/api/s/health":    "GET, HEAD",
		"/api/s/challenge": "GET, HEAD",
		"/api/s/" + l.id:   "GET, HEAD, PUT, DELETE",
		"/s/":              "GET, HEAD",
		"/s/" + l.id:       "GET, HEAD",
		"/s/assets/app.js": "GET, HEAD",
	} {
		a := c.do("POST", path, nil, []byte("x"))
		if a.status != http.StatusMethodNotAllowed || a.header.Get("Allow") != allow {
			t.Errorf("POST %s: %d, Allow %q; want 405 and %q", path, a.status, a.header.Get("Allow"), allow)
		}
	}
	want(t, "PUT to health", c.do("PUT", "/api/s/health", nil, nil), http.StatusMethodNotAllowed)
	// A path that names nothing answers the one 404, whatever the method.
	for _, path := range []string{
		"/", "/api", "/api/", "/api/s", "/api/v1/health", "/s", "/s/x", "/s/" + l.id + "/", "/s/assets/", "/s/assets/absent.js",
		"/admin/stats", "/admin/s/" + l.id, "/favicon.ico", "/robots.txt", "/v1/health",
	} {
		for _, method := range []string{"GET", "POST", "DELETE"} {
			if a := c.do(method, path, nil, nil); a.status != http.StatusNotFound || len(a.body) != 0 {
				t.Errorf("%s %s: %d %q, want an empty 404", method, path, a.status, a.body)
			}
		}
	}
	// Under /api/s/ everything but health and challenge is read as an id, and no share has one
	// of these.
	for _, path := range []string{"/api/s/", "/api/s/health/", "/api/s/" + l.id + "/", "/api/s/" + l.id + "/x", "/api/s/HEALTH"} {
		for _, method := range []string{"GET", "DELETE"} {
			if a := c.do(method, path, map[string]string{"Authorization": l.bearer()}, nil); a.status != http.StatusNotFound || len(a.body) != 0 {
				t.Errorf("%s %s: %d %q, want an empty 404", method, path, a.status, a.body)
			}
		}
	}
}

// Every answer, the API's included, carries the headers that keep it from loading or running
// anything, from being indexed and from being kept by a cache.
func TestCommonHeaders(t *testing.T) {
	e := newEnv(t, nil)
	c := e.anyone()
	l := newLink()
	c.mustCreate(l, l.small(t), "")
	const csp = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; " +
		"base-uri 'none'; form-action 'none'; frame-ancestors 'none'; require-trusted-types-for 'script'; trusted-types 'none'"
	for name, a := range map[string]answer{
		"health":         c.do("GET", "/api/s/health", nil, nil),
		"challenge":      c.do("GET", "/api/s/challenge", nil, nil),
		"a blob":         c.get(l.id),
		"a 304":          c.getIfNoneMatch(l.id, "*"),
		"a 404":          c.get(newLink().id),
		"a 401":          c.do("DELETE", "/api/s/"+l.id, nil, nil),
		"a 400":          c.do("PUT", "/api/s/"+l.id, nil, nil),
		"a 405":          c.do("POST", "/api/s/health", nil, nil),
		"the page":       c.do("GET", "/s/"+l.id, nil, nil),
		"an asset":       c.do("GET", "/s/assets/app.js", nil, nil),
		"an unknown url": c.do("GET", "/elsewhere", nil, nil),
	} {
		for header, value := range map[string]string{
			"Content-Security-Policy":      csp,
			"Cross-Origin-Opener-Policy":   "same-origin",
			"Cross-Origin-Resource-Policy": "same-origin",
			"Referrer-Policy":              "no-referrer",
			"X-Robots-Tag":                 "noindex, nofollow, noarchive",
			"X-Content-Type-Options":       "nosniff",
		} {
			if got := a.header.Get(header); got != value {
				t.Errorf("%s: %s %q, want %q", name, header, got, value)
			}
		}
		wantCache := "no-store"
		if name == "the page" || name == "an asset" {
			wantCache = "no-cache"
		}
		if got := a.header.Get("Cache-Control"); got != wantCache {
			t.Errorf("%s: Cache-Control %q, want %q", name, got, wantCache)
		}
		for _, absent := range []string{"Set-Cookie", "Access-Control-Allow-Origin", "Server", "X-Powered-By"} {
			if got := a.header.Get(absent); got != "" {
				t.Errorf("%s: %s %q", name, absent, got)
			}
		}
	}
}

func TestChallengeAnswer(t *testing.T) {
	e := newEnv(t, func(l *Limits) { l.PoWBits = 16 })
	a := e.anyone().do("GET", "/api/s/challenge", nil, nil)
	want(t, "challenge", a, http.StatusOK)
	var ch struct {
		Challenge string `json:"challenge"`
		Bits      int    `json:"bits"`
		Expires   int64  `json:"expires"`
	}
	if err := json.Unmarshal(a.body, &ch); err != nil {
		t.Fatal(err)
	}
	if ch.Bits != 16 || ch.Expires != t0+120 {
		t.Fatalf("bits %d, expires %d; want 16 and %d", ch.Bits, ch.Expires, t0+120)
	}
	if raw, err := wire.Decode(ch.Challenge); err != nil || len(raw) != challengeLen || len(ch.Challenge) != 32 {
		t.Fatalf("challenge %q", ch.Challenge)
	}
	// The server keeps nothing about a challenge: asking again costs it no memory.
	for i := 0; i < 50; i++ {
		e.anyone().do("GET", "/api/s/challenge", nil, nil)
	}
	if st, _ := e.shares.Stats(); st.RateKeys > 2 {
		t.Fatalf("%d rate keys after 51 challenges from one address", st.RateKeys)
	}
}

// The janitor removes what has ended and counts it.
func TestSweep(t *testing.T) {
	e := newEnv(t, func(l *Limits) { l.CreatesPerHour, l.CreatesPerDay = 100, 100 })
	c := e.anyone()
	var timed, idle, kept []link
	for i := 0; i < 3; i++ {
		l := newLink()
		c.mustCreate(l, l.small(t), "3600")
		timed = append(timed, l)
		l = newLink()
		c.mustCreate(l, l.small(t), "0")
		idle = append(idle, l)
	}
	l := newLink()
	c.mustCreate(l, l.small(t), "31536000")
	kept = append(kept, l)

	if swept, err := e.shares.Sweep(); err != nil || swept.Timed+swept.Idle != 0 {
		t.Fatalf("a sweep with nothing ended: %+v, %v", swept, err)
	}
	e.advanceTo(store.HourAfter(t0 + 3600))
	if swept, err := e.shares.Sweep(); err != nil || swept.Timed != 3 || swept.Idle != 0 {
		t.Fatalf("a sweep when the hour's shares end: %+v, %v", swept, err)
	}
	e.clock.Advance(31 * day)
	if swept, err := e.shares.Sweep(); err != nil || swept.Timed != 0 || swept.Idle != 3 {
		t.Fatalf("a sweep after 31 days: %+v, %v", swept, err)
	}
	st, err := e.shares.Stats()
	if err != nil {
		t.Fatal(err)
	}
	if st.Shares != 1 || st.Expired != 3 || st.IdlePurged != 3 {
		t.Fatalf("stats after the sweeps: %+v", st)
	}
	for _, l := range append(timed, idle...) {
		want(t, "a swept share", c.get(l.id), http.StatusNotFound)
	}
	want(t, "the share that has not ended", c.get(kept[0].id), http.StatusOK)
	// A sweep also drops the rate-limit buckets that have refilled.
	e.clock.Advance(2 * day)
	if _, err := e.shares.Sweep(); err != nil {
		t.Fatal(err)
	}
	if n := e.shares.ipReq.size() + e.shares.ipCreate.size() + e.shares.ipUpdate.size(); n != 0 {
		t.Fatalf("%d rate-limit buckets left two idle days later", n)
	}
}
