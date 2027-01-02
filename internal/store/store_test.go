package store

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestOpenRejectsSharedDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(dir); err != nil || info.Mode().Perm() != 0700 {
		t.Fatalf("cache directory mode: %v %v", info, err)
	}
	if err := os.Chmod(filepath.Join(s.Dir, "tmp"), 0777); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(filepath.Join(s.Dir, "tmp")); err != nil || info.Mode().Perm() != 0700 {
		t.Fatalf("temporary directory mode: %v %v", info, err)
	}
}

func TestRoundTrip(t *testing.T) {
	s := newStore(t)
	key := Sum([]byte("compiler action"))
	dir := t.TempDir()
	src := filepath.Join(dir, "original")
	if err := os.WriteFile(src, []byte("executable"), 0755); err != nil {
		t.Fatal(err)
	}
	files, err := s.Capture(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || !files[0].Exec {
		t.Fatal(files)
	}
	if err := s.Save(key, Result{Reply: []byte("hello"), Files: files}); err != nil {
		t.Fatal(err)
	}
	found, ok := s.Lookup(key)
	if !ok || string(found.Reply) != "hello" {
		t.Fatal("cache miss")
	}
	for range 2 {
		if err := s.Stage(found.Files, dir); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(src)
		if err != nil || string(raw) != "executable" {
			t.Fatalf("%q %v", raw, err)
		}
		if err := os.WriteFile(src, []byte("changed"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(s.Blob(files[0].Hash), []byte("corruption"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.Stage(files, dir); !errors.Is(err, ErrContent) {
		t.Fatalf("corruption passed: %v", err)
	}
	if _, ok := s.Lookup(key); ok {
		t.Fatal("bad entry still usable")
	}
	if got, _ := os.ReadFile(src); string(got) != "changed" {
		t.Fatalf("overwrote destination: %q", got)
	}
}

func TestRejectManifest(t *testing.T) {
	f := File{Path: "file", Hash: Sum(nil)}
	for _, bad := range []string{"", "/absolute", "../escape", "dir/../x", "dir//x", "./x", "dir\\file", ".", "x\x00y"} {
		b := f
		b.Path = bad
		if Validate([]File{b}) == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if Validate([]File{f, f}) == nil {
		t.Fatal("duplicate")
	}
	if Validate([]File{{Path: "x", Hash: f.Hash, Size: -1}}) == nil {
		t.Fatal("negative size")
	}
	s := newStore(t)
	if err := s.Put(f, strings.NewReader("extra")); err == nil || s.Has(f) {
		t.Fatal("accepted extra bytes")
	}
	if err := s.Put(File{Path: "x", Hash: "../not-a-hash"}, bytes.NewReader(nil)); err == nil {
		t.Fatal("bad hash")
	}
}

func TestConcurrentWriters(t *testing.T) {
	s := newStore(t)
	key := Sum([]byte("key"))
	data := bytes.Repeat([]byte("a"), 10000)
	f := File{Path: "bin/file", Size: int64(len(data)), Hash: Sum(data)}
	dest := filepath.Join(t.TempDir(), "out")
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if err := s.Put(f, bytes.NewReader(data)); err != nil {
				t.Error(err)
			}
			if err := s.Save(key, Result{Files: []File{f}}); err != nil {
				t.Error(err)
			}
			if err := s.Stage([]File{f}, dest); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	found, ok := s.Lookup(key)
	if !ok || string(found.Reply) != "" || len(found.Files) != 1 || found.Files[0] != f {
		t.Fatal("missing entry", found, ok)
	}
	if got, err := os.ReadFile(filepath.Join(dest, f.Path)); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("staged %q %v", got, err)
	}
	if err := os.WriteFile(filepath.Join(s.Dir, "actions", key[:2], key), bytes.Repeat([]byte("x"), 100), 0600); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Lookup(key); ok {
		t.Fatal("corrupt record")
	}
}

// A file from the cache must be as private as one from the compiler.
func TestInstallFollowsUmask(t *testing.T) {
	previous := umask
	t.Cleanup(func() { umask = previous })
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("object")
	f := File{Path: "a.o", Hash: Sum(data), Size: int64(len(data))}
	if err := s.Put(f, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	for mask, want := range map[fs.FileMode][2]fs.FileMode{0022: {0644, 0755}, 0077: {0600, 0700}, 0002: {0664, 0775}} {
		umask = mask
		for i, exec := range []bool{false, true} {
			f.Exec = exec
			dest := filepath.Join(t.TempDir(), "a.o")
			if err := s.Install(f, dest); err != nil {
				t.Fatal(err)
			}
			if info, err := os.Stat(dest); err != nil || info.Mode() != want[i] {
				t.Errorf("umask %o: mode %v, want %v (%v)", mask, info.Mode(), want[i], err)
			}
		}
	}
}
