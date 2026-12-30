// Package wire holds the parts of the Piru public share protocol v1 that the server, the app and
// the viewer must compute byte for byte: ids and keys, the frame and its padding, the seal, the
// manage-token hash, the proof of work and the offline link.
//
// It is the reference for the Swift, Kotlin and JavaScript implementations. The contract it
// implements is docs/protocol/README.md, and docs/protocol/vectors holds values every
// implementation is tested against.
//
// The server uses only the checks (ValidID, CheckWire, IDFor, CheckPoW): it never
// holds a key, so it never calls Seal or Open.
package wire

import (
	"bytes"
	"compress/flate"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"math/bits"
	"strconv"
	"strings"
)

// Lengths fixed by the contract, in bytes unless a name says otherwise.
const (
	IDLen          = 16 // characters: base64url of 12 random bytes
	KeyLen         = 32 // the AES-256-GCM key, 43 characters in a link
	NonceLen       = 12
	TagLen         = 16
	ManageTokenLen = 32
	// Overhead is what sealing adds to a frame: the version byte, the nonce and the tag.
	Overhead = 1 + NonceLen + TagLen
)

// idBytes is the length of the random bytes an id encodes.
const idBytes = 12

// Version is the first byte of every wire blob of this protocol.
const Version byte = 0x01

// AADPrefix precedes the id in the associated data of a seal, so a blob opens only under the id
// it was sealed for.
const AADPrefix = "piru-public-share/1|"

// Buckets are the only frame lengths. A frame is the deflated snapshot behind its four-byte
// length, padded with zeros to the smallest bucket it fits.
var Buckets = [...]int{4096, 16384, 65536}

// MaxWire is the largest wire blob: the largest bucket, sealed.
const MaxWire = 65536 + Overhead

// MaxDeflated is the most deflated bytes a frame can carry.
const MaxDeflated = 65536 - frameHeader

// MaxInflated bounds what a snapshot may inflate to. A reader stops at this many bytes and
// refuses the share.
const MaxInflated = 2 << 20

// frameHeader is the big-endian uint32 length that starts a frame.
const frameHeader = 4

// Errors a caller may tell apart.
var (
	// ErrEncoding reports a field that is not canonical base64url without padding.
	ErrEncoding = errors.New("wire: not canonical base64url")
	// ErrID reports an id that is not 16 base64url characters.
	ErrID = errors.New("wire: an id is 16 base64url characters")
	// ErrKey reports a key that is not 32 bytes.
	ErrKey = errors.New("wire: a key is 32 bytes")
	// ErrNonce reports a nonce that is not 12 bytes.
	ErrNonce = errors.New("wire: a nonce is 12 bytes")
	// ErrLength reports a blob or frame whose length is none of the three allowed.
	ErrLength = errors.New("wire: length is not one of the three sizes")
	// ErrVersion reports a blob whose first byte is not Version.
	ErrVersion = errors.New("wire: unknown version byte")
	// ErrTooLarge reports a snapshot that does not fit the largest bucket once deflated.
	ErrTooLarge = errors.New("wire: deflated snapshot is larger than 65532 bytes")
	// ErrFrame reports a frame whose length prefix points past its end.
	ErrFrame = errors.New("wire: frame length prefix is out of range")
	// ErrOpen reports a blob that does not open: a wrong key or id, or changed bytes.
	ErrOpen = errors.New("wire: the blob does not open with this key and id")
	// ErrInflate reports deflated data that is malformed, is followed by other bytes, or
	// inflates past MaxInflated.
	ErrInflate = errors.New("wire: malformed deflate data, or more than 2 MiB inflated")
)

// Encode is base64url without padding, the encoding of ids, keys and tokens.
func Encode(b []byte) string {
	return base64.RawURLEncoding.EncodeToString(b)
}

// Decode decodes canonical base64url without padding. It refuses padding, whitespace and line
// breaks (which Go's decoder would otherwise skip), the standard alphabet's '+' and '/', and
// non-zero trailing bits, so every value has exactly one accepted spelling.
func Decode(s string) ([]byte, error) {
	for i := 0; i < len(s); i++ {
		if !isBase64URL(s[i]) {
			return nil, ErrEncoding
		}
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(s)
	if err != nil {
		return nil, ErrEncoding
	}
	return b, nil
}

// DecodeLen decodes canonical base64url and requires exactly n bytes.
func DecodeLen(s string, n int) ([]byte, error) {
	if len(s) != base64.RawURLEncoding.EncodedLen(n) {
		return nil, ErrEncoding
	}
	b, err := Decode(s)
	if err != nil || len(b) != n {
		return nil, ErrEncoding
	}
	return b, nil
}

func isBase64URL(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_'
}

// ValidID reports whether s is a share id: exactly 16 characters of the base64url alphabet
// (^[A-Za-z0-9_-]{16}$). Twelve bytes fill sixteen characters with no bits left over, so every
// such string is the one spelling of its bytes.
func ValidID(s string) bool {
	if len(s) != IDLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isBase64URL(s[i]) {
			return false
		}
	}
	return true
}

