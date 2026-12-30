package wire

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
	"errors"
	"testing"
)

func TestIDs(t *testing.T) {
	for _, good := range []string{"AAECAwQFBgcICQoL", "_-8AESIzRFVmd4iZ", "----------------", "zzzzzzzzzzzzzzzz"} {
		if !ValidID(good) {
			t.Errorf("refused %q", good)
		}
		if b, err := DecodeLen(good, 12); err != nil || Encode(b) != good {
			t.Errorf("%q is not the one spelling of its bytes", good)
		}
	}
	for _, bad := range []string{
		"", "AAECAwQFBgcICQo", "AAECAwQFBgcICQoLA", "AAECAwQFBgcICQo=", "AAECAwQFBgcICQo+", "AAECAwQFBgcICQo/",
		"AAECAwQF BgcICQo", "AAECAwQFBgcICQo\n", "AAECAwQFBgcIC.oL", "ААECAwQFBgcICQ", "%41AECAwQFBgcICQ", "../../../../../x",
	} {
		if ValidID(bad) {
			t.Errorf("accepted %q", bad)
		}
	}
	seen := map[string]bool{}
	for i := 0; i < 64; i++ {
		token, id := NewToken()
		if !ValidID(id) || seen[id] || len(token) != ManageTokenLen || IDFor(token) != id {
			t.Fatalf("NewToken gave %x and %q", token, id)
		}
		seen[id] = true
	}
}

