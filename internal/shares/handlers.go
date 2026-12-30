package shares

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kageroumado/piru-shares/internal/store"
	"github.com/kageroumado/piru-shares/wire"
)

// Request and answer headers of the share protocol.
const (
	headerTTL          = "X-TTL-Seconds"
	headerPoWChallenge = "X-PoW-Challenge"
	headerPoWSolution  = "X-PoW-Solution"
	headerUpdated      = "X-Share-Updated"
	headerExpires      = "X-Share-Expires"
	headerIdleExpires  = "X-Share-Idle-Expires"
)

// Errors a client acts on: with either, it asks for a new challenge and solves again.
const (
	errChallenge   = "challenge"
	errProofOfWork = "proof of work"
)

func (s *Server) idle() int64 { return int64(s.lim.IdleTTL / time.Second) }

// health says which protocol this server speaks, which release it is and what a create may ask
// for, so a client can tell a share server from any other host before it uploads.
func (s *Server) health(w http.ResponseWriter) {
	writeJSON(w, http.StatusOK, struct {
		Version          int    `json:"version"`
		Release          string `json:"release"`
		MaxBytes         int    `json:"maxBytes"`
		PoWBits          int    `json:"powBits"`
		DefaultTTL       int64  `json:"defaultTTLSeconds"`
		MaxTTL           int64  `json:"maxTTLSeconds"`
		AllowsIndefinite bool   `json:"allowsIndefinite"`
		InactivityExpiry int64  `json:"inactivityExpirySeconds"`
	}{
		Version: wire.ProtocolVersion, Release: Release, MaxBytes: wire.MaxWire, PoWBits: s.lim.PoWBits,
		DefaultTTL: int64(s.lim.DefaultTTL / time.Second), MaxTTL: int64(s.lim.MaxTTL / time.Second),
		AllowsIndefinite: s.lim.AllowIndefinite, InactivityExpiry: s.idle(),
	})
}

// challenge: GET /api/s/challenge → {"challenge","bits","expires"}. The server remembers
// nothing about it (challenger).
func (s *Server) challenge(w http.ResponseWriter) {
	expires := s.clock.Now().Unix() + int64(s.lim.ChallengeTTL/time.Second)
	writeJSON(w, http.StatusOK, struct {
		Challenge string `json:"challenge"`
		Bits      int    `json:"bits"`
		Expires   int64  `json:"expires"`
	}{s.challenges.mint(expires), s.lim.PoWBits, expires})
}

// etag is a blob's entity tag: the first 12 bytes of its SHA-256, quoted. It changes with every
// update, since every seal draws a new nonce.
func etag(blob []byte) string {
	sum := sha256.Sum256(blob)
	return `"` + wire.Encode(sum[:12]) + `"`
}

// etagMatches reports whether an If-None-Match header names tag: as *, or in its list, compared
// weakly as a GET's condition is.
func etagMatches(values []string, tag string) bool {
	for _, line := range values {
		for _, candidate := range strings.Split(line, ",") {
			candidate = strings.TrimSpace(candidate)
			if candidate == "*" || strings.TrimPrefix(candidate, "W/") == tag {
				return true
			}
		}
	}
	return false
}

// shareHeaders describe a share beside its blob: the hour it was last written and when it ends.
// A share with a fixed lifetime carries X-Share-Expires, a whole hour; one that ends when idle
// carries X-Share-Idle-Expires, the midnight it would end at if nobody opened it again. None of
// them tells a reader a write's time more finely than the hour, and the entity tag is a
// function of the blob alone.
func (s *Server) shareHeaders(h http.Header, tag string, updatedHour int64, indefinite bool, expiresAt, lastViewedDay int64) {
	h.Set("ETag", tag)
	h.Set(headerUpdated, strconv.FormatInt(updatedHour, 10))
	if indefinite {
		h.Set(headerIdleExpires, strconv.FormatInt(lastViewedDay+s.idle(), 10))
	} else {
		h.Set(headerExpires, strconv.FormatInt(expiresAt, 10))
	}
}

