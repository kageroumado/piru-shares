package wire

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// vectorFile is docs/protocol/vectors/public-share-vectors.json, which the app's tests
// (PiruTests/Fixtures in the Piru repo) and the viewer's tests read too, so the three open the
// same bytes.
type vectorFile struct {
	AADPrefix   string `json:"aadPrefix"`
	Buckets     []int  `json:"buckets"`
	WireLengths []int  `json:"wireLengths"`
	Seal        []struct {
		Name       string `json:"name"`
		Token      string `json:"manageTokenBase64URL"`
		ID         string `json:"id"`
		Key        string `json:"key"`
		NonceHex   string `json:"nonceHex"`
		Link       string `json:"link"`
		JSON       string `json:"json"`
		Deflated   string `json:"deflatedBase64"`
		Bucket     int    `json:"bucket"`
		WireLength int    `json:"wireLength"`
		WireSHA256 string `json:"wireSHA256"`
		Wire       string `json:"wireBase64"`
	} `json:"seal"`
	Manage struct {
		Token   string `json:"tokenBase64URL"`
		ID      string `json:"id"`
		HashHex string `json:"hashHex"`
	} `json:"manage"`
	PoW struct {
		Challenge string `json:"challenge"`
		ID        string `json:"id"`
		Bits      int    `json:"bits"`
		Solution  string `json:"solution"`
		DigestHex string `json:"digestHex"`
	} `json:"pow"`
	Offline struct {
		JSON string `json:"json"`
		Link string `json:"link"`
	} `json:"offline"`
}

const (
	vectorCopy   = "testdata/public-share-vectors.json"
	vectorSource = "../docs/protocol/vectors/public-share-vectors.json"
)

func loadVectors(t *testing.T) vectorFile {
	t.Helper()
	raw, err := os.ReadFile(vectorCopy)
	if err != nil {
		t.Fatal(err)
	}
	var f vectorFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Seal) == 0 {
		t.Fatal("the vector file has no seal vectors")
	}
	return f
}

// The copy this package's tests read is the published file.
func TestVectorCopyIsThePublishedFile(t *testing.T) {
	copied, err := os.ReadFile(vectorCopy)
	if err != nil {
		t.Fatal(err)
	}
	published, err := os.ReadFile(vectorSource)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(copied, published) {
		t.Fatalf("%s differs from %s: copy the published file over it", vectorCopy, vectorSource)
	}
}

func TestVectorConstants(t *testing.T) {
	f := loadVectors(t)
	if f.AADPrefix != AADPrefix {
		t.Errorf("AAD prefix %q, the vectors say %q", AADPrefix, f.AADPrefix)
	}
	if len(f.Buckets) != len(Buckets) || len(f.WireLengths) != len(Buckets) {
		t.Fatalf("buckets %v and wire lengths %v, this package has %v", f.Buckets, f.WireLengths, Buckets)
	}
	for i, b := range Buckets {
		if f.Buckets[i] != b || f.WireLengths[i] != b+Overhead || !IsWireLength(f.WireLengths[i]) {
			t.Errorf("bucket %d: %d sealed to %d, the vectors say %d sealed to %d", i, b, b+Overhead, f.Buckets[i], f.WireLengths[i])
		}
	}
	if MaxWire != f.WireLengths[len(f.WireLengths)-1] {
		t.Errorf("MaxWire %d, the vectors' largest is %d", MaxWire, f.WireLengths[len(f.WireLengths)-1])
	}
}

