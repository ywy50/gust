package delta

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
)

func TestEncoderSiblingOutputs(t *testing.T) {
	rng := rand.New(rand.NewPCG(17, 9))
	var enc Encoder
	for _, size := range []int{32768, 32768, 131072} {
		base := make([]byte, size)
		for i := range base {
			base[i] = byte(rng.Uint32())
		}
		hash := fmt.Sprintf("%x", sha256.Sum256(base))
		for i := range 12 {
			// Shift a long run and change both ends to exercise scoring,
			// including backward overlap spanning the search limit.
			at := 1024 + rng.IntN(8192)
			target := append(bytes.Clone(base[:at]), base[at+1+i:]...)
			target[0]++
			target[len(target)-1]++
			prev := enc.index.head
			patch, err := enc.Encode(hash, base, target)
			if err != nil {
				t.Fatal(err)
			}
			if enc.hash != hash || len(enc.index.head) == 0 || (i != 0 && &prev[0] != &enc.index.head[0]) {
				t.Fatalf("unexpected index for base %s, sibling %d", hash, i)
			}
			fresh, err := Encode(base, target)
			if err != nil || !bytes.Equal(patch, fresh) {
				t.Fatalf("reused index changed patch for sibling %d: %v", i, err)
			}
			got, err := Decode(base, patch, int64(len(target)))
			if err != nil || !bytes.Equal(got, target) {
				t.Fatalf("sibling %d failed round trip: %v", i, err)
			}
			dst := bytes.Repeat([]byte{0xfe}, len(target)+1)
			reused, err := DecodeInto(dst, base, patch, int64(len(target)))
			if err != nil || !bytes.Equal(reused, target) || &reused[0] != &dst[0] || dst[len(target)] != 0xfe {
				t.Fatalf("sibling %d failed destination reuse: %v", i, err)
			}
		}
	}
}

func TestRoundTripCases(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	randBytes := func(n int) []byte {
		b := make([]byte, n)
		for i := range b {
			b[i] = byte(rng.Uint32())
		}
		return b
	}

	base100k := randBytes(100_000)
	// Edit in middle + insert + delete + shifted 32-bit offsets.
	edited := bytes.Clone(base100k)
	copy(edited[10_000:], []byte("inserted-data-block"))
	edited = append(edited[:50_000], append([]byte("EXTRA-BYTES-SHIFTING-TAIL"), edited[50_000:]...)...)
	for i := 60_000; i+4 <= 64_000; i += 4 {
		v := binary.LittleEndian.Uint32(edited[i:])
		binary.LittleEndian.PutUint32(edited[i:], v+25)
	}

	cases := []struct {
		name         string
		base, target []byte
	}{
		{"both-empty", nil, nil},
		{"empty-base", nil, []byte("hello world")},
		{"empty-target", []byte("hello world"), nil},
		{"tiny-identical", []byte("a"), []byte("a")},
		{"identical-100k", base100k, base100k},
		{"insert-at-block", base100k, append(append(bytes.Clone(base100k[:4096]), 1), base100k[4096:]...)},
		{"delete-at-block", base100k, append(bytes.Clone(base100k[:4096]), base100k[4160:]...)},
		{"append", base100k, append(bytes.Clone(base100k), 42)},
		{"all-zeros", make([]byte, 4096), make([]byte, 4096)},
		{"zeros-with-edit", make([]byte, 8192), append(make([]byte, 4096), append([]byte("diff"), make([]byte, 4092)...)...)},
		{"unrelated", randBytes(8192), randBytes(8192)},
		{"edited-and-shifted", base100k, edited},
		{"truncated", base100k, base100k[:12345]},
		{"prepended", base100k, append([]byte("HEADER-PREPEND-1234567890"), base100k...)},
		{"swapped-halves", base100k, append(bytes.Clone(base100k[50_000:]), base100k[:50_000]...)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p1, err := Encode(tc.base, tc.target)
			if err != nil {
				t.Fatalf("Encode: %v", err)
			}
			// Encoding must be bit-for-bit deterministic.
			p2, err := Encode(tc.base, tc.target)
			if err != nil || !bytes.Equal(p1, p2) {
				t.Fatalf("non-deterministic encode: %v", err)
			}
			got, err := Decode(tc.base, p1, int64(len(tc.target)))
			if err != nil {
				t.Fatalf("Decode: %v", err)
			}
			if !bytes.Equal(got, tc.target) {
				t.Fatalf("decoded output differs (got %d bytes, want %d)", len(got), len(tc.target))
			}
		})
	}
}

func TestHighCompressionRatioOnShiftedBinary(t *testing.T) {
	// Simulate a 2 MiB binary where a 32-byte insertion shifts 256 KiB of
	// 32-bit relative pointers by +32 bytes.
	rng := rand.New(rand.NewPCG(42, 99))
	base := make([]byte, 2<<20)
	for i := range base {
		base[i] = byte(rng.Uint32())
	}
	target := make([]byte, 0, len(base)+32)
	target = append(target, base[:1<<20]...)
	target = append(target, bytes.Repeat([]byte{0x90}, 32)...)
	target = append(target, base[1<<20:]...)
	// Shift 2000 4-byte relocations in the tail by +32.
	for i := 0; i < 2000; i++ {
		off := (1 << 20) + 1024 + i*64
		v := binary.LittleEndian.Uint32(target[off:])
		binary.LittleEndian.PutUint32(target[off:], v+32)
	}
	patch, err := Encode(base, target)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(base, patch, int64(len(target)))
	if err != nil || !bytes.Equal(got, target) {
		t.Fatalf("roundtrip failed: %v", err)
	}
	// Expect > 99% reduction vs raw 2 MiB target (< 20 KiB patch).
	if len(patch) > len(target)/100 {
		t.Fatalf("expected >99%% reduction, got patch=%d bytes for target=%d bytes", len(patch), len(target))
	}
}

