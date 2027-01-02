package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"gust/internal/fleet"
	"gust/internal/rustcompile"
	"gust/internal/store"
	"gust/internal/worker"
)

// rustStates remembers which worker keeps a crate's incremental state. Each
// file is named after the crate's state and contains a worker's name. It is a
// hint: the worker decides whether the state is still there.
type rustStates struct {
	dir, client string
}

func rustStateDir(cache string) string { return filepath.Join(cache, "rust-state") }

func openRustStates(cache string) (*rustStates, error) {
	r := &rustStates{dir: rustStateDir(cache)}
	if err := os.MkdirAll(r.dir, 0700); err != nil {
		return nil, err
	}
	var id [32]byte
	_, _ = rand.Read(id[:])
	path := filepath.Join(r.dir, "client")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err == nil {
		_, err = f.WriteString(hex.EncodeToString(id[:]))
		err = errors.Join(err, f.Close())
	}
	if err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if r.client = string(data); !store.ValidHash(r.client) {
		return nil, fmt.Errorf("damaged client number in %s", path)
	}
	return r, nil
}

func (r *rustStates) worker(key string) string {
	data, _ := os.ReadFile(filepath.Join(r.dir, key))
	return string(data)
}

func (r *rustStates) set(key, worker string) error {
	return os.WriteFile(filepath.Join(r.dir, key), []byte(worker), 0600)
}

// prune forgets crates whose state the worker has deleted because of its age.
func (r *rustStates) prune(now time.Time) {
	for _, entry := range r.records() {
		if info, err := entry.Info(); err == nil && now.Sub(info.ModTime()) > rustcompile.StateAge {
			_ = os.Remove(filepath.Join(r.dir, entry.Name()))
		}
	}
}

func (r *rustStates) records() []os.DirEntry {
	entries, _ := os.ReadDir(r.dir)
	return slices.DeleteFunc(entries, func(e os.DirEntry) bool { return !store.ValidHash(e.Name()) })
}

// forgetRustStates deletes this client's incremental state from every worker
// that the client remembers. It must run while the workers are still enrolled.
func forgetRustStates(ctx context.Context) error {
	cache, err := store.UserDir()
	if err != nil {
		return err
	}
	if _, err := os.Stat(rustStateDir(cache)); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	r, err := openRustStates(cache)
	if err != nil {
		return err
	}
	workers := map[string]bool{}
	for _, entry := range r.records() {
		workers[r.worker(entry.Name())] = true
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var mu sync.Mutex
	var failed []string
	var wg sync.WaitGroup
	for name := range workers {
		wg.Go(func() {
			if _, err := fleet.Cache(ctx, name, worker.CacheRequest{Action: "forget-rust-state", Client: r.client}); err != nil {
				mu.Lock()
				defer mu.Unlock()
				failed = append(failed, name)
			}
		})
	}
	wg.Wait()
	if len(failed) != 0 {
		slices.Sort(failed)
		fmt.Fprintf(os.Stderr, "gust: could not delete Rust compiler state on %s. It is deleted there after %d days without use, at the next Rust build\n",
			strings.Join(failed, ", "), rustcompile.StateAge/(24*time.Hour))
	}
	return os.RemoveAll(r.dir)
}

func (e event) stateNote() string {
	if e.RustStateTrace == nil {
		return ""
	}
	return fmt.Sprintf("   state reused=%t", e.RustStateTrace.Reused)
}
