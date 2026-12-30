// Package shares is the Piru share server's HTTP service: it stores sealed blobs for public
// share links, hands them to whoever asks by id, and serves the page that opens them. It holds
// no key and reads no blob.
package shares

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/kageroumado/piru-shares/internal/store"
	"github.com/kageroumado/piru-shares/wire"
)

// Limits are the contract's numbers; tests shrink some of them.
type Limits struct {
	// PoWBits is the leading zero bits a create's proof of work must reach; 0 asks for none.
	PoWBits      int
	ChallengeTTL time.Duration // how long a challenge is valid

	// A create without X-TTL-Seconds lives DefaultTTL. A named lifetime is MinTTL to MaxTTL, or 0
	// with AllowIndefinite: such a share ends once nobody has opened it for IdleTTL, counted
	// from the midnight (UTC) that began the day of its last view.
	DefaultTTL      time.Duration
	MinTTL          time.Duration
	MaxTTL          time.Duration
	AllowIndefinite bool
	IdleTTL         time.Duration

	// Rates, per address; its network gets four times each. Every API request spends one of
	// RequestsPerMinute, a create also one of CreatesPerHour and of CreatesPerDay, an update one
	// of UpdatesPerHour. BytesPerDay is what an address may add to storage in a UTC day: a
	// create's blob, and an update's growth over the blob it replaces.
	RequestsPerMinute int
	CreatesPerHour    int
	CreatesPerDay     int64
	UpdatesPerHour    int
	BytesPerDay       int64

	// Disk. A create or a growing update is refused with 503 when the database would pass
	// StoreBudget or the file system would keep less than MinFreeBytes free.
	StoreBudget  int64
	MinFreeBytes int64

	// Memory, in two pools that cannot starve each other, each waited on for up to HeavyWait
	// before a 503:
	//  - uploads: request bodies arriving, at most UploadBudget bytes in all (reserved by
	//    Content-Length, or the largest blob without one), UploadsPerIP bodies at once per
	//    address and twice that per network. A body must arrive within UploadGrace plus its
	//    length at UploadMinRate bytes a second.
	//  - reads: ReadConcurrency blobs being read and written out, ReadsPerIP per address and
	//    twice that per network, with HeavyIO to write one out.
	UploadBudget    int64
	UploadsPerIP    int
	UploadGrace     time.Duration
	UploadMinRate   int64
	ReadConcurrency int
	ReadsPerIP      int
	HeavyWait       time.Duration
	HeavyIO         time.Duration
}

// DefaultLimits are the values of share protocol v1.
func DefaultLimits() Limits {
	return Limits{
		// About 65,000 hashes: 40 to 120 ms on a phone.
		PoWBits:      16,
		ChallengeTTL: 120 * time.Second,

		DefaultTTL:      30 * 24 * time.Hour,
		MinTTL:          time.Hour,
		MaxTTL:          365 * 24 * time.Hour,
		AllowIndefinite: true,
		IdleTTL:         30 * 24 * time.Hour,

		RequestsPerMinute: 300,
		CreatesPerHour:    10,
		CreatesPerDay:     30,
		UpdatesPerHour:    60,
		BytesPerDay:       4 << 20,

		// Sized for a small host; cmd/piru-shares sets both from -store-budget and -min-free.
		StoreBudget:  512 << 20,
		MinFreeBytes: 4 << 30,

		// Peak: 4 MiB of arriving bodies (64 of the largest) and 128 blobs being written out,
		// 8 MiB: with SQLite's copies about 25 MB, and near 60 MB with the runtime (README).
		// The largest body may take 5 s + 4 s to arrive.
		UploadBudget:    4 << 20,
		UploadsPerIP:    2,
		UploadGrace:     5 * time.Second,
		UploadMinRate:   16 << 10,
		ReadConcurrency: 128,
		ReadsPerIP:      16,
		HeavyWait:       5 * time.Second,
		HeavyIO:         20 * time.Second,
	}
}

// Options configure a Server.
type Options struct {
	Store  *store.Store
	Clock  Clock
	Limits Limits
	// ClientIPHeader names the request header in which a trusted reverse proxy passes the
	// caller's address (X-Forwarded-For, CF-Connecting-IP). Empty means the socket peer is the
	// caller.
	ClientIPHeader string
	// Static holds the viewer: index.html and the files in assets/. Nil serves no viewer, and
	// every path under /s/ answers 404.
	Static fs.FS
	Logger *slog.Logger
	// FreeBytes reports the space left on the data directory's file system; nil skips the
	// MinFreeBytes check.
	FreeBytes func() (int64, error)
}

