// Command piru-shares runs the Piru share server: it stores sealed blobs for public share links
// and serves the page that opens them.
//
// Every flag can also be set through the environment variable named in its help text; a flag on
// the command line wins.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kageroumado/piru-shares/internal/shares"
	"github.com/kageroumado/piru-shares/internal/store"
	"github.com/kageroumado/piru-shares/web"
	"github.com/kageroumado/piru-shares/wire"
)

func envString(name, def string) string {
	if v, ok := os.LookupEnv(name); ok {
		return v
	}
	return def
}

// envInt is the whole number in the environment variable name, or def when it is unset.
func envInt(name string, def int) (int, error) {
	v, ok := os.LookupEnv(name)
	if !ok {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("$%s: %q is not a whole number", name, v)
	}
	return n, nil
}

// envDuration is the duration in the environment variable name, or def when it is unset.
func envDuration(name string, def time.Duration) (time.Duration, error) {
	v, ok := os.LookupEnv(name)
	if !ok {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("$%s: %w", name, err)
	}
	return d, nil
}

// byteSize is a flag value in bytes, written as a whole number with an optional KiB, MiB or GiB.
type byteSize int64

func parseByteSize(s string) (byteSize, error) {
	units := []struct {
		suffix string
		factor int64
	}{{"KiB", 1 << 10}, {"MiB", 1 << 20}, {"GiB", 1 << 30}, {"", 1}}
	for _, u := range units {
		if digits, ok := strings.CutSuffix(s, u.suffix); ok {
			n, err := strconv.ParseInt(strings.TrimSpace(digits), 10, 64)
			if err != nil || n < 0 || n > (1<<62)/u.factor {
				break
			}
			return byteSize(n * u.factor), nil
		}
	}
	return 0, fmt.Errorf("%q is not a size such as 512MiB or 4GiB", s)
}

func (b *byteSize) Set(s string) error {
	v, err := parseByteSize(s)
	if err == nil {
		*b = v
	}
	return err
}

func (b byteSize) String() string {
	for _, u := range []struct {
		suffix string
		factor byteSize
	}{{"GiB", 1 << 30}, {"MiB", 1 << 20}, {"KiB", 1 << 10}} {
		if b >= u.factor && b%u.factor == 0 {
			return strconv.FormatInt(int64(b/u.factor), 10) + u.suffix
		}
	}
	return strconv.FormatInt(int64(b), 10)
}

// envByteSize is the size in the environment variable name, or def when it is unset.
func envByteSize(name string, def int64) (byteSize, error) {
	v, ok := os.LookupEnv(name)
	if !ok {
		return byteSize(def), nil
	}
	b, err := parseByteSize(v)
	if err != nil {
		return 0, fmt.Errorf("$%s: %w", name, err)
	}
	return b, nil
}

type config struct {
	listen         string
	adminListen    string
	dataDir        string
	clientIPHeader string
	powBits        int
	storeBudget    byteSize
	minFree        byteSize
	statsInterval  time.Duration
}