// Each vector opens to its JSON, seals back to the same bytes, and stops opening after any one
// byte of the id, the nonce, the ciphertext, the tag or the version changes.
func TestSealVectors(t *testing.T) {
	f := loadVectors(t)
	seen := map[int]bool{}
	for _, v := range f.Seal {
		t.Run(v.Name, func(t *testing.T) {
			blob, err := base64.StdEncoding.DecodeString(v.Wire)
			if err != nil {
				t.Fatal(err)
			}
			key, err := DecodeLen(v.Key, KeyLen)
			if err != nil {
				t.Fatalf("key: %v", err)
			}
			if sum := sha256.Sum256(blob); hex.EncodeToString(sum[:]) != v.WireSHA256 || len(blob) != v.WireLength {
				t.Fatal("the wire blob is not the one its length and SHA-256 describe")
			}
			if err := CheckWire(blob); err != nil {
				t.Fatalf("CheckWire: %v", err)
			}
			if !ValidID(v.ID) {
				t.Fatalf("id %q is refused", v.ID)
			}
			base, _, ok := strings.Cut(v.Link, "/s/")
			if !ok || !strings.HasPrefix(base, "https://") {
				t.Fatalf("the link has another shape: %.40s", v.Link)
			}
			if got := Link(base, v.ID, key); got != v.Link {
				t.Errorf("link %q, the vector says %q", got, v.Link)
			}

			frame, err := Open(v.ID, key, blob)
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			if len(frame) != v.Bucket {
				t.Fatalf("frame of %d bytes, the vector says %d", len(frame), v.Bucket)
			}
			deflated, err := Unframe(frame)
			if err != nil {
				t.Fatalf("Unframe: %v", err)
			}
			wantDeflated, _ := base64.StdEncoding.DecodeString(v.Deflated)
			if !bytes.Equal(deflated, wantDeflated) {
				t.Fatal("the frame carries other deflated bytes than the vector's")
			}
			for _, pad := range frame[4+len(deflated):] {
				if pad != 0 {
					t.Fatal("the padding is not zeros")
				}
			}
			plain, err := Inflate(deflated)
			if err != nil || string(plain) != v.JSON {
				t.Fatalf("Inflate: %v; the JSON differs from the vector's", err)
			}
			if got, err := OpenSnapshot(v.ID, key, blob); err != nil || string(got) != v.JSON {
				t.Fatalf("OpenSnapshot: %v", err)
			}

			// Sealing the vector's deflated bytes under its nonce gives its wire blob exactly.
			nonce, _ := hex.DecodeString(v.NonceHex)
			again, err := Frame(wantDeflated)
			if err != nil {
				t.Fatal(err)
			}
			sealed, err := Seal(v.ID, key, nonce, again)
			if err != nil || !bytes.Equal(sealed, blob) {
				t.Fatalf("Seal: %v; the bytes differ from the vector's", err)
			}

			// This package's own deflate gives other bytes, which open to the same JSON.
			own, err := SealSnapshot(v.ID, key, []byte(v.JSON))
			if err != nil {
				t.Fatal(err)
			}
			if got, err := OpenSnapshot(v.ID, key, own); err != nil || string(got) != v.JSON {
				t.Fatalf("a snapshot sealed here does not open: %v", err)
			}
			if bytes.Equal(own[1:1+NonceLen], nonce) {
				t.Fatal("SealSnapshot reused the vector's nonce")
			}

			// One changed byte anywhere and the blob stays shut.
			for name, at := range map[string]int{
				"version": 0, "nonce first": 1, "nonce last": NonceLen,
				"ciphertext first": 1 + NonceLen, "ciphertext middle": len(blob) / 2,
				"ciphertext last": len(blob) - TagLen - 1, "tag first": len(blob) - TagLen, "tag last": len(blob) - 1,
			} {
				changed := bytes.Clone(blob)
				changed[at] ^= 0x01
				if _, err := Open(v.ID, key, changed); err == nil {
					t.Errorf("opened with a changed %s byte", name)
				}
			}
			for i := 0; i < IDLen; i++ {
				other := []byte(v.ID)
				if other[i] == 'A' {
					other[i] = 'B'
				} else {
					other[i] = 'A'
				}
				if _, err := Open(string(other), key, blob); err == nil {
					t.Errorf("opened under an id that differs at character %d", i)
				}
			}
			wrongKey := bytes.Clone(key)
			wrongKey[31] ^= 0x80
			if _, err := Open(v.ID, wrongKey, blob); err == nil {
				t.Error("opened with another key")
			}
			seen[v.Bucket] = true
		})
	}
	if !seen[4096] || !seen[16384] {
		t.Errorf("the vectors cover buckets %v, want at least 4096 and 16384", seen)
	}
}

