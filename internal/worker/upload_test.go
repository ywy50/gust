package worker

import (
	"bytes"
	"compress/flate"
	"crypto/sha256"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"

	"gust/internal/store"
)

// largeInput returns 64 MiB that either cannot be compressed or shrinks well.
func largeInput(kind string) []byte {
	data := make([]byte, 0, 64<<20+64)
	r := rand.NewChaCha8([32]byte{1})
	if kind == "random" {
		data = data[:64<<20]
		_, _ = r.Read(data)
		return data
	}
	for len(data) < 64<<20 {
		data = fmt.Appendf(data, "symbol %d size %d\n", r.Uint64()%4096, r.Uint64()%65536)
	}
	return data[:64<<20]
}

// BenchmarkLargeUpload separates processor and disk cost from the network.
func BenchmarkLargeUpload(b *testing.B) {
	for _, kind := range []string{"random", "text"} {
		data := largeInput(kind)
		f := store.File{Path: "big.bin", Hash: store.Sum(data), Size: int64(len(data))}
		dir := b.TempDir()
		if err := os.WriteFile(filepath.Join(dir, f.Path), data, 0600); err != nil {
			b.Fatal(err)
		}
		run := func(name string, work func(b *testing.B)) {
			b.Run(kind+"/"+name, func(b *testing.B) {
				b.SetBytes(f.Size)
				for b.Loop() {
					work(b)
				}
			})
		}
		open := func(b *testing.B) *store.Store {
			s, err := store.Open(b.TempDir())
			if err != nil {
				b.Fatal(err)
			}
			return s
		}
		run("hash", func(b *testing.B) { sha256.Sum256(data) })
		run("compress", func(b *testing.B) {
			w, _ := flate.NewWriter(io.Discard, flate.DefaultCompression)
			_, _ = w.Write(data)
			_ = w.Close()
		})
		send := func(b *testing.B, out io.Writer) {
			root, err := os.OpenRoot(dir)
			if err != nil {
				b.Fatal(err)
			}
			defer root.Close()
			c := NewConn(nil, out)
			if err := c.upload(open(b), root, f); err != nil {
				b.Fatal(err)
			}
			if err := c.out.Flush(); err != nil {
				b.Fatal(err)
			}
		}
		run("send", func(b *testing.B) { send(b, io.Discard) })
		var wire bytes.Buffer
		send(b, &wire)
		run("receive", func(b *testing.B) {
			if err := NewConn(bytes.NewReader(wire.Bytes()), nil).readFile(open(b), f); err != nil {
				b.Fatal(err)
			}
		})
		b.Logf("%s: %d bytes on the wire", kind, wire.Len())
	}
}