// get: GET /api/s/{id} → the wire blob, or 304 when If-None-Match names its entity tag. Either
// answer counts as a view of a share that ends when idle: the first of a UTC day moves its day
// forward, with one write, and the rest of that day write nothing.
func (s *Server) get(w http.ResponseWriter, r *http.Request, id string) {
	if !wire.ValidID(id) {
		s.notFound(w, r)
		return
	}
	release, ok := s.reads.acquire(r.Context(), s.lim.HeavyWait, 1, ipCaps(s.clientKeys(r), s.lim.ReadsPerIP)...)
	if !ok {
		s.busy(w, refusedReads)
		return
	}
	defer release()
	now := s.clock.Now().Unix()
	sh, ok, err := s.store.Get(id, now, s.idle())
	if err != nil {
		s.internal(w, "read", err)
		return
	}
	if !ok {
		s.notFound(w, r)
		return
	}
	if today := store.DayOf(now); sh.Indefinite && sh.LastViewedDay < today {
		// A view that cannot be recorded is still answered: the share then ends as if it had
		// not been opened today.
		switch wrote, err := s.store.Viewed(id, today); {
		case err != nil:
			s.stats.errors.Add(1)
			s.log.Error("request failed", "op", "view", "err", err)
		case wrote:
			s.stats.viewWrites.Add(1)
			sh.LastViewedDay = today
		default:
			sh.LastViewedDay = today
		}
	}
	tag := etag(sh.Blob)
	h := w.Header()
	s.shareHeaders(h, tag, sh.UpdatedHour, sh.Indefinite, sh.ExpiresAt, sh.LastViewedDay)
	if etagMatches(r.Header.Values("If-None-Match"), tag) {
		s.stats.notModified.Add(1)
		w.WriteHeader(http.StatusNotModified)
		return
	}
	s.stats.read.Add(1)
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Length", strconv.Itoa(len(sh.Blob)))
	// The time to write starts once the store's work is done, and a slow reader cannot keep
	// its slot for the server's whole write timeout.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(s.lim.HeavyIO))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(sh.Blob)
}

// put: PUT /api/s/{id} creates a share (If-None-Match: *) or replaces its blob; both carry the
// manage token in Authorization. Everything the headers alone can rule out is refused before a
// byte of the body is read: the id, which of the two it is, a declared length that is none of
// the three, the lifetime.
func (s *Server) put(w http.ResponseWriter, r *http.Request, id string) {
	refuse := func(status int, msg string) {
		closeUnread(w, r)
		writeError(w, status, msg)
	}
	if !wire.ValidID(id) {
		refuse(http.StatusBadRequest, "an id is 16 base64url characters")
		return
	}
	conditions := r.Header.Values("If-None-Match")
	if len(conditions) > 0 && (len(conditions) != 1 || strings.TrimSpace(conditions[0]) != "*") {
		refuse(http.StatusBadRequest, "a create sends If-None-Match: *")
		return
	}
	if r.ContentLength > wire.MaxWire {
		refuse(http.StatusRequestEntityTooLarge, "body too large")
		return
	}
	if r.ContentLength >= 0 && !wire.IsWireLength(int(r.ContentLength)) {
		refuse(http.StatusBadRequest, "a blob is 4125, 16413 or 65565 bytes")
		return
	}
	ttl, named, ok := s.lifetime(r)
	if !ok {
		refuse(http.StatusBadRequest, "X-TTL-Seconds is 0 or 3600 to 31536000")
		return
	}
	if len(conditions) > 0 {
		s.create(w, r, id, ttl, named)
	} else {
		s.update(w, r, id, ttl, named)
	}
}