// Server is the share server's http.Handler.
type Server struct {
	store    *store.Store
	clock    Clock
	lim      Limits
	ipHeader string
	viewer   *viewer
	log      *slog.Logger
	free     func() (int64, error)

	challenges *challenger
	ipReq      ipLimiter
	ipCreate   ipLimiter
	ipUpdate   ipLimiter
	dayCreates *dailyBudget
	dayBytes   *dailyBudget
	uploads    *slots
	reads      *slots

	stats   counters
	refused [refusalCount]atomic.Int64
}

type counters struct {
	requests, created, updated, deleted, read, notModified, viewWrites atomic.Int64
	notFound, authFailures, takedowns, expired, idlePurged, errors     atomic.Int64
	// headerUnread counts requests whose configured client-address header was absent or held
	// no address: those callers all share the proxy's own rate-limit key.
	headerUnread atomic.Int64
}

// refusal is why a request was turned away by a limit. Counted per reason, with no identifiers,
// so the stats show which limit legitimate users (say, many behind one shared address) hit.
type refusal int

const (
	refusedNone        refusal = iota // not refused
	refusedIPRate                     // 429: the address's or network's request rate
	refusedCreateRate                 // 429: its creates for the hour
	refusedCreateDay                  // 429: its creates for the day
	refusedUpdateRate                 // 429: its updates for the hour
	refusedDailyBytes                 // 429: its stored bytes for the day
	refusedChallenge                  // 400 "challenge": unknown or expired
	refusedPoW                        // 400 "proof of work": the solution falls short
	refusedUploads                    // 503: the upload pool
	refusedReads                      // 503: the read pool
	refusedStoreBudget                // 503: StoreBudget
	refusedDiskFloor                  // 503: MinFreeBytes, or free space could not be read
	refusalCount
)

var refusalNames = [refusalCount]string{
	"", "refused_ip_rate", "refused_create_rate", "refused_create_day", "refused_update_rate",
	"refused_daily_bytes", "refused_challenge", "refused_pow", "refused_uploads", "refused_reads",
	"refused_store_budget", "refused_disk_floor",
}

// New returns a Server. It fails when Static is set and holds no usable viewer.
func New(o Options) (*Server, error) {
	if o.Store == nil {
		return nil, errors.New("shares: a store is required")
	}
	if o.Clock == nil {
		o.Clock = SystemClock{}
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	lim := o.Limits
	if lim.PoWBits < 0 || lim.PoWBits > wire.PoWMaxBits {
		return nil, errors.New("shares: proof-of-work bits are 0 to 32")
	}
	s := &Server{
		store: o.Store, clock: o.Clock, lim: lim, ipHeader: o.ClientIPHeader,
		log: o.Logger, free: o.FreeBytes,
		challenges: newChallenger(),
		ipReq:      newIPLimiter(o.Clock, lim.RequestsPerMinute, float64(lim.RequestsPerMinute)),
		ipCreate:   newIPLimiter(o.Clock, lim.CreatesPerHour, float64(lim.CreatesPerHour)/60),
		ipUpdate:   newIPLimiter(o.Clock, lim.UpdatesPerHour, float64(lim.UpdatesPerHour)/60),
		dayCreates: newDailyBudget(o.Clock, lim.CreatesPerDay),
		dayBytes:   newDailyBudget(o.Clock, lim.BytesPerDay),
		uploads:    newSlots(max(lim.UploadBudget, wire.MaxWire)),
		reads:      newSlots(int64(lim.ReadConcurrency)),
	}
	if o.Static != nil {
		v, err := loadViewer(o.Static)
		if err != nil {
			return nil, err
		}
		s.viewer = v
	}
	return s, nil
}

// contentSecurityPolicy lets the viewer load its own scripts, styles and images and talk to its
// own host, and nothing else: no inline script, no other origin, no frame around it. Trusted
// Types with no policy make every string-to-markup sink (innerHTML, document.write) throw, so a
// share's text can reach the page only as text, whatever a later change to the viewer writes.
const contentSecurityPolicy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; " +
	"connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'; " +
	"require-trusted-types-for 'script'; trusted-types 'none'"

// setCommonHeaders sets what every answer carries, the API's included: a blob or a JSON answer
// opened as a page can then load and run nothing either. The two Cross-Origin policies put the
// viewer in a browsing context group of its own, so a page that opened it keeps no handle to its
// window, and let no page of another origin load an answer into its own process, as an image or
// a script, whatever the answer's type.
func setCommonHeaders(h http.Header) {
	h.Set("Content-Security-Policy", contentSecurityPolicy)
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Robots-Tag", "noindex, nofollow, noarchive")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
}

const (
	apiPrefix    = "/api/s/"
	viewerPrefix = "/s/"
	assetsPrefix = "/s/assets/"
)

// ServeHTTP routes by the path exactly as it was sent: a percent-encoded spelling of an id or a
// file name is another path, and answers 404.
//
//	GET    /api/s/health       what this server speaks and allows
//	GET    /api/s/challenge    a proof-of-work challenge
//	PUT    /api/s/{id}         create (If-None-Match: *) or update (Authorization)
//	GET    /api/s/{id}         the blob
//	DELETE /api/s/{id}         revoke
//	GET    /s/, /s/{id}        the viewer's page
//	GET    /s/assets/{file}    the viewer's files
//
// HEAD is answered wherever GET is. Every API request spends one of its address's requests; the
// viewer's files are served from memory and spend none.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.stats.requests.Add(1)
	setCommonHeaders(w.Header())
	if s.ipHeader != "" {
		if _, ok := s.headerAddr(r); !ok {
			s.stats.headerUnread.Add(1)
		}
	}
	path := r.URL.EscapedPath()
	reads := r.Method == http.MethodGet || r.Method == http.MethodHead
	switch {
	case strings.HasPrefix(path, apiPrefix):
		if ok, wait := s.ipReq.allow(s.clientKeys(r)); !ok {
			closeUnread(w, r)
			s.tooMany(w, refusedIPRate, wait)
			return
		}
		switch name := path[len(apiPrefix):]; {
		case name == "health" || name == "challenge":
			if !reads {
				methodNotAllowed(w, r, "GET, HEAD")
				return
			}
			if name == "health" {
				s.health(w)
			} else {
				s.challenge(w)
			}
		case reads:
			s.get(w, r, name)
		case r.Method == http.MethodPut:
			s.put(w, r, name)
		case r.Method == http.MethodDelete:
			s.delete(w, r, name)
		default:
			methodNotAllowed(w, r, "GET, HEAD, PUT, DELETE")
		}
	case s.viewer != nil && strings.HasPrefix(path, viewerPrefix):
		page, ok := s.viewer.find(path)
		switch {
		case !ok:
			s.notFound(w, r)
		case !reads:
			methodNotAllowed(w, r, "GET, HEAD")
		default:
			page.serve(w, r)
		}
	default:
		s.notFound(w, r)
	}
}

