package main

import (
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kageroumado/piru-shares/internal/shares"
	"github.com/kageroumado/piru-shares/internal/store"
	"github.com/kageroumado/piru-shares/web"
)

func TestByteSize(t *testing.T) {
	for in, want := range map[string]int64{
		"0": 0, "4096": 4096, "512KiB": 512 << 10, "256MiB": 256 << 20, "6GiB": 6 << 30, "6 GiB": 6 << 30,
	} {
		got, err := parseByteSize(in)
		if err != nil || int64(got) != want {
			t.Errorf("parseByteSize(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "GiB", "-1", "1.5GiB", "6GB", "6gib", "9223372036854775807GiB"} {
		if got, err := parseByteSize(in); err == nil {
			t.Errorf("parseByteSize(%q) = %d, want an error", in, got)
		}
	}
	for in, want := range map[byteSize]string{6 << 30: "6GiB", 1536 << 20: "1536MiB", 4096: "4KiB", 1000: "1000", 0: "0"} {
		if got := in.String(); got != want {
			t.Errorf("byteSize(%d).String() = %q, want %q", int64(in), got, want)
		}
	}
}

func TestParseConfig(t *testing.T) {
	// The environment of whoever runs the tests stays out of them.
	for _, name := range []string{"DATA", "LISTEN", "ADMIN_LISTEN", "CLIENT_IP_HEADER", "POW_BITS", "STORE_BUDGET", "MIN_FREE", "STATS_INTERVAL"} {
		t.Setenv("PIRU_SHARES_"+name, "")
		os.Unsetenv("PIRU_SHARES_" + name)
	}

	c, err := parseConfig([]string{"-data", "/tmp/x"})
	if err != nil {
		t.Fatal(err)
	}
	if c.listen != "127.0.0.1:8789" || c.adminListen != "" || c.clientIPHeader != "" || c.powBits != 16 ||
		c.storeBudget != 512<<20 || c.minFree != 4<<30 || c.statsInterval != 15*time.Minute {
		t.Errorf("defaults: %+v", c)
	}
	if _, err := parseConfig([]string{"-listen", "127.0.0.1:8789"}); err == nil {
		t.Error("no -data was accepted")
	}
	if _, err := parseConfig([]string{"-data", "/tmp/x", "extra"}); err == nil {
		t.Error("an argument that is no flag was accepted")
	}

	// The environment sets what a flag does not; a flag wins.
	t.Setenv("PIRU_SHARES_STORE_BUDGET", "2GiB")
	t.Setenv("PIRU_SHARES_POW_BITS", "18")
	t.Setenv("PIRU_SHARES_ADMIN_LISTEN", "127.0.0.1:8790")
	c, err = parseConfig([]string{"-data", "/tmp/x", "-min-free", "512MiB", "-pow-bits", "20"})
	if err != nil {
		t.Fatal(err)
	}
	if c.storeBudget != 2<<30 || c.minFree != 512<<20 || c.powBits != 20 || c.adminListen != "127.0.0.1:8790" {
		t.Errorf("from the environment and the flags: %+v", c)
	}
	os.Unsetenv("PIRU_SHARES_STORE_BUDGET")
	os.Unsetenv("PIRU_SHARES_POW_BITS")
	os.Unsetenv("PIRU_SHARES_ADMIN_LISTEN")

	// The header is trusted, so only a listener the reverse proxy alone can reach may use it.
	if _, err := parseConfig([]string{"-data", "/tmp/x", "-listen", "0.0.0.0:8789", "-client-ip-header", "X-Forwarded-For"}); err == nil {
		t.Error("a public listener accepted -client-ip-header")
	}
	if _, err := parseConfig([]string{"-data", "/tmp/x", "-listen", "localhost:8789", "-client-ip-header", "X-Forwarded-For"}); err == nil {
		t.Error("a listener named localhost accepted -client-ip-header")
	}
	if _, err := parseConfig([]string{"-data", "/tmp/x", "-listen", "[::1]:8789", "-client-ip-header", "X-Forwarded-For"}); err != nil {
		t.Errorf("a loopback listener refused -client-ip-header: %v", err)
	}
	if _, err := parseConfig([]string{"-data", "/tmp/x", "-listen", "0.0.0.0:8789"}); err != nil {
		t.Errorf("a public listener without the header: %v", err)
	}
	if _, err := parseConfig([]string{"-data", "/tmp/x", "-listen", "8789"}); err == nil {
		t.Error("a -listen without a host and port was accepted")
	}

	// The admin listener has no password, so it listens on loopback or not at all.
	for _, bad := range []string{"0.0.0.0:8790", ":8790", "192.0.2.1:8790", "localhost:8790", "[::]:8790", "8790", "127.0.0.1:8789"} {
		if _, err := parseConfig([]string{"-data", "/tmp/x", "-admin-listen", bad}); err == nil {
			t.Errorf("-admin-listen %s was accepted", bad)
		}
	}
	for _, good := range []string{"127.0.0.1:8790", "[::1]:8790", "127.0.0.2:8789"} {
		if c, err := parseConfig([]string{"-data", "/tmp/x", "-admin-listen", good}); err != nil || c.adminListen != good {
			t.Errorf("-admin-listen %s: %v", good, err)
		}
	}

	for _, bad := range []string{"-1", "33", "sixteen"} {
		if _, err := parseConfig([]string{"-data", "/tmp/x", "-pow-bits", bad}); err == nil {
			t.Errorf("-pow-bits %s was accepted", bad)
		}
	}
	for _, good := range []string{"0", "32"} {
		if _, err := parseConfig([]string{"-data", "/tmp/x", "-pow-bits", good}); err != nil {
			t.Errorf("-pow-bits %s: %v", good, err)
		}
	}
	if _, err := parseConfig([]string{"-data", "/tmp/x", "-stats-interval", "0"}); err == nil {
		t.Error("a zero -stats-interval was accepted")
	}

	// A value in the environment that does not parse stops the start.
	for name, bad := range map[string]string{"MIN_FREE": "500MB", "STORE_BUDGET": "lots", "STATS_INTERVAL": "fifteen", "POW_BITS": "16 bits"} {
		t.Setenv("PIRU_SHARES_"+name, bad)
		if _, err := parseConfig([]string{"-data", "/tmp/x"}); err == nil {
			t.Errorf("PIRU_SHARES_%s=%s was accepted", name, bad)
		}
		os.Unsetenv("PIRU_SHARES_" + name)
	}
	t.Setenv("PIRU_SHARES_POW_BITS", "40")
	if _, err := parseConfig([]string{"-data", "/tmp/x"}); err == nil {
		t.Error("PIRU_SHARES_POW_BITS=40 was accepted")
	}
}

func TestVersionLine(t *testing.T) {
	if got, want := versionLine(), "piru-shares "+shares.Release+" (protocol 1)"; got != want {
		t.Errorf("versionLine() = %q, want %q", got, want)
	}
}

// Every listener has the timeouts that end a request which never finishes arriving.
func TestServerTimeouts(t *testing.T) {
	hs := newHTTPServer("127.0.0.1:0", http.NotFoundHandler())
	if hs.ReadHeaderTimeout <= 0 || hs.ReadTimeout <= 0 || hs.WriteTimeout <= 0 || hs.IdleTimeout <= 0 || hs.MaxHeaderBytes > 64<<10 {
		t.Fatalf("timeouts: %+v", hs)
	}
}

// The viewer built into the binary loads, and every file it holds can be asked for.
func TestEmbeddedViewer(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s, err := shares.New(shares.Options{Store: st, Limits: shares.DefaultLimits(), Static: web.Static()})
	if err != nil {
		t.Fatalf("the embedded viewer does not load: %v", err)
	}
	srv := httptest.NewServer(s)
	defer srv.Close()
	get := func(path string) (int, http.Header, string) {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header, string(body)
	}
	index, err := fs.ReadFile(web.Static(), "index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/s/", "/s/AAECAwQFBgcICQoL"} {
		status, header, body := get(path)
		if status != http.StatusOK || body != string(index) || !strings.HasPrefix(header.Get("Content-Type"), "text/html") {
			t.Errorf("GET %s: %d, %s", path, status, header.Get("Content-Type"))
		}
		if !strings.Contains(header.Get("Content-Security-Policy"), "default-src 'none'") {
			t.Errorf("GET %s: no content security policy", path)
		}
	}
	err = fs.WalkDir(web.Static(), "assets", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		want, err := fs.ReadFile(web.Static(), name)
		if err != nil {
			return err
		}
		status, header, body := get("/s/" + name)
		if status != http.StatusOK || body != string(want) {
			t.Errorf("GET /s/%s: %d", name, status)
		}
		// A script or a style sheet served as anything else is refused by the browser, since
		// every answer says nosniff.
		for suffix, contentType := range map[string]string{".js": "text/javascript", ".mjs": "text/javascript", ".css": "text/css"} {
			if strings.HasSuffix(name, suffix) && !strings.HasPrefix(header.Get("Content-Type"), contentType) {
				t.Errorf("GET /s/%s: Content-Type %q", name, header.Get("Content-Type"))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