// NewToken returns a fresh manage token and the id it creates.
func NewToken() (token []byte, id string) {
	token = make([]byte, ManageTokenLen)
	_, _ = rand.Read(token)
	return token, IDFor(token)
}

// Link is the address that opens a share: base + "/s/" + id + "#" + base64url(key). base is the
// share host's origin without a trailing slash, such as https://shares.example.org. The key sits
// in the fragment, which a browser never sends.
func Link(base, id string, key []byte) string {
	return base + "/s/" + id + "#" + Encode(key)
}

// IsWireLength reports whether n is the length of a sealed bucket: 4125, 16413 or 65565.
func IsWireLength(n int) bool {
	for _, b := range Buckets {
		if n == b+Overhead {
			return true
		}
	}
	return false
}

// CheckWire is what a server can tell about a blob without its key: its length is one of the
// three and its first byte is Version.
func CheckWire(blob []byte) error {
	if !IsWireLength(len(blob)) {
		return ErrLength
	}
	if blob[0] != Version {
		return ErrVersion
	}
	return nil
}

// Frame returns uint32_be(len(deflated)) ‖ deflated ‖ zeros, as long as the smallest bucket that
// holds it.
func Frame(deflated []byte) ([]byte, error) {
	for _, bucket := range Buckets {
		if frameHeader+len(deflated) <= bucket {
			frame := make([]byte, bucket)
			binary.BigEndian.PutUint32(frame, uint32(len(deflated)))
			copy(frame[frameHeader:], deflated)
			return frame, nil
		}
	}
	return nil, ErrTooLarge
}

// Unframe returns the deflated bytes a frame carries. The padding behind them is ignored.
func Unframe(frame []byte) ([]byte, error) {
	if !isBucket(len(frame)) {
		return nil, ErrLength
	}
	n := binary.BigEndian.Uint32(frame)
	if uint64(n) > uint64(len(frame)-frameHeader) {
		return nil, ErrFrame
	}
	return frame[frameHeader : frameHeader+int(n)], nil
}

func isBucket(n int) bool {
	for _, b := range Buckets {
		if n == b {
			return true
		}
	}
	return false
}

// AAD is the associated data of a seal for id.
func AAD(id string) []byte {
	return []byte(AADPrefix + id)
}

// Seal returns Version ‖ nonce ‖ AES-256-GCM(frame) ‖ tag for a frame of a bucket's length. The
// nonce must be 12 fresh random bytes for every seal, an update of the same share included: a
// nonce used twice under one key gives up both plaintexts.
func Seal(id string, key, nonce, frame []byte) ([]byte, error) {
	if !ValidID(id) {
		return nil, ErrID
	}
	if len(nonce) != NonceLen {
		return nil, ErrNonce
	}
	if !isBucket(len(frame)) {
		return nil, ErrLength
	}
	aead, err := newAEAD(key)
	if err != nil {
		return nil, err
	}
	blob := make([]byte, 1+NonceLen, len(frame)+Overhead)
	blob[0] = Version
	copy(blob[1:], nonce)
	return aead.Seal(blob, nonce, frame, AAD(id)), nil
}

// Open returns the frame inside a wire blob sealed for id under key.
func Open(id string, key, blob []byte) ([]byte, error) {
	if !ValidID(id) {
		return nil, ErrID
	}
	if err := CheckWire(blob); err != nil {
		return nil, err
	}
	aead, err := newAEAD(key)
	if err != nil {
		return nil, err
	}
	frame, err := aead.Open(nil, blob[1:1+NonceLen], blob[1+NonceLen:], AAD(id))
	if err != nil {
		return nil, ErrOpen
	}
	return frame, nil
}

func newAEAD(key []byte) (cipher.AEAD, error) {
	if len(key) != KeyLen {
		return nil, ErrKey
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, ErrKey
	}
	return cipher.NewGCM(block)
}

// Deflate compresses plain as raw DEFLATE (RFC 1951, no zlib or gzip wrapper). Two
// implementations give different bytes for the same input, so a test compares what a blob opens
// to and never the deflated bytes.
func Deflate(plain []byte) []byte {
	var out bytes.Buffer
	w, _ := flate.NewWriter(&out, flate.BestCompression)
	_, _ = w.Write(plain)
	_ = w.Close()
	return out.Bytes()
}

// Inflate decompresses raw DEFLATE. It refuses data that inflates past MaxInflated, a stream
// that ends early, and bytes after the stream's end.
func Inflate(deflated []byte) ([]byte, error) {
	// A bytes.Reader is read a byte at a time, so what is left of it afterwards is exactly what
	// follows the stream.
	src := bytes.NewReader(deflated)
	r := flate.NewReader(src)
	defer r.Close()
	plain, err := io.ReadAll(io.LimitReader(r, MaxInflated+1))
	if err != nil || len(plain) > MaxInflated || src.Len() != 0 {
		return nil, ErrInflate
	}
	return plain, nil
}