// clientKeys are the rate-limit keys for the caller. The narrow key is the IPv4 address or the
// IPv6 /48, the largest block one site is normally given, so rotating addresses inside it buys
// nothing. The wide key is the caller's network: the IPv4 /24 or the IPv6 /40, so a provider
// handing out many addresses or /48s does not multiply a budget.
func (s *Server) clientKeys(r *http.Request) ipKeys {
	addr, ok := s.clientAddr(r)
	if !ok {
		return ipKeys{narrow: "invalid", wide: "invalid"}
	}
	narrow, wide := addr.String(), 24
	if addr.Is6() {
		p48, _ := addr.Prefix(48)
		narrow, wide = p48.String(), 40
	}
	p, _ := addr.Prefix(wide)
	return ipKeys{narrow: narrow, wide: p.String()}
}

// clientAddr is the caller's address. Behind a reverse proxy the socket peer is always the
// proxy, so the address comes from the header the proxy sets (Options.ClientIPHeader): its last
// entry, the one the nearest proxy wrote, since a client can send the earlier ones itself.
// Without a configured header every such header is ignored and the socket peer is the caller,
// as it is for a request whose header is absent or holds no address.
func (s *Server) clientAddr(r *http.Request) (netip.Addr, bool) {
	var addr netip.Addr
	if s.ipHeader != "" {
		addr, _ = s.headerAddr(r)
	}
	if !addr.IsValid() {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			host = r.RemoteAddr
		}
		a, err := netip.ParseAddr(host)
		if err != nil {
			return netip.Addr{}, false
		}
		addr = a
	}
	return addr.Unmap().WithZone(""), true
}

// headerAddr reads the last address of the configured client-address header.
func (s *Server) headerAddr(r *http.Request) (netip.Addr, bool) {
	lines := r.Header.Values(s.ipHeader)
	if len(lines) == 0 {
		return netip.Addr{}, false
	}
	last := lines[len(lines)-1]
	if i := strings.LastIndexByte(last, ','); i >= 0 {
		last = last[i+1:]
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(last))
	return addr, err == nil
}

