package zig

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"sync"
	"time"

	"gust/internal/store"
)

// Sources memoizes per-build source reads/hashes/scans (zero value ready; skipped by post-compile checks).
type Sources struct {
	mu   sync.Mutex
	seen map[string]*scanned

	// Cache is Gust's own directory. It remembers the library's fingerprint.
	Cache string
	full  sync.Mutex
	id    string // of the whole library, once a program needed it
}

// library identifies the whole Zig library. Only programs with C code need
// it, because it has more than ten times as many files as the Zig part.
func (s *Sources) library(t Tool) (id string, err error) {
	s.full.Lock()
	defer s.full.Unlock()
	if s.id == "" {
		s.id, _, err = t.fingerprint(s.Cache, true)
	}
	return s.id, err
}

var errZigChanged = errors.New("Zig or its library changed since this build started")

// Recheck compares the toolchain with the one that t and id describe. A build
// that waits for edits can outlive a change to it.
func (s *Sources) Recheck(ctx context.Context, exe string, t Tool, id string) error {
	path := directCompiler(exe)
	now, err := discover(ctx, exe, path, startupKey(path), s.Cache, nil)
	if err != nil {
		return err
	}
	now.prefix = t.prefix
	if now != t {
		return errZigChanged
	}
	return s.SameFiles(t, id)
}

// SameFiles compares only the files of Zig. A worker calls it after a compile,
// because its connection can outlive a change to them.
func (s *Sources) SameFiles(t Tool, id string) error {
	now, err := t.Fingerprint(s.Cache)
	if err != nil {
		return err
	}
	if now != id {
		return errZigChanged
	}
	s.full.Lock()
	defer s.full.Unlock()
	if s.id == "" {
		return nil
	}
	all, _, err := t.fingerprint(s.Cache, true)
	if err == nil && all != s.id {
		err = errZigChanged
	}
	return err
}

type scanned struct {
	mu    sync.Mutex
	valid bool
	stamp store.Stamp
	file  store.File
	deps  []dependency
	err   error // from the scan, after the imports in deps
}

type dependency struct {
	path   string
	source bool
	joined bool
}

// read returns the file and the imports of a source whose metadata is info.
// Actions that need the same file at the same time wait for one read.
func (s *Sources) read(full, name string, info fs.FileInfo) (store.File, []dependency, error) {
	s.mu.Lock()
	if s.seen == nil {
		s.seen = map[string]*scanned{}
	}
	e := s.seen[full]
	if e == nil {
		e = &scanned{}
		s.seen[full] = e
	}
	s.mu.Unlock()

	e.mu.Lock()
	defer e.mu.Unlock()
	now := store.StampOf(info)
	if e.valid && e.stamp == now {
		return e.file, e.deps, e.err
	}
	e.valid = false
	started := time.Now()
	data, err := os.ReadFile(full)
	if err != nil {
		return store.File{}, nil, err
	}
	file := store.File{Path: name, Hash: store.Sum(data), Size: int64(len(data)), Exec: info.Mode()&0111 != 0}
	var deps []dependency
	err = imports(data, func(d dependency) error {
		deps = append(deps, d)
		return nil
	})
	// Remember it only if the bytes belong to these timestamps.
	after, statErr := os.Lstat(full)
	if statErr == nil && store.StampOf(after) == now && now.SettledAt(started) {
		e.valid, e.stamp, e.file, e.deps, e.err = true, now, file, deps, err
	}
	return file, deps, err
}