func TestRejectCorruptPatches(t *testing.T) {
	base := bytes.Repeat([]byte("0123456789abcdef"), 256)
	target := bytes.Clone(base)
	target[1000] = 'X'
	valid, err := Encode(base, target)
	if err != nil {
		t.Fatal(err)
	}

	// Wrong wantSize must fail immediately.
	if _, err := Decode(base, valid, int64(len(target)+1)); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("accepted wrong wantSize: %v", err)
	}
	// Truncation at every prefix must fail.
	for i := range len(valid) {
		if _, err := Decode(base, valid[:i], int64(len(target))); err == nil {
			t.Fatalf("accepted patch truncated at %d/%d", i, len(valid))
		}
	}
	// Trailing garbage must fail.
	if _, err := Decode(base, append(bytes.Clone(valid), 0), int64(len(target))); err == nil {
		t.Fatal("accepted patch with trailing byte")
	}
	// Bad version and bad flags must fail.
	badVer := bytes.Clone(valid)
	badVer[0] = FormatVersion + 1
	if _, err := Decode(base, badVer, int64(len(target))); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("accepted bad version: %v", err)
	}
	badFlags := bytes.Clone(valid)
	badFlags[1] = 0x80
	if _, err := Decode(base, badFlags, int64(len(target))); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("accepted bad flags: %v", err)
	}
	// Crafted negative seek out of bounds must fail cleanly (no panic).
	var ctrl bytes.Buffer
	ctrl.WriteByte(opSeek)
	var v [binary.MaxVarintLen64]byte
	ctrl.Write(v[:binary.PutVarint(v[:], -100)])
	var crafted bytes.Buffer
	crafted.WriteByte(FormatVersion)
	crafted.WriteByte(0)
	crafted.Write(v[:binary.PutUvarint(v[:], 16)])
	crafted.Write(v[:binary.PutUvarint(v[:], uint64(ctrl.Len()))])
	crafted.Write(v[:binary.PutUvarint(v[:], 0)])
	crafted.Write(v[:binary.PutUvarint(v[:], 0)])
	crafted.Write(ctrl.Bytes())
	if _, err := Decode(base, crafted.Bytes(), 16); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("accepted out-of-bounds seek: %v", err)
	}
	// Crafted copy past base end must fail cleanly.
	ctrl.Reset()
	ctrl.Write(v[:binary.PutUvarint(v[:], (uint64(len(base)+10)<<2)|opCopy)])
	crafted.Reset()
	crafted.WriteByte(FormatVersion)
	crafted.WriteByte(0)
	crafted.Write(v[:binary.PutUvarint(v[:], uint64(len(base)+10))])
	crafted.Write(v[:binary.PutUvarint(v[:], uint64(ctrl.Len()))])
	crafted.Write(v[:binary.PutUvarint(v[:], 0)])
	crafted.Write(v[:binary.PutUvarint(v[:], 0)])
	crafted.Write(ctrl.Bytes())
	if _, err := Decode(base, crafted.Bytes(), int64(len(base)+10)); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("accepted out-of-bounds copy: %v", err)
	}
}

func TestPickBestBase(t *testing.T) {
	dir := t.TempDir()
	rng := rand.New(rand.NewPCG(7, 8))
	makeBlob := func(n int) []byte {
		b := make([]byte, n)
		for i := range b {
			b[i] = byte(rng.Uint32())
		}
		return b
	}
	target := makeBlob(64 << 10)
	unrelated := makeBlob(64 << 10)
	partial := append(bytes.Clone(target[:16<<10]), makeBlob(48<<10)...)
	closeMatch := bytes.Clone(target)
	closeMatch[100] ^= 0xff

	paths := []string{
		filepath.Join(dir, "unrelated"),
		filepath.Join(dir, "partial"),
		filepath.Join(dir, "close"),
	}
	for i, data := range [][]byte{unrelated, partial, closeMatch} {
		if err := os.WriteFile(paths[i], data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if got := PickBestBase(target, paths); got != 2 {
		t.Fatalf("PickBestBase = %d, want 2", got)
	}
	if got := PickBestBase(target, nil); got != -1 {
		t.Fatalf("empty candidates: %d, want -1", got)
	}
	if got := PickBestBase(target[:8], paths); got != -1 {
		t.Fatalf("short target: %d, want -1", got)
	}
	if got := PickBestBase(target, []string{paths[2], paths[0], paths[1]}); got != 0 {
		t.Fatalf("close match first: %d, want 0", got)
	}
	missing := filepath.Join(dir, "missing")
	if got := PickBestBase(target, []string{missing, paths[2]}); got != 1 {
		t.Fatalf("skipped missing candidate: %d, want 1", got)
	}
}
