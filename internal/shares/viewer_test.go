package shares

import (
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/kageroumado/piru-shares/internal/store"
)

// The page answers at /s/ and at /s/ followed by exactly an id; a file answers at /s/assets/
// followed by its name; nothing else under /s/ exists.
func TestViewerRoutes(t *testing.T) {
	e := newEnv(t, nil)
	c := e.anyone()
	l := newLink()
	index := string(testViewer["index.html"].Data)
	for _, path := range []string{"/s/", "/s/" + l.id, "/s/" + l.id + "?utm=1", "/s/?x", "/s/AAAAAAAAAAAAAAAA", "/s/----____----____"} {
		a := c.do("GET", path, nil, nil)
		if a.status != http.StatusOK || string(a.body) != index {
			t.Errorf("GET %s: %d %q, want the page", path, a.status, a.body)
		}
		if got := a.header.Get("Content-Type"); got != "text/html; charset=utf-8" {
			t.Errorf("GET %s: Content-Type %q", path, got)
		}
	}
	for path, contentType := range map[string]string{
		"/s/assets/app.js":            "text/javascript; charset=utf-8",
		"/s/assets/app.css":           "text/css; charset=utf-8",
		"/s/assets/icons/mark.svg":    "image/svg+xml",
		"/s/assets/font.woff2":        "font/woff2",
		"/s/assets/data.bin":          "application/octet-stream",
		"/s/assets/i18n/zh-Hans.json": "application/json",
		"/s/assets/app.js?v=2":        "text/javascript; charset=utf-8",
	} {
		a := c.do("GET", path, nil, nil)
		name := strings.TrimPrefix(strings.Split(path, "?")[0], "/s/")
		if a.status != http.StatusOK || string(a.body) != string(testViewer[name].Data) {
			t.Errorf("GET %s: %d %q", path, a.status, a.body)
		}
		if got := a.header.Get("Content-Type"); got != contentType {
			t.Errorf("GET %s: Content-Type %q, want %q", path, got, contentType)
		}
	}
	for _, path := range []string{
		"/s", "/s/index.html", "/s/not-served.txt", "/s/assets", "/s/assets/", "/s/assets/icons", "/s/assets/icons/",
		"/s/assets/absent.js", "/s/assets/APP.JS", "/s/assets/app.js/", "/s/assets//app.js", "/s//assets/app.js",
		"/s/assets/../index.html", "/s/assets/../not-served.txt", "/s/assets/icons/../app.js", "/s/assets/./app.js",
		"/s/assets/app%2Ejs", "/s/assets/%2e%2e/not-served.txt", "/s/assets/..%2fnot-served.txt", "/s/assets/app.js%00",
		"/s/" + l.id[:15], "/s/" + l.id + "A", "/s/" + l.id + "/", "/s/" + l.id + "/assets/app.js", "/s/" + l.id[:15] + ".",
		"/s/%41AAAAAAAAAAAAAAA", "/s/" + l.id[:15] + "%20", "/S/", "/s/assets/index.html",
	} {
		if a := c.do("GET", path, nil, nil); a.status != http.StatusNotFound || len(a.body) != 0 {
			t.Errorf("GET %s: %d %q, want an empty 404", path, a.status, a.body)
		}
	}
	// The page is the same for every id and for none: the server learns nothing from which was
	// asked, and stores nothing for either.
	base := e.changes()
	for i := 0; i < 5; i++ {
		c.do("GET", "/s/"+newLink().id, nil, nil)
	}
	if e.changes() != base {
		t.Fatal("serving the page wrote to the database")
	}
}