// ipCaps are the per-holder caps of a pool for a caller at ip: perIP for its address or /48,
// twice that for its network.
func ipCaps(ip ipKeys, perIP int) []slotCap {
	return []slotCap{{key: "n:" + ip.narrow, cap: int64(perIP)}, {key: "w:" + ip.wide, cap: int64(perIP) * 2}}
}

// header returns the single non-empty value of name; a missing or repeated header is refused.
func header(r *http.Request, name string) (string, bool) {
	v := r.Header.Values(name)
	if len(v) != 1 || v[0] == "" {
		return "", false
	}
	return v[0], true
}

// parseDecimal accepts plain decimal digits: no sign, no leading zero, at most 12 of them.
func parseDecimal(s string) (int64, bool) {
	if len(s) == 0 || len(s) > 12 || (len(s) > 1 && s[0] == '0') {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.ParseInt(s, 10, 64)
	return v, err == nil
}

// closeUnread closes the connection after an answer written before the request's body was
// read. net/http then answers at once; to keep the connection it would first read the body,
// and the answer would wait for it.
func closeUnread(w http.ResponseWriter, r *http.Request) {
	if r.ContentLength != 0 {
		w.Header().Set("Connection", "close")
	}
}

// readBody reads the request body into one buffer of size bytes, the declared length or the
// largest blob without one, so a body costs its length once (the upload pool's reservation)
// and never the doubling of a growing buffer.
func readBody(w http.ResponseWriter, r *http.Request, size int64) ([]byte, error) {
	buf := make([]byte, size+1)
	n, err := io.ReadFull(http.MaxBytesReader(w, r.Body, size), buf)
	switch {
	case err == nil:
		return nil, errors.New("body longer than its Content-Length")
	case errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF):
		if r.ContentLength >= 0 && int64(n) != r.ContentLength {
			return nil, err
		}
		return buf[:n], nil
	}
	return nil, err
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func methodNotAllowed(w http.ResponseWriter, r *http.Request, allow string) {
	closeUnread(w, r)
	w.Header().Set("Allow", allow)
	writeError(w, http.StatusMethodNotAllowed, "method not allowed")
}

// notFound is the one 404 this server gives: no body, and the same headers whatever the reason.
// An id that never existed, one that expired, one nobody opened for the idle time, one its
// owner revoked, one the operator took down and a path that names nothing all get these bytes.
func (s *Server) notFound(w http.ResponseWriter, r *http.Request) {
	s.stats.notFound.Add(1)
	closeUnread(w, r)
	w.WriteHeader(http.StatusNotFound)
}

func (s *Server) unauthorized(w http.ResponseWriter, r *http.Request) {
	s.stats.authFailures.Add(1)
	closeUnread(w, r)
	w.Header().Set("WWW-Authenticate", "Bearer")
	writeError(w, http.StatusUnauthorized, "unauthorized")
}

// busy answers 503 with a short Retry-After: a pool was full.
func (s *Server) busy(w http.ResponseWriter, reason refusal) {
	s.refused[reason].Add(1)
	w.Header().Set("Retry-After", "5")
	writeError(w, http.StatusServiceUnavailable, "busy")
}

// tooMany answers 429 with the seconds until the limit that refused has room again.
func (s *Server) tooMany(w http.ResponseWriter, reason refusal, wait time.Duration) {
	s.refused[reason].Add(1)
	w.Header().Set("Retry-After", strconv.FormatInt(retryAfter(wait), 10))
	writeError(w, http.StatusTooManyRequests, "rate limited")
}

// internal answers 500 and logs the operation and error. Store errors come from parameterized
// SQL and never contain the ids, hashes or blobs bound into it.
func (s *Server) internal(w http.ResponseWriter, op string, err error) {
	s.stats.errors.Add(1)
	s.log.Error("request failed", "op", op, "err", err)
	writeError(w, http.StatusInternalServerError, "internal error")
}

// Swept counts what one janitor pass removed.
type Swept = store.Expired

// Sweep runs one janitor pass: the shares that have ended leave the store, then the in-memory
// rate-limit buckets that have refilled are dropped.
func (s *Server) Sweep() (Swept, error) {
	e, err := s.store.Expire(s.clock.Now().Unix(), int64(s.lim.IdleTTL/time.Second))
	s.stats.expired.Add(e.Timed)
	s.stats.idlePurged.Add(e.Idle)
	s.ipReq.sweep()
	s.ipCreate.sweep()
	s.ipUpdate.sweep()
	return e, err
}

// RunJanitor calls Sweep every interval until ctx ends.
func (s *Server) RunJanitor(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			e, err := s.Sweep()
			if err != nil {
				s.stats.errors.Add(1)
				s.log.Error("janitor failed", "err", err)
				continue
			}
			if e.Timed+e.Idle > 0 {
				s.log.Info("janitor", "expired", e.Timed, "idle_purged", e.Idle)
			}
		}
	}
}