// SealSnapshot deflates, frames and seals a snapshot's JSON under a fresh random nonce.
func SealSnapshot(id string, key, json []byte) ([]byte, error) {
	frame, err := Frame(Deflate(json))
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, NonceLen)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return Seal(id, key, nonce, frame)
}

// OpenSnapshot opens a wire blob and returns the snapshot's JSON.
func OpenSnapshot(id string, key, blob []byte) ([]byte, error) {
	frame, err := Open(id, key, blob)
	if err != nil {
		return nil, err
	}
	deflated, err := Unframe(frame)
	if err != nil {
		return nil, err
	}
	return Inflate(deflated)
}

// ManageHash is what a server stores for a manage token: its SHA-256.
func ManageHash(token []byte) [sha256.Size]byte {
	return sha256.Sum256(token)
}

// IDContext precedes the manage token in the hash a share's id is derived from.
const IDContext = "piru-public-share/1|id|"

// IDFor is the share id a manage token creates: the first 12 bytes of
// SHA-256(IDContext ‖ token), as base64url. Whoever reads a share holds its key, so an id the
// creator could choose freely could be created again by a reader once the share ends, behind the
// same link, with a session the reader wrote. Deriving it from the token leaves the id to the
// token's holder alone.
func IDFor(token []byte) string {
	h := sha256.New()
	h.Write([]byte(IDContext))
	h.Write(token)
	return Encode(h.Sum(nil)[:idBytes])
}

// SolutionMaxLen is the most characters a proof-of-work solution may have.
const SolutionMaxLen = 20

// PoWMaxBits is the most leading zero bits a server may ask for.
const PoWMaxBits = 32

// ValidSolution reports whether s is 1 to 20 ASCII digits.
func ValidSolution(s string) bool {
	if len(s) < 1 || len(s) > SolutionMaxLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// PoWDigest is SHA-256(challenge ":" id ":" solution), each part as its UTF-8 text.
func PoWDigest(challenge, id, solution string) [sha256.Size]byte {
	h := sha256.New()
	h.Write([]byte(challenge))
	h.Write([]byte{':'})
	h.Write([]byte(id))
	h.Write([]byte{':'})
	h.Write([]byte(solution))
	var sum [sha256.Size]byte
	h.Sum(sum[:0])
	return sum
}

// LeadingZeroBits counts the zero bits before the first one bit of b.
func LeadingZeroBits(b []byte) int {
	n := 0
	for _, c := range b {
		if c != 0 {
			return n + bits.LeadingZeros8(c)
		}
		n += 8
	}
	return n
}

// CheckPoW reports whether solution is well formed and PoWDigest starts with at least n zero
// bits. The id is part of the digest, so a solution is worth nothing for another id.
func CheckPoW(challenge, id, solution string, n int) bool {
	if !ValidSolution(solution) {
		return false
	}
	sum := PoWDigest(challenge, id, solution)
	return LeadingZeroBits(sum[:]) >= n
}

// SolvePoW returns the smallest counter, in decimal, that CheckPoW accepts for n bits. It takes
// about 2^n hashes.
func SolvePoW(challenge, id string, n int) string {
	prefix := challenge + ":" + id + ":"
	buf := make([]byte, 0, len(prefix)+SolutionMaxLen)
	for counter := uint64(0); ; counter++ {
		buf = strconv.AppendUint(append(buf[:0], prefix...), counter, 10)
		if sum := sha256.Sum256(buf); LeadingZeroBits(sum[:]) >= n {
			return strconv.FormatUint(counter, 10)
		}
	}
}

// OfflinePrefix starts the fragment of an offline link, which carries the snapshot itself and
// needs no server: base + "/s/#v1:" + base64url(raw-DEFLATE(json)).
const OfflinePrefix = "v1:"

// OfflineLinkMaxLen is the longest offline link the app offers, in characters.
const OfflineLinkMaxLen = 6000

// OfflineLink is the link that carries json in its fragment. Whoever has the link has the
// snapshot: nothing in it is encrypted.
func OfflineLink(base string, json []byte) string {
	return base + "/s/#" + OfflinePrefix + Encode(Deflate(json))
}

// OpenOfflineFragment returns the snapshot's JSON from an offline link's fragment, without its
// leading '#'.
func OpenOfflineFragment(fragment string) ([]byte, error) {
	text, ok := strings.CutPrefix(fragment, OfflinePrefix)
	if !ok {
		return nil, ErrEncoding
	}
	deflated, err := Decode(text)
	if err != nil {
		return nil, err
	}
	return Inflate(deflated)
}
