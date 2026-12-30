package shares

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"

	"github.com/kageroumado/piru-shares/wire"
)

// challenger mints and checks proof-of-work challenges without remembering any: a challenge is
// its own expiry and a MAC over it, so the server keeps no table a caller could fill.
//
//	challenge = base64url(expires as uint64, big-endian ‖ HMAC-SHA256(key, context ‖ expires)[:16])
//
// The key is drawn when the process starts and lives in memory, so a restart ends every
// challenge handed out before it. Everyone who asks within one second gets the same challenge;
// what a create must find is a solution for its own id, which no other create can use.
type challenger struct {
	key [32]byte
}

// challengeContext separates this MAC from any other use of the key.
const challengeContext = "piru-shares/challenge/1|"

const (
	challengeMACLen = 16
	challengeLen    = 8 + challengeMACLen
)

func newChallenger() *challenger {
	c := &challenger{}
	_, _ = rand.Read(c.key[:])
	return c
}

func (c *challenger) mac(expires []byte) []byte {
	m := hmac.New(sha256.New, c.key[:])
	m.Write([]byte(challengeContext))
	m.Write(expires)
	return m.Sum(nil)[:challengeMACLen]
}

// mint returns the challenge that expires at second expires.
func (c *challenger) mint(expires int64) string {
	raw := make([]byte, 8, challengeLen)
	binary.BigEndian.PutUint64(raw, uint64(expires))
	return wire.Encode(append(raw, c.mac(raw)...))
}

// challengeState is what check finds.
type challengeState int

const (
	challengeValid   challengeState = iota
	challengeUnknown                // not one this process minted
	challengeExpired
)

// check reports whether challenge is one this process minted and second now is before its
// expiry.
func (c *challenger) check(challenge string, now int64) challengeState {
	raw, err := wire.DecodeLen(challenge, challengeLen)
	if err != nil || !hmac.Equal(raw[8:], c.mac(raw[:8])) {
		return challengeUnknown
	}
	if int64(binary.BigEndian.Uint64(raw)) <= now {
		return challengeExpired
	}
	return challengeValid
}