func TestManageVector(t *testing.T) {
	f := loadVectors(t)
	token, err := DecodeLen(f.Manage.Token, ManageTokenLen)
	if err != nil {
		t.Fatal(err)
	}
	if sum := ManageHash(token); hex.EncodeToString(sum[:]) != f.Manage.HashHex {
		t.Errorf("manage hash %x, the vector says %s", sum, f.Manage.HashHex)
	}
	if got := IDFor(token); got != f.Manage.ID {
		t.Errorf("the token's id is %s, the vector says %s", got, f.Manage.ID)
	}
	// Every id in the file is the one its token creates.
	for _, v := range f.Seal {
		token, err := DecodeLen(v.Token, ManageTokenLen)
		if err != nil {
			t.Fatalf("%s: %v", v.Name, err)
		}
		if got := IDFor(token); got != v.ID {
			t.Errorf("%s: the token's id is %s, the vector says %s", v.Name, got, v.ID)
		}
	}
	if f.PoW.ID != f.Manage.ID {
		t.Errorf("the proof-of-work vector's id %s is not the manage vector's %s", f.PoW.ID, f.Manage.ID)
	}
}

func TestPoWVector(t *testing.T) {
	f := loadVectors(t)
	p := f.PoW
	sum := PoWDigest(p.Challenge, p.ID, p.Solution)
	if hex.EncodeToString(sum[:]) != p.DigestHex {
		t.Fatalf("digest %x, the vector says %s", sum, p.DigestHex)
	}
	if !CheckPoW(p.Challenge, p.ID, p.Solution, p.Bits) {
		t.Error("the vector's solution is refused")
	}
	if got := SolvePoW(p.Challenge, p.ID, p.Bits); got != p.Solution {
		t.Errorf("SolvePoW found %s, the vector's smallest counter is %s", got, p.Solution)
	}
	// The solution is bound to its id and its challenge.
	other := "A" + p.ID[1:]
	if other == p.ID {
		other = "B" + p.ID[1:]
	}
	if CheckPoW(p.Challenge, other, p.Solution, p.Bits) {
		t.Error("the solution was accepted for another id")
	}
	if CheckPoW(p.Challenge+"A", p.ID, p.Solution, p.Bits) {
		t.Error("the solution was accepted for another challenge")
	}
	if CheckPoW(p.Challenge, p.ID, p.Solution, LeadingZeroBits(sum[:])+1) {
		t.Error("the solution was accepted for more bits than its digest has")
	}
}

func TestOfflineVector(t *testing.T) {
	f := loadVectors(t)
	address, fragment, ok := strings.Cut(f.Offline.Link, "#")
	if !ok || !strings.HasPrefix(address, "https://") || !strings.HasSuffix(address, "/s/") || !strings.HasPrefix(fragment, OfflinePrefix) {
		t.Fatalf("the offline link has another shape: %.60s", f.Offline.Link)
	}
	plain, err := OpenOfflineFragment(fragment)
	if err != nil || string(plain) != f.Offline.JSON {
		t.Fatalf("OpenOfflineFragment: %v; the JSON differs from the vector's", err)
	}
	link := OfflineLink("https://shares.example.org", []byte(f.Offline.JSON))
	_, own, _ := strings.Cut(link, "#")
	if got, err := OpenOfflineFragment(own); err != nil || string(got) != f.Offline.JSON {
		t.Fatalf("a link made here does not open: %v", err)
	}
	if len(f.Offline.Link) > OfflineLinkMaxLen {
		t.Errorf("the vector's offline link is %d characters, past the %d the app offers", len(f.Offline.Link), OfflineLinkMaxLen)
	}
}
