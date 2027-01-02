package store

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"
)

func TestValidHashAlphabet(t *testing.T) {
	const digits = "0123456789abcdef"
	prefix := strings.Repeat(digits, 4)
	for _, bad := range []string{"", prefix[:63], prefix + "0"} {
		if ValidHash(bad) {
			t.Fatalf("accepted %d hash bytes", len(bad))
		}
	}
	for i := range 256 {
		if ValidHash(prefix[:63]+string([]byte{byte(i)})) != (strings.IndexByte(digits, byte(i)) >= 0) {
			t.Fatalf("wrong result for byte %x", i)
		}
		if ValidHash(string([]byte{byte(i)})+prefix[:63]) != (strings.IndexByte(digits, byte(i)) >= 0) {
			t.Fatalf("wrong result for first byte %x", i)
		}
	}
}

func TestVerificationBoundaries(t *testing.T) {
	for _, n := range []int{0, 1, 4096, 32767, 32768, 32769, 131073} {
		data := bytes.Repeat([]byte("a"), n)
		f := File{Path: "out", Hash: Sum(data), Size: int64(n)}
		var out bytes.Buffer
		if err := verifiedCopy(&out, bytes.NewReader(data), f); err != nil || !bytes.Equal(data, out.Bytes()) {
			t.Fatalf("copy %d bytes: %v", n, err)
		}
		in := bytes.NewReader(append(data, 'b', 'c'))
		if err := verifiedCopy(io.Discard, in, f); !errors.Is(err, ErrContent) || in.Len() != 1 {
			t.Fatalf("oversized input at %d: %v, %d bytes left", n, err, in.Len())
		}
		if n > 0 {
			for _, bad := range [][]byte{data[:n-1], bytes.ToUpper(data)} {
				if err := verifiedCopy(io.Discard, bytes.NewReader(bad), f); !errors.Is(err, ErrContent) {
					t.Fatalf("accepted damaged %d-byte input: %v", n, err)
				}
			}
		}
	}
}

func TestVerificationFailures(t *testing.T) {
	path := t.TempDir()
	if _, err := Describe(path, "directory"); err == nil {
		t.Fatal("accepted directory")
	}
	if _, err := Describe(filepath.Join(path, "missing"), "missing"); err == nil {
		t.Fatal("accepted missing file")
	}
	f := File{Path: "obj", Hash: Sum(nil), Size: 64000}
	if err := verifiedCopy(io.Discard, iotest.ErrReader(io.ErrUnexpectedEOF), f); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("lost source error: %v", err)
	}
}

// Hold the first chunk of each copy until every buffer is in use.
type gatedWriter struct {
	output *bytes.Buffer
	ready  chan<- struct{}
	start  <-chan struct{}
}

func (w gatedWriter) Write(p []byte) (int, error) {
	if w.output.Len() == 0 {
		w.ready <- struct{}{}
		<-w.start
	}
	return w.output.Write(p)
}

func TestParallelVerification(t *testing.T) {
	const copies = 16
	ready := make(chan struct{}, copies)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range copies {
		wg.Go(func() {
			data := bytes.Repeat([]byte{byte(i)}, 65000+i)
			f := File{Path: "obj", Hash: Sum(data), Size: int64(len(data))}
			var out bytes.Buffer
			if err := verifiedCopy(gatedWriter{&out, ready, start}, bytes.NewReader(data), f); err != nil || !bytes.Equal(data, out.Bytes()) {
				t.Errorf("copy %d: %v", i, err)
			}
		})
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for range copies {
		select {
		case <-ready:
		case <-timer.C:
			close(start)
			t.Fatal("copies blocked on scratch space")
		}
	}
	close(start)
	wg.Wait()
}

func TestSingleOutputNote(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	dest := t.TempDir()
	note := filepath.Join(dest, "note")
	if err := s.Restore(nil, dest, note); err == nil {
		t.Fatal("accepted empty manifest")
	}
	data := bytes.Repeat([]byte("a"), 70000)
	f := File{Path: "obj", Hash: Sum(data), Size: int64(len(data))}
	if err := s.Put(f, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dest, f.Path)
	if err := s.Install(f, path); err != nil {
		t.Fatal(err)
	}
	t0, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(Settled + 100*time.Millisecond)
	restore := func() {
		t.Helper()
		if err := s.Restore([]File{f}, dest, note); err != nil {
			t.Fatal(err)
		}
	}
	restore()
	prev, err := os.Stat(note)
	if err != nil {
		t.Fatal(err)
	}
	restore()
	if got, err := os.Stat(note); err != nil || !os.SameFile(got, prev) {
		t.Fatalf("matching note replaced: %v", err)
	}
	if err := os.WriteFile(path, bytes.ToUpper(data), f.Mode()); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, t0.ModTime(), t0.ModTime()); err != nil {
		t.Fatal(err)
	}
	restore()
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("kept stale bytes: %v", err)
	}
}

func BenchmarkVerify(b *testing.B) {
	data := bytes.Repeat([]byte("Zig object"), 8192)
	f := File{Path: "out.o", Hash: Sum(data), Size: int64(len(data))}
	path := filepath.Join(b.TempDir(), f.Path)
	if err := os.WriteFile(path, data, 0600); err != nil {
		b.Fatal(err)
	}
	b.Run("Hash", func(b *testing.B) {
		var hashes [1024]string
		for i := range hashes {
			hashes[i] = Sum(data[:i])
		}
		i := 0
		for b.Loop() {
			if !ValidHash(hashes[i]) {
				b.Fatal("invalid hash")
			}
			i = (i + 1) % len(hashes)
		}
	})
	b.Run("Describe", func(b *testing.B) {
		for b.Loop() {
			if got, err := Describe(path, f.Path); err != nil || got != f {
				b.Fatal(got, err)
			}
		}
	})
	b.Run("Copy", func(b *testing.B) {
		var in bytes.Reader
		for b.Loop() {
			in.Reset(data)
			if err := verifiedCopy(io.Discard, &in, f); err != nil {
				b.Fatal(err)
			}
		}
	})
}
