package zig

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/iotest"
	"time"

	"gust/internal/store"
)

func fingerprintTool(t *testing.T) Tool {
	root := scratch(t)
	put(t, root, "zig", strings.Repeat("x", 131073))
	for _, name := range []string{"a/a", "a.zig", "std/libc/inside", "libc/stdio.h", "libcxx/x", "libcxxabi/y", "libtsan/z", "libunwind/w"} {
		put(t, root, "lib/"+name, name)
	}
	put(t, root, "lib/empty", "")
	return Tool{Exe: filepath.Join(root, "zig"), Lib: filepath.Join(root, "lib")}
}

// Independent sequential encoding of both 0.10.1 identities and memo keys.
func referenceFingerprint(t *testing.T, tool Tool, all bool) (string, string) {
	t.Helper()
	meta, content := sha256.New(), sha256.New()
	version := "zig-only-v2"
	if all {
		version = "zig-all-v1"
	}
	fmt.Fprintf(meta, "%s\x00%s\x00%s\x00", version, tool.Exe, tool.Lib)
	add := func(name, path string) {
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(meta, "%s\x00%d/%d/%d/%d\n", name, st.Size(), st.Mode(), st.ModTime().UnixNano(), store.StampOf(st).Change)
		fmt.Fprintf(content, "%s\x00%d\x00", name, len(data))
		content.Write(data)
	}
	add("zig", tool.Exe)
	err := filepath.WalkDir(tool.Lib, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(tool.Lib, path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			if !all && rel != "." && !inToolchain(filepath.ToSlash(rel)) {
				return filepath.SkipDir
			}
			return nil
		}
		add("lib/"+filepath.ToSlash(rel), path)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", content.Sum(nil)), fmt.Sprintf("%x", meta.Sum(nil))
}

func TestFingerprintEncoding(t *testing.T) {
	tool, cache := fingerprintTool(t), scratch(t)
	put(t, filepath.Dir(tool.Exe), "zig", strings.Repeat("odd-length!", 100003))
	time.Sleep(store.Settled + 100*time.Millisecond) // Newer files are never remembered.
	for _, all := range []bool{false, true} {
		want, key := referenceFingerprint(t, tool, all)
		path := filepath.Join(cache, "support", "fingerprints", key)
		for _, state := range []string{"fresh", "warm", "corrupt"} {
			if state == "corrupt" {
				if err := os.WriteFile(path, []byte("bad"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			var got string
			var err error
			if all {
				got, err = (&Sources{Cache: cache}).library(tool)
			} else {
				got, err = tool.Fingerprint(cache)
			}
			if err != nil || got != want {
				t.Fatalf("%s all=%v: %q, want %q: %v", state, all, got, want, err)
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != want {
				t.Fatalf("wrong memo for %s: %s %v", key, data, err)
			}
		}
	}
}

// A reader can return no bytes without an error. The next read must
// still use the half opposite the last successful handoff.
type pausedReader struct {
	in    io.Reader
	last  *byte
	pause bool
}

func (r *pausedReader) Read(p []byte) (int, error) {
	if &p[0] == r.last {
		return 0, errors.New("reused a buffer before the next handoff")
	}
	if r.pause {
		r.pause = false
		return 0, nil
	}
	r.pause, r.last = true, &p[0]
	return r.in.Read(p)
}

func TestCompilerReadAhead(t *testing.T) {
	data := strings.Repeat("abcdefg", 177)
	want := sha256.Sum256([]byte(data))
	for _, fail := range []error{nil, io.ErrUnexpectedEOF} {
		var in io.Reader = strings.NewReader(data)
		if fail != nil {
			in = io.MultiReader(in, iotest.ErrReader(fail))
		}
		h := sha256.New()
		n, err := readCompiler(h, &pausedReader{in: iotest.DataErrReader(in)}, make([]byte, 32))
		if n != int64(len(data)) || err != fail || !bytes.Equal(h.Sum(nil), want[:]) {
			t.Fatalf("got %d bytes, %x, %v; want %d, %x, %v", n, h.Sum(nil), err, len(data), want, fail)
		}
	}
}

type unsupportedClone struct {
	hash.Hash
	called bool
}

func (c *unsupportedClone) Clone() (hash.Cloner, error) {
	c.called = true
	return nil, errors.ErrUnsupported
}

func TestCompilerPrefix(t *testing.T) {
	tool := fingerprintTool(t)
	inspect := func(all bool) toolchainSnapshot {
		s, err := tool.snapshot(all)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	pure := inspect(false)
	recent := time.Unix(0, store.StampOf(pure.compiler).Change)
	later := recent.Add(time.Hour)
	if _, prefix, err := tool.hashSnapshot(pure, false, recent); err != nil || prefix != nil {
		t.Fatal("saved state from an unsettled compiler", err)
	}
	_, prefix, err := tool.hashSnapshot(pure, false, later)
	if err != nil {
		t.Fatal(err)
	}
	if prefix == nil {
		if cloneHash(sha256.New()) == nil {
			t.Skip("SHA-256 clone unavailable")
		}
		t.Fatal("settled compiler state missing")
	}
	tool.prefix = prefix
	full := inspect(true)
	want, _ := referenceFingerprint(t, tool, true)
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			got, _, err := tool.hashSnapshot(full, true, later)
			if err != nil || got != want {
				t.Errorf("shared prefix: got %q, want %q: %v", got, want, err)
			}
		})
	}
	group.Wait()
	check := func(start time.Time) {
		t.Helper()
		got, _, err := tool.hashSnapshot(inspect(true), true, start)
		want, _ := referenceFingerprint(t, tool, true)
		if err != nil || got != want {
			t.Fatalf("fallback: got %q, want %q: %v", got, want, err)
		}
	}
	unsupported := &unsupportedClone{Hash: prefix.state}
	for _, h := range []hash.Hash{struct{ hash.Hash }{prefix.state}, unsupported} {
		tool.prefix = &compilerPrefix{prefix.path, prefix.stamp, h}
		check(later)
	}
	if !unsupported.called {
		t.Fatal("matching compiler prefix was not used")
	}
	// A wrong state would corrupt the result if a guard were removed.
	tool.prefix = &compilerPrefix{prefix.path, prefix.stamp, sha256.New()}
	check(recent)
	tool.prefix.path += ".elsewhere"
	check(later)
	tool.prefix = prefix
	put(t, tool.Lib, "libc/stdio.h", "edited")
	check(later)
	put(t, tool.Lib, "new-compiler", strings.Repeat("y", 131073))
	if err := os.Rename(filepath.Join(tool.Lib, "new-compiler"), tool.Exe); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(tool.Exe, pure.compiler.ModTime(), pure.compiler.ModTime()); err != nil {
		t.Fatal(err)
	}
	check(later)
}

func TestToolFileLength(t *testing.T) {
	for _, ahead := range []bool{false, true} {
		for _, data := range []string{"short", "exact!", "longer than six"} {
			r := strings.NewReader(data)
			err := hashToolFile(sha256.New(), r, 6, make([]byte, 4), ahead)
			if (len(data) == 6) != (err == nil) || r.Len() != max(0, len(data)-7) {
				t.Fatalf("readAhead=%t, input=%q, %d bytes left: %v", ahead, data, r.Len(), err)
			}
		}
	}
}

func TestFingerprintRejectsChanges(t *testing.T) {
	t.Run("rename", func(t *testing.T) {
		tool := fingerprintTool(t)
		before, err := tool.snapshot(true)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(tool.Lib, "a.zig"), filepath.Join(tool.Lib, "b.zig")); err != nil {
			t.Fatal(err)
		}
		after, err := tool.snapshot(true)
		if err != nil || before.files.same(after.files) {
			t.Fatal("missed renamed library input", err)
		}
	})
	for _, change := range []string{"compiler removed", "short", "long", "missing", "replaced", "added", "link", "fifo", "symlink swap"} {
		t.Run(change, func(t *testing.T) {
			tool := fingerprintTool(t)
			s, err := tool.snapshot(true)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(tool.Lib, "a.zig")
			switch change {
			case "compiler removed":
				err = os.Remove(tool.Exe)
			case "short":
				put(t, tool.Lib, "a.zig", "x")
			case "long":
				put(t, tool.Lib, "a.zig", "longer")
			case "missing":
				err = os.Remove(path)
			case "replaced":
				put(t, tool.Lib, "new", "b.zig")
				err = os.Rename(filepath.Join(tool.Lib, "new"), path)
			case "added":
				put(t, tool.Lib, "new", "x")
			case "link":
				err = os.Symlink(path, filepath.Join(tool.Lib, "link"))
			case "fifo", "symlink swap":
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if change == "fifo" {
					err = syscall.Mkfifo(path, 0600)
				} else {
					err = os.Symlink(tool.Exe, path)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			if id, prefix, err := tool.hashSnapshot(s, true, time.Now()); err == nil || id != "" || prefix != nil {
				t.Fatal("accepted unstable toolchain", id, err)
			}
		})
	}
}

func TestFingerprintErrors(t *testing.T) {
	tool, cache := fingerprintTool(t), scratch(t)
	for _, bad := range []Tool{{Exe: tool.Lib}, {Exe: tool.Exe, Lib: tool.Exe}, {}} {
		if err := bad.WalkToolchain(nil); err == nil {
			t.Fatal("walk accepted invalid toolchain")
		}
		if _, err := bad.Fingerprint(cache); err == nil {
			t.Fatal("fingerprint accepted invalid toolchain")
		}
	}
	time.Sleep(store.Settled + 100*time.Millisecond) // Newer files are never remembered.
	if _, err := tool.Fingerprint(tool.Exe); err == nil {
		t.Fatal("ignored memo publication failure")
	}
	if err := os.Chmod(tool.Exe, 0); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() != 0 {
		if _, err := tool.Fingerprint(cache); !errors.Is(err, fs.ErrPermission) {
			t.Fatal("expected read error", err)
		}
		if _, err := os.Stat(filepath.Join(cache, "support")); !os.IsNotExist(err) {
			t.Fatal("published a failed read")
		}
	}
}