// A browser keeps the viewer's files and asks each time whether they are current. The page
// itself is never kept, so Back cannot show a deleted link from a stored copy.
func TestViewerCaching(t *testing.T) {
	e := newEnv(t, nil)
	c := e.anyone()
	for path, cache := range map[string]string{"/s/": "no-store", "/s/" + newLink().id: "no-store", "/s/assets/app.js": "no-cache"} {
		a := c.do("GET", path, nil, nil)
		tag := a.header.Get("ETag")
		if len(tag) != 18 || a.header.Get("Cache-Control") != cache {
			t.Fatalf("GET %s: ETag %q, Cache-Control %q", path, tag, a.header.Get("Cache-Control"))
		}
		again := c.do("GET", path, map[string]string{"If-None-Match": tag}, nil)
		if again.status != http.StatusNotModified || len(again.body) != 0 || again.header.Get("ETag") != tag || again.header.Get("Cache-Control") != cache {
			t.Errorf("GET %s with its tag: %d, %v", path, again.status, again.header)
		}
		want(t, "a read with another tag", c.do("GET", path, map[string]string{"If-None-Match": `"other"`}, nil), http.StatusOK)
		head := c.do("HEAD", path, nil, nil)
		if head.status != http.StatusOK || len(head.body) != 0 || head.header.Get("Content-Length") == "" || head.header.Get("ETag") != tag {
			t.Errorf("HEAD %s: %d, %v", path, head.status, head.header)
		}
	}
	// The page and a file have their own tags.
	if c.do("GET", "/s/", nil, nil).header.Get("ETag") == c.do("GET", "/s/assets/app.js", nil, nil).header.Get("ETag") {
		t.Fatal("two files share an entity tag")
	}
}

func newServer(t *testing.T, o Options) (*Server, error) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	o.Store, o.Limits = st, DefaultLimits()
	return New(o)
}

func TestViewerLoading(t *testing.T) {
	// Without a viewer nothing under /s/ answers, and the API still does.
	s, err := newServer(t, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if s.viewer != nil {
		t.Fatal("a viewer without files")
	}
	// A page alone is a viewer.
	s, err = newServer(t, Options{Static: fstest.MapFS{"index.html": {Data: []byte("<!doctype html>")}}})
	if err != nil || s.viewer == nil || len(s.viewer.assets) != 0 {
		t.Fatalf("a viewer of one page: %v", err)
	}
	// What a desktop leaves behind is left out.
	s, err = newServer(t, Options{Static: fstest.MapFS{
		"index.html":             {Data: []byte("<!doctype html>")},
		"assets/app.js":          {Data: []byte("1")},
		"assets/.DS_Store":       {Data: []byte("2")},
		"assets/.cache/app.js":   {Data: []byte("3")},
		"assets/icons/.DS_Store": {Data: []byte("4")},
	}})
	if err != nil || len(s.viewer.assets) != 1 {
		t.Fatalf("a viewer with dot files: %v", err)
	}
	for name, files := range map[string]fstest.MapFS{
		"no page":                    {"assets/app.js": {Data: []byte("1")}},
		"nothing":                    {},
		"a name with a space":        {"index.html": {}, "assets/my file.js": {}},
		"a name with a percent sign": {"index.html": {}, "assets/app%2e.js": {}},
		"a name starting with -":     {"index.html": {}, "assets/-rf.js": {}},
		"a name that is not ASCII":   {"index.html": {}, "assets/café.js": {}},
		"a name with a query":        {"index.html": {}, "assets/app.js?v=1": {}},
	} {
		if _, err := newServer(t, Options{Static: files}); err == nil {
			t.Errorf("a viewer with %s loaded", name)
		}
	}
	if _, err := New(Options{}); err == nil {
		t.Error("a server without a store")
	}
	if _, err := newServerWithBits(t, 33); err == nil {
		t.Error("a server asking for 33 bits of work")
	}
}

func newServerWithBits(t *testing.T, bits int) (*Server, error) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	lim := DefaultLimits()
	lim.PoWBits = bits
	return New(Options{Store: st, Limits: lim})
}

func TestNoViewer(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s, err := New(Options{Store: st, Limits: DefaultLimits()})
	if err != nil {
		t.Fatal(err)
	}
	for path, status := range map[string]int{"/s/": 404, "/s/AAAAAAAAAAAAAAAA": 404, "/s/assets/app.js": 404, "/api/s/health": 200} {
		r, _ := http.NewRequest("GET", path, nil)
		r.RemoteAddr = "192.0.2.1:1234"
		w := &recorder{header: http.Header{}}
		s.ServeHTTP(w, r)
		if w.status != status {
			t.Errorf("GET %s without a viewer: %d, want %d", path, w.status, status)
		}
	}
}

// recorder is the least http.ResponseWriter.
type recorder struct {
	header http.Header
	status int
}

func (r *recorder) Header() http.Header { return r.header }
func (r *recorder) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}
}

func (r *recorder) Write(p []byte) (int, error) {
	r.WriteHeader(http.StatusOK)
	return len(p), nil
}