// lifetime reads X-TTL-Seconds: the seconds a share lives, 0 for one that ends when idle.
// named is false when the request carries no such header.
func (s *Server) lifetime(r *http.Request) (ttl int64, named, ok bool) {
	values := r.Header.Values(headerTTL)
	if len(values) == 0 {
		return 0, false, true
	}
	if len(values) != 1 {
		return 0, true, false
	}
	ttl, ok = parseDecimal(values[0])
	if !ok {
		return 0, true, false
	}
	if ttl == 0 {
		return 0, true, s.lim.AllowIndefinite
	}
	return ttl, true, ttl >= int64(s.lim.MinTTL/time.Second) && ttl <= int64(s.lim.MaxTTL/time.Second)
}

// expiry is the second a share written at now with lifetime ttl ends, 0 for one that ends when
// idle: the first whole hour at or after now + ttl. Lifetimes are round numbers, so an end kept
// to the second would give away the second of the write to anyone who reads the share's
// headers or watches for it to end.
func expiry(now, ttl int64) int64 {
	if ttl == 0 {
		return 0
	}
	return store.HourAfter(now + ttl)
}

// create stores a new share, in this order:
//
//  1. Authorization carries a well-formed manage token (401), and the token creates this id
//     (403): an id is wire.IDFor(token), so nobody without the token can create a share there,
//     a reader who holds the link's key included;
//  2. with PoWBits above zero, X-PoW-Challenge is one this process minted and has not expired
//     (400 "challenge"), and X-PoW-Solution reaches PoWBits for this challenge and this id
//     (400 "proof of work"). The id is hashed with the solution and can be created once, so a
//     solution buys one create;
//  3. the caller's address has a create left this hour and this day, and room for the blob in
//     its day's bytes (429 with Retry-After). What the day was charged is given back when
//     nothing is stored;
//  4. the database stays under StoreBudget and the disk above MinFreeBytes (503);
//  5. the body arrives (upload) and is a wire blob: one of the three lengths, first byte 0x01
//     (400);
//  6. no live share has the id (409).
func (s *Server) create(w http.ResponseWriter, r *http.Request, id string, ttl int64, named bool) {
	refuse := func(status int, msg string) {
		closeUnread(w, r)
		writeError(w, status, msg)
	}
	token, wellFormed := bearer(r)
	if !wellFormed {
		s.unauthorized(w, r)
		return
	}
	if wire.IDFor(token) != id {
		s.stats.authFailures.Add(1)
		refuse(http.StatusForbidden, "the token does not create this id")
		return
	}
	manageHash := wire.ManageHash(token)
	now := s.clock.Now().Unix()
	if s.lim.PoWBits > 0 {
		challenge, ok1 := header(r, headerPoWChallenge)
		solution, ok2 := header(r, headerPoWSolution)
		if !ok1 || !ok2 || s.challenges.check(challenge, now) != challengeValid {
			s.refused[refusedChallenge].Add(1)
			refuse(http.StatusBadRequest, errChallenge)
			return
		}
		if !wire.CheckPoW(challenge, id, solution, s.lim.PoWBits) {
			s.refused[refusedPoW].Add(1)
			refuse(http.StatusBadRequest, errProofOfWork)
			return
		}
	}
	ip := s.clientKeys(r)
	if ok, wait := s.ipCreate.allow(ip); !ok {
		closeUnread(w, r)
		s.tooMany(w, refusedCreateRate, wait)
		return
	}
	if ok, wait := s.dayCreates.take(ip, 1); !ok {
		closeUnread(w, r)
		s.tooMany(w, refusedCreateDay, wait)
		return
	}
	// A body without a declared length is charged as the largest blob until it has arrived.
	charged := r.ContentLength
	if charged < 0 {
		charged = wire.MaxWire
	}
	if ok, wait := s.dayBytes.take(ip, charged); !ok {
		s.dayCreates.give(ip, 1)
		closeUnread(w, r)
		s.tooMany(w, refusedDailyBytes, wait)
		return
	}
	stored := false
	defer func() {
		if !stored {
			s.dayCreates.give(ip, 1)
			s.dayBytes.give(ip, charged)
		}
	}()
	if !s.admit(w, r, charged) {
		return
	}
	blob, release, ok := s.upload(w, r, ip)
	if !ok {
		return
	}
	defer release()
	if actual := int64(len(blob)); actual < charged {
		s.dayBytes.give(ip, charged-actual)
		charged = actual
	}
	if !named {
		ttl = int64(s.lim.DefaultTTL / time.Second)
	}
	expires := expiry(now, ttl)
	err := s.store.Create(id, blob, manageHash, now, expires, s.idle())
	if errors.Is(err, store.ErrExists) {
		writeError(w, http.StatusConflict, "the id is taken")
		return
	}
	if err != nil {
		s.internal(w, "create", err)
		return
	}
	stored = true
	s.stats.created.Add(1)
	s.shareHeaders(w.Header(), etag(blob), store.HourOf(now), expires == 0, expires, store.DayOf(now))
	w.WriteHeader(http.StatusCreated)
}

