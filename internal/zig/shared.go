package zig

import (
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
	// worker is set where the client's home directory is unknown.
	worker bool
	full   sync.Once
	id     string
	idErr  error
}

// library identifies the whole Zig library. Only programs with C code need
// it, because it has more than ten times as many files as the Zig part.
func (s *Sources) library(t Tool) (string, error) {
	s.full.Do(func() { s.id, _, s.idErr = t.fingerprint(s.Cache, true) })
	return s.id, s.idErr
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