// Stats are aggregate counts since the process started and of what the store holds now. Nothing
// in them names a share or a caller.
type Stats struct {
	Release string `json:"release"`

	Shares        int64            `json:"shares"`
	Indefinite    int64            `json:"indefinite"`
	Bytes         int64            `json:"bytes"`
	BySize        map[string]int64 `json:"bySize"`
	DatabaseBytes int64            `json:"databaseBytes"`
	// OldestDay and NewestDay are the UTC midnights of the earliest and latest creation, absent
	// when there is no share.
	OldestDay *int64 `json:"oldestDay"`
	NewestDay *int64 `json:"newestDay"`

	Requests     int64 `json:"requests"`
	Created      int64 `json:"created"`
	Updated      int64 `json:"updated"`
	Deleted      int64 `json:"deleted"`
	Read         int64 `json:"read"`
	NotModified  int64 `json:"notModified"`
	ViewWrites   int64 `json:"viewWrites"`
	NotFound     int64 `json:"notFound"`
	AuthFailures int64 `json:"authFailures"`
	Takedowns    int64 `json:"takedowns"`
	Expired      int64 `json:"expired"`
	IdlePurged   int64 `json:"idlePurged"`
	Errors       int64 `json:"errors"`

	RateKeys             int              `json:"rateKeys"`
	ClientIPHeaderUnread int64            `json:"clientIPHeaderUnread"`
	Refused              map[string]int64 `json:"refused"`
}

// Stats reads the counters and the store's totals.
func (s *Server) Stats() (Stats, error) {
	t, err := s.store.Totals()
	if err != nil {
		return Stats{}, err
	}
	used, err := s.store.Used()
	if err != nil {
		return Stats{}, err
	}
	st := Stats{
		Release: Release,
		Shares:  t.Shares, Indefinite: t.Indefinite, Bytes: t.Bytes, BySize: map[string]int64{}, DatabaseBytes: used,
		Requests: s.stats.requests.Load(), Created: s.stats.created.Load(), Updated: s.stats.updated.Load(),
		Deleted: s.stats.deleted.Load(), Read: s.stats.read.Load(), NotModified: s.stats.notModified.Load(),
		ViewWrites: s.stats.viewWrites.Load(), NotFound: s.stats.notFound.Load(),
		AuthFailures: s.stats.authFailures.Load(), Takedowns: s.stats.takedowns.Load(),
		Expired: s.stats.expired.Load(), IdlePurged: s.stats.idlePurged.Load(), Errors: s.stats.errors.Load(),
		RateKeys:             s.ipReq.size() + s.ipCreate.size() + s.ipUpdate.size() + s.dayCreates.size() + s.dayBytes.size(),
		ClientIPHeaderUnread: s.stats.headerUnread.Load(),
		Refused:              map[string]int64{},
	}
	for size, n := range t.BySize {
		st.BySize[strconv.FormatInt(size, 10)] = n
	}
	if t.Shares > 0 {
		st.OldestDay, st.NewestDay = &t.OldestDay, &t.NewestDay
	}
	for r := refusedNone + 1; r < refusalCount; r++ {
		st.Refused[strings.TrimPrefix(refusalNames[r], "refused_")] = s.refused[r].Load()
	}
	return st, nil
}

// LogStats writes one line of aggregate counts: no identifiers, only totals.
func (s *Server) LogStats() {
	st, err := s.Stats()
	if err != nil {
		s.stats.errors.Add(1)
		s.log.Error("stats failed", "err", err)
		return
	}
	attrs := []any{
		"requests", st.Requests, "created", st.Created, "updated", st.Updated, "deleted", st.Deleted,
		"read", st.Read, "not_modified", st.NotModified, "view_writes", st.ViewWrites,
		"not_found", st.NotFound, "auth_failures", st.AuthFailures, "takedowns", st.Takedowns,
		"expired", st.Expired, "idle_purged", st.IdlePurged, "errors", st.Errors,
		"shares", st.Shares, "indefinite", st.Indefinite, "bytes", st.Bytes, "database_bytes", st.DatabaseBytes,
		"rate_keys", st.RateKeys, "client_ip_header_unread", st.ClientIPHeaderUnread,
	}
	for r := refusedNone + 1; r < refusalCount; r++ {
		attrs = append(attrs, refusalNames[r], s.refused[r].Load())
	}
	s.log.Info("stats", attrs...)
}