// bearer reads Authorization: Bearer <base64url of the 32-byte manage token>.
func bearer(r *http.Request) ([]byte, bool) {
	value, ok := header(r, "Authorization")
	if !ok {
		return nil, false
	}
	scheme, text, found := strings.Cut(value, " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return nil, false
	}
	token, err := wire.DecodeLen(text, wire.ManageTokenLen)
	return token, err == nil
}

// owner checks a request's manage token against the share's stored hash, before any body is
// read. The comparison takes the same time whether or not the hashes agree, and runs against
// zeros for an id with no live share, so how long a refusal takes says nothing about the hash
// or about whether the id exists. It answers 401 for a missing, malformed or wrong token and
// 404 for an id with no live share.
func (s *Server) owner(w http.ResponseWriter, r *http.Request, id string, now int64) (presented [32]byte, meta store.Meta, ok bool) {
	token, wellFormed := bearer(r)
	if !wellFormed {
		s.unauthorized(w, r)
		return presented, meta, false
	}
	meta, found, err := s.store.Meta(id, now, s.idle())
	if err != nil {
		closeUnread(w, r)
		s.internal(w, "owner", err)
		return presented, meta, false
	}
	presented = wire.ManageHash(token)
	match := subtle.ConstantTimeCompare(presented[:], meta.ManageHash[:]) == 1
	if !found {
		s.notFound(w, r)
		return presented, meta, false
	}
	if !match {
		s.unauthorized(w, r)
		return presented, meta, false
	}
	return presented, meta, true
}

// update replaces a share's blob for the holder of its manage token and counts as a view. The
// token is checked first (owner). Then the caller's address needs an update left this hour
// (429); a blob larger than the one it replaces is charged its growth against the address's
// day and admitted like a create's (429, 503). X-TTL-Seconds, when sent, restarts the share's
// lifetime from now; without it the share ends when it would have.
func (s *Server) update(w http.ResponseWriter, r *http.Request, id string, ttl int64, named bool) {
	now := s.clock.Now().Unix()
	presented, meta, ok := s.owner(w, r, id, now)
	if !ok {
		return
	}
	ip := s.clientKeys(r)
	if ok, wait := s.ipUpdate.allow(ip); !ok {
		closeUnread(w, r)
		s.tooMany(w, refusedUpdateRate, wait)
		return
	}
	size := r.ContentLength
	if size < 0 {
		size = wire.MaxWire
	}
	charged := max(0, size-meta.Size)
	if ok, wait := s.dayBytes.take(ip, charged); !ok {
		closeUnread(w, r)
		s.tooMany(w, refusedDailyBytes, wait)
		return
	}
	stored := false
	defer func() {
		if !stored {
			s.dayBytes.give(ip, charged)
		}
	}()
	if charged > 0 && !s.admit(w, r, charged) {
		return
	}
	blob, release, ok := s.upload(w, r, ip)
	if !ok {
		return
	}
	defer release()
	if growth := max(0, int64(len(blob))-meta.Size); growth < charged {
		s.dayBytes.give(ip, charged-growth)
		charged = growth
	}
	sh, ok, err := s.store.Update(id, presented, blob, now, named, expiry(now, ttl), s.idle())
	if err != nil {
		s.internal(w, "update", err)
		return
	}
	if !ok {
		s.notFound(w, r)
		return
	}
	stored = true
	s.stats.updated.Add(1)
	s.shareHeaders(w.Header(), etag(blob), sh.UpdatedHour, sh.Indefinite, sh.ExpiresAt, sh.LastViewedDay)
	w.WriteHeader(http.StatusOK)
}