func TestDecodeIsStrict(t *testing.T) {
	good := Encode(bytes.Repeat([]byte{0xa5}, KeyLen))
	if _, err := DecodeLen(good, KeyLen); err != nil {
		t.Fatalf("canonical value refused: %v", err)
	}
	for _, bad := range []string{
		good + "=",                   // padding
		good[:10] + "\n" + good[10:], // a line break Go's decoder would skip
		good[:42] + "B",              // non-zero trailing bits
		"+" + good[1:],               // standard alphabet
		good[:42],                    // wrong length
	} {
		if _, err := DecodeLen(bad, KeyLen); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestWireLengths(t *testing.T) {
	for _, n := range []int{4125, 16413, 65565} {
		if !IsWireLength(n) {
			t.Errorf("refused %d", n)
		}
		blob := make([]byte, n)
		if err := CheckWire(blob); !errors.Is(err, ErrVersion) {
			t.Errorf("a blob of %d bytes starting 0x00: %v, want ErrVersion", n, err)
		}
		blob[0] = Version
		if err := CheckWire(blob); err != nil {
			t.Errorf("a blob of %d bytes: %v", n, err)
		}
		blob[0] = 0x02
		if err := CheckWire(blob); !errors.Is(err, ErrVersion) {
			t.Errorf("a blob starting 0x02: %v, want ErrVersion", err)
		}
	}
	for _, n := range []int{0, 1, 29, 4096, 4124, 4126, 16384, 16412, 16414, 65536, 65564, 65566, 1 << 20} {
		if IsWireLength(n) {
			t.Errorf("accepted %d", n)
		}
		blob := make([]byte, n)
		if n > 0 {
			blob[0] = Version
		}
		if err := CheckWire(blob); !errors.Is(err, ErrLength) {
			t.Errorf("a blob of %d bytes: %v, want ErrLength", n, err)
		}
	}
}

func TestFrameBuckets(t *testing.T) {
	for _, c := range []struct{ deflated, bucket int }{
		{0, 4096}, {1, 4096}, {4092, 4096}, {4093, 16384}, {16380, 16384}, {16381, 65536}, {MaxDeflated, 65536},
	} {
		data := bytes.Repeat([]byte{0x5a}, c.deflated)
		frame, err := Frame(data)
		if err != nil || len(frame) != c.bucket {
			t.Fatalf("Frame(%d bytes) = %d bytes, %v; want %d", c.deflated, len(frame), err, c.bucket)
		}
		if binary.BigEndian.Uint32(frame) != uint32(c.deflated) {
			t.Errorf("Frame(%d bytes): length prefix %d", c.deflated, binary.BigEndian.Uint32(frame))
		}
		if !bytes.Equal(frame[4+c.deflated:], make([]byte, c.bucket-4-c.deflated)) {
			t.Errorf("Frame(%d bytes): the padding is not zeros", c.deflated)
		}
		back, err := Unframe(frame)
		if err != nil || !bytes.Equal(back, data) {
			t.Errorf("Unframe after Frame(%d bytes): %v", c.deflated, err)
		}
	}
	if _, err := Frame(make([]byte, MaxDeflated+1)); !errors.Is(err, ErrTooLarge) {
		t.Errorf("Frame past the largest bucket: %v, want ErrTooLarge", err)
	}
}

func TestUnframeRefuses(t *testing.T) {
	if _, err := Unframe(make([]byte, 4095)); !errors.Is(err, ErrLength) {
		t.Errorf("a frame of 4095 bytes: %v, want ErrLength", err)
	}
	frame := make([]byte, 4096)
	binary.BigEndian.PutUint32(frame, 4093)
	if _, err := Unframe(frame); !errors.Is(err, ErrFrame) {
		t.Errorf("a length prefix one past the frame: %v, want ErrFrame", err)
	}
	binary.BigEndian.PutUint32(frame, 0xffffffff)
	if _, err := Unframe(frame); !errors.Is(err, ErrFrame) {
		t.Errorf("a length prefix of 2^32-1: %v, want ErrFrame", err)
	}
	binary.BigEndian.PutUint32(frame, 4092)
	if got, err := Unframe(frame); err != nil || len(got) != 4092 {
		t.Errorf("a full frame: %d bytes, %v", len(got), err)
	}
}

func TestSealRefusesBadInputs(t *testing.T) {
	id, key, nonce, frame := "AAECAwQFBgcICQoL", make([]byte, KeyLen), make([]byte, NonceLen), make([]byte, 4096)
	if _, err := Seal(id, key, nonce, frame); err != nil {
		t.Fatalf("a good seal: %v", err)
	}
	for name, try := range map[string]func() error{
		"id":    func() error { _, err := Seal("short", key, nonce, frame); return err },
		"key":   func() error { _, err := Seal(id, key[:16], nonce, frame); return err },
		"nonce": func() error { _, err := Seal(id, key, nonce[:8], frame); return err },
		"frame": func() error { _, err := Seal(id, key, nonce, frame[:100]); return err },
	} {
		if try() == nil {
			t.Errorf("Seal accepted a bad %s", name)
		}
	}
	blob, _ := Seal(id, key, nonce, frame)
	if _, err := Open(id, key[:16], blob); !errors.Is(err, ErrKey) {
		t.Errorf("Open with a 16-byte key: %v, want ErrKey", err)
	}
	if _, err := Open(id, key, blob[:len(blob)-1]); !errors.Is(err, ErrLength) {
		t.Errorf("Open of a short blob: %v, want ErrLength", err)
	}
	if _, err := Open("short", key, blob); !errors.Is(err, ErrID) {
		t.Errorf("Open with a bad id: %v, want ErrID", err)
	}
}

// Every seal of the same snapshot draws its own nonce.
func TestSealSnapshotNonces(t *testing.T) {
	_, id := NewToken()
	key := make([]byte, KeyLen)
	seen := map[string]bool{}
	for i := 0; i < 32; i++ {
		blob, err := SealSnapshot(id, key, []byte(`{"v":1}`))
		if err != nil {
			t.Fatal(err)
		}
		nonce := string(blob[1 : 1+NonceLen])
		if seen[nonce] {
			t.Fatal("a nonce was used twice")
		}
		seen[nonce] = true
	}
	if _, err := SealSnapshot(id, key, incompressible(MaxDeflated+64)); !errors.Is(err, ErrTooLarge) {
		t.Errorf("a snapshot past the largest bucket: %v, want ErrTooLarge", err)
	}
}

// incompressible returns n bytes that deflate to about n.
func incompressible(n int) []byte {
	out := make([]byte, n)
	state := uint32(0x9e3779b9)
	for i := range out {
		state ^= state << 13
		state ^= state >> 17
		state ^= state << 5
		out[i] = byte(state)
	}
	return out
}

func TestInflateIsBounded(t *testing.T) {
	// 2 MiB of zeros inflates; one byte more is refused. The deflated form is about 2 KB.
	atLimit := Deflate(make([]byte, MaxInflated))
	if got, err := Inflate(atLimit); err != nil || len(got) != MaxInflated {
		t.Fatalf("Inflate of exactly 2 MiB: %d bytes, %v", len(got), err)
	}
	bomb := Deflate(make([]byte, MaxInflated+1))
	if len(bomb) > 10<<10 {
		t.Fatalf("the bomb is %d bytes deflated, expected a few KB", len(bomb))
	}
	if _, err := Inflate(bomb); !errors.Is(err, ErrInflate) {
		t.Fatalf("Inflate past 2 MiB: %v, want ErrInflate", err)
	}
	// 64 MiB from under 64 KiB: the reader stops at the bound and never holds the whole.
	var big bytes.Buffer
	w, _ := flate.NewWriter(&big, flate.BestCompression)
	chunk := make([]byte, 1<<20)
	for i := 0; i < 64; i++ {
		_, _ = w.Write(chunk)
	}
	_ = w.Close()
	if big.Len() > MaxDeflated {
		t.Fatalf("the large bomb is %d bytes deflated", big.Len())
	}
	if _, err := Inflate(big.Bytes()); !errors.Is(err, ErrInflate) {
		t.Fatalf("Inflate of 64 MiB: %v, want ErrInflate", err)
	}
}

func TestInflateRefusesMalformed(t *testing.T) {
	good := Deflate([]byte(`{"v":1,"kind":"piru-public-session"}`))
	if _, err := Inflate(good); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string][]byte{
		"empty":          nil,
		"truncated":      good[:len(good)-1],
		"trailing bytes": append(bytes.Clone(good), 0x00),
		"not deflate":    []byte{0xff, 0xff, 0xff, 0xff},
	} {
		if _, err := Inflate(bad); !errors.Is(err, ErrInflate) {
			t.Errorf("%s: %v, want ErrInflate", name, err)
		}
	}
}

// An id is a function of its token, and a token that differs in one bit gives another id.
func TestIDForToken(t *testing.T) {
	token := bytes.Repeat([]byte{0x5a}, ManageTokenLen)
	id := IDFor(token)
	if !ValidID(id) || IDFor(bytes.Clone(token)) != id {
		t.Fatalf("IDFor gave %q", id)
	}
	for i := range token {
		changed := bytes.Clone(token)
		changed[i] ^= 1
		if IDFor(changed) == id {
			t.Fatalf("byte %d changed and the id did not", i)
		}
	}
}

func TestPoW(t *testing.T) {
	for in, want := range map[string]int{
		"": 0, "\x80": 0, "\x40": 1, "\x01": 7, "\x00\x80": 8, "\x00\x00\x01": 23, "\x00\x00": 16,
	} {
		if got := LeadingZeroBits([]byte(in)); got != want {
			t.Errorf("LeadingZeroBits(%x) = %d, want %d", in, got, want)
		}
	}
	for _, good := range []string{"0", "7", "007", "18446744073709551615", "99999999999999999999"} {
		if !ValidSolution(good) {
			t.Errorf("refused solution %q", good)
		}
	}
	for _, bad := range []string{"", "-1", "+1", "1.0", " 1", "1 ", "0x10", "١", "123456789012345678901", "1e3"} {
		if ValidSolution(bad) {
			t.Errorf("accepted solution %q", bad)
		}
		if CheckPoW("c", "AAECAwQFBgcICQoL", bad, 0) {
			t.Errorf("CheckPoW accepted solution %q at zero bits", bad)
		}
	}
	_, id := NewToken()
	challenge := "challenge"
	solution := SolvePoW(challenge, id, 10)
	if !CheckPoW(challenge, id, solution, 10) {
		t.Fatalf("SolvePoW's answer %q is refused", solution)
	}
	if !CheckPoW(challenge, id, "0", 0) {
		t.Error("zero bits refuse a solution")
	}
}