func parseConfig(args []string) (config, error) {
	var c config
	fs := flag.NewFlagSet("piru-shares", flag.ContinueOnError)
	fs.StringVar(&c.listen, "listen", envString("PIRU_SHARES_LISTEN", "127.0.0.1:8789"), "address to listen on; loopback when a reverse proxy is in front ($PIRU_SHARES_LISTEN)")
	fs.StringVar(&c.adminListen, "admin-listen", envString("PIRU_SHARES_ADMIN_LISTEN", ""), "loopback address for the operator's stats and takedown, such as 127.0.0.1:8790; off when empty ($PIRU_SHARES_ADMIN_LISTEN)")
	fs.StringVar(&c.dataDir, "data", envString("PIRU_SHARES_DATA", ""), "data directory, required ($PIRU_SHARES_DATA)")
	fs.StringVar(&c.clientIPHeader, "client-ip-header", envString("PIRU_SHARES_CLIENT_IP_HEADER", ""), "header in which the reverse proxy in front passes the caller's address, such as X-Forwarded-For; needs a loopback -listen ($PIRU_SHARES_CLIENT_IP_HEADER)")
	// A value in the environment that does not parse is an error, as it is on the command
	// line: a default taken in its place would leave the operator's limit unset without a word.
	defaults := shares.DefaultLimits()
	powBits, err := envInt("PIRU_SHARES_POW_BITS", defaults.PoWBits)
	if err != nil {
		return c, err
	}
	if c.storeBudget, err = envByteSize("PIRU_SHARES_STORE_BUDGET", defaults.StoreBudget); err != nil {
		return c, err
	}
	if c.minFree, err = envByteSize("PIRU_SHARES_MIN_FREE", defaults.MinFreeBytes); err != nil {
		return c, err
	}
	statsInterval, err := envDuration("PIRU_SHARES_STATS_INTERVAL", 15*time.Minute)
	if err != nil {
		return c, err
	}
	fs.IntVar(&c.powBits, "pow-bits", powBits, "leading zero bits a create's proof of work must reach, 0 to 32; 0 asks for none, for a server only its owner can reach ($PIRU_SHARES_POW_BITS)")
	fs.Var(&c.storeBudget, "store-budget", "largest the database may grow before creates are refused, such as 512MiB ($PIRU_SHARES_STORE_BUDGET)")
	fs.Var(&c.minFree, "min-free", "free space a create must leave on the data directory's file system, such as 4GiB ($PIRU_SHARES_MIN_FREE)")
	fs.DurationVar(&c.statsInterval, "stats-interval", statsInterval, "how often to log aggregate counts ($PIRU_SHARES_STATS_INTERVAL)")
	if err := fs.Parse(args); err != nil {
		return c, err
	}
	if fs.NArg() > 0 {
		return c, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if c.dataDir == "" {
		return c, errors.New("-data is required")
	}
	if c.powBits < 0 || c.powBits > wire.PoWMaxBits {
		return c, fmt.Errorf("-pow-bits is 0 to %d", wire.PoWMaxBits)
	}
	if c.statsInterval <= 0 {
		return c, errors.New("-stats-interval must be positive")
	}
	loopback, err := isLoopback(c.listen)
	if err != nil {
		return c, fmt.Errorf("-listen: %w", err)
	}
	// The rate limiter trusts the client-address header, which only the reverse proxy may set:
	// a listener anyone else can reach would let them choose their own rate-limit key.
	if c.clientIPHeader != "" && !loopback {
		return c, errors.New("-client-ip-header needs a loopback -listen address")
	}
	if c.adminListen != "" {
		// The admin listener has no password: whoever can reach it can take any share down.
		loopback, err := isLoopback(c.adminListen)
		if err != nil {
			return c, fmt.Errorf("-admin-listen: %w", err)
		}
		if !loopback {
			return c, errors.New("-admin-listen must be a loopback address, such as 127.0.0.1:8790")
		}
		if c.adminListen == c.listen {
			return c, errors.New("-admin-listen and -listen are the same address")
		}
	}
	return c, nil
}

// isLoopback reports whether a listen address names a loopback IP. A host name, localhost
// included, is not one: what it resolves to is decided elsewhere.
func isLoopback(listen string) (bool, error) {
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		return false, err
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback(), nil
}

// versionLine is what piru-shares -version prints: the release and the protocol version.
func versionLine() string {
	return fmt.Sprintf("piru-shares %s (protocol %d)", shares.Release, wire.ProtocolVersion)
}

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	if err := run(log); err != nil {
		log.Error("exiting", "err", err)
		os.Exit(1)
	}
}

// newHTTPServer returns a server with the timeouts every listener here uses. A request has
// 10 s for its headers and 30 s in all to arrive; an upload's own, shorter deadline is set when
// its body starts (shares.Limits). An answer has 60 s.
func newHTTPServer(addr string, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          slog.NewLogLogger(slog.DiscardHandler, slog.LevelError),
	}
}

func run(log *slog.Logger) error {
	if len(os.Args) == 2 && (os.Args[1] == "-version" || os.Args[1] == "--version") {
		fmt.Println(versionLine())
		return nil
	}
	cfg, err := parseConfig(os.Args[1:])
	if err != nil {
		return err
	}
	st, err := store.Open(cfg.dataDir)
	if err != nil {
		return err
	}
	defer st.Close()

	limits := shares.DefaultLimits()
	limits.PoWBits = cfg.powBits
	limits.StoreBudget = int64(cfg.storeBudget)
	limits.MinFreeBytes = int64(cfg.minFree)
	free := freeBytes(cfg.dataDir)
	switch {
	case free == nil:
		log.Warn("free disk space cannot be read on this system; only -store-budget bounds the database")
	default:
		if n, err := free(); err == nil && n < limits.MinFreeBytes {
			log.Warn("the data directory has less free space than -min-free; creates are refused until it has more",
				"free", byteSize(n).String(), "min_free", cfg.minFree.String())
		}
	}

	srv, err := shares.New(shares.Options{
		Store:          st,
		Limits:         limits,
		ClientIPHeader: cfg.clientIPHeader,
		Static:         web.Static(),
		Logger:         log,
		FreeBytes:      free,
	})
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	servers := []*http.Server{newHTTPServer(cfg.listen, srv)}
	if cfg.adminListen != "" {
		servers = append(servers, newHTTPServer(cfg.adminListen, srv.Admin()))
	}
	errc := make(chan error, len(servers))
	for _, hs := range servers {
		ln, err := net.Listen("tcp", hs.Addr)
		if err != nil {
			return err
		}
		go func() { errc <- hs.Serve(ln) }()
	}

	go srv.RunJanitor(ctx, time.Minute)
	go func() {
		t := time.NewTicker(cfg.statsInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				srv.LogStats()
			}
		}
	}()

	if cfg.powBits == 0 {
		log.Warn("-pow-bits is 0: a create costs its caller nothing but the request, so only the per-address limits bound them")
	}
	log.Info("piru-shares starting", "release", shares.Release, "listen", cfg.listen, "admin_listen", cfg.adminListen,
		"client_ip_header", cfg.clientIPHeader, "pow_bits", cfg.powBits,
		"store_budget", cfg.storeBudget.String(), "min_free", cfg.minFree.String())

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	log.Info("piru-shares shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, hs := range servers {
		if err := hs.Shutdown(shutdownCtx); err != nil {
			return err
		}
	}
	srv.LogStats()
	return nil
}