// delete: DELETE /api/s/{id} removes a share for the holder of its manage token.
func (s *Server) delete(w http.ResponseWriter, r *http.Request, id string) {
	if !wire.ValidID(id) {
		s.notFound(w, r)
		return
	}
	now := s.clock.Now().Unix()
	presented, _, ok := s.owner(w, r, id, now)
	if !ok {
		return
	}
	gone, err := s.store.Delete(id, presented, now, s.idle())
	if err != nil {
		closeUnread(w, r)
		s.internal(w, "delete", err)
		return
	}
	if !gone {
		s.notFound(w, r)
		return
	}
	s.stats.deleted.Add(1)
	closeUnread(w, r)
	w.WriteHeader(http.StatusNoContent)
}

// admit reports whether n more bytes may be stored, or answers 503: never past StoreBudget, nor
// below MinFreeBytes of free disk. A check that cannot be made refuses.
func (s *Server) admit(w http.ResponseWriter, r *http.Request, n int64) bool {
	reason := refusedNone
	used, err := s.store.Used()
	switch {
	case err != nil:
		reason = refusedStoreBudget
	case used+n > s.lim.StoreBudget:
		reason = refusedStoreBudget
	case s.free != nil:
		var free int64
		if free, err = s.free(); err != nil || free-n < s.lim.MinFreeBytes {
			reason = refusedDiskFloor
		}
	}
	if reason == refusedNone {
		return true
	}
	if err != nil {
		s.stats.errors.Add(1)
		s.log.Error("storage check failed", "err", err)
	}
	s.refused[reason].Add(1)
	closeUnread(w, r)
	w.Header().Set("Retry-After", "300")
	writeError(w, http.StatusServiceUnavailable, "storage is full")
	return false
}

// upload reads a PUT's body and checks that it is a wire blob, or answers the refusal. The
// body's bytes are reserved in the upload pool from before the first is read until the caller
// releases them (503 when the pool has no room within HeavyWait), and the body must arrive
// within UploadGrace plus its length at UploadMinRate.
func (s *Server) upload(w http.ResponseWriter, r *http.Request, ip ipKeys) ([]byte, func(), bool) {
	size := r.ContentLength
	if size < 0 {
		size = wire.MaxWire
	}
	release, ok := s.uploads.acquire(r.Context(), s.lim.HeavyWait, size, ipCaps(ip, s.lim.UploadsPerIP)...)
	if !ok {
		closeUnread(w, r)
		s.busy(w, refusedUploads)
		return nil, nil, false
	}
	allowed := s.lim.UploadGrace
	if s.lim.UploadMinRate > 0 {
		allowed += time.Duration(size) * time.Second / time.Duration(s.lim.UploadMinRate)
	}
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(allowed))
	blob, err := readBody(w, r, size)
	if err == nil {
		err = wire.CheckWire(blob)
	}
	var tooBig *http.MaxBytesError
	switch {
	case err == nil:
		return blob, release, true
	case errors.As(err, &tooBig):
		w.Header().Set("Connection", "close")
		writeError(w, http.StatusRequestEntityTooLarge, "body too large")
	case errors.Is(err, wire.ErrLength):
		writeError(w, http.StatusBadRequest, "a blob is 4125, 16413 or 65565 bytes")
	case errors.Is(err, wire.ErrVersion):
		writeError(w, http.StatusBadRequest, "a blob starts with the version byte 0x01")
	default:
		w.Header().Set("Connection", "close")
		writeError(w, http.StatusBadRequest, "unreadable body")
	}
	release()
	return nil, nil, false
}
