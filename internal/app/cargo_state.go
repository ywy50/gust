package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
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
	// Builds that start together must agree on one number.
	lock, err := os.OpenFile(filepath.Join(r.dir, "client.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return nil, err
	}
	if r.readClient() == nil {
		return r, nil
	}
	// The workers delete what they kept for a damaged number because of its age.
	var id [32]byte
	_, _ = rand.Read(id[:])
	r.client = hex.EncodeToString(id[:])
	if err := store.Atomic(filepath.Join(r.dir, "client"), 0600, func(out io.Writer) error {
		_, err := io.WriteString(out, r.client)
		return err
	}); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *rustStates) readClient() error {
	data, err := os.ReadFile(filepath.Join(r.dir, "client"))
	if err != nil {
		return err
	}
	if !store.ValidHash(string(data)) {
		return errors.New("damaged client number")
	}
	r.client = string(data)
	return nil
}

func (r *rustStates) worker(key string) string {
	data, _ := os.ReadFile(filepath.Join(r.dir, key))
	return string(data)
}

func (r *rustStates) set(key, worker string) error {
	return store.Atomic(filepath.Join(r.dir, key), 0600, func(out io.Writer) error {
		_, err := io.WriteString(out, worker)
		return err
	})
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
// Whatever goes wrong here, the workers delete the state because of its age.
func forgetRustStates(ctx context.Context) {
	warn := func(format string, args ...any) {
		fmt.Fprintf(os.Stderr, "gust: "+format+". Workers delete it after %d days without use, at their next Rust build\n",
			append(args, rustcompile.StateAge/(24*time.Hour))...)
	}
	cache, err := store.UserDir()
	if err != nil {
		warn("could not find the record of Rust compiler state on workers: %v", err)
		return
	}
	r := &rustStates{dir: rustStateDir(cache)}
	workers := map[string]bool{}
	for _, entry := range r.records() {
		if name := r.worker(entry.Name()); name != "" {
			workers[name] = true
		}
	}
	if len(workers) != 0 {
		if err := r.readClient(); err != nil {
			warn("could not delete Rust compiler state on workers: %v", err)
			clear(workers)
		}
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
		warn("could not delete Rust compiler state on %s", strings.Join(failed, ", "))
	}
	if err := os.RemoveAll(r.dir); err != nil {
		warn("could not delete the record of Rust compiler state on workers: %v", err)
	}
}

func (e event) stateNote() string {
	if e.RustStateTrace == nil {
		return ""
	}
	return fmt.Sprintf("   state reused=%t", e.RustStateTrace.Reused)
}
