package rustcompile

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"gust/internal/store"
)

// Limits on the incremental directories a worker keeps, across all clients.
const (
	stateBytes = 8 << 30
	stateCount = 256
	StateAge   = 7 * 24 * time.Hour
	// A job ends long before this, so an older private directory is abandoned.
	stateAbandoned = 2 * time.Hour
)

// StateKey names the crate whose incremental state a compilation can continue.
// The arguments contain the target directory, target, profile, features and
// dependencies. Source contents are left out, because rustc compares them.
func (a Action) StateKey() string {
	data, _ := json.Marshal([]any{a.ToolID, a.Dir, a.Args})
	return store.Sum(append([]byte("gust-rust-state-v1\x00"), data...))
}

// State is a crate's incremental directory while one job owns it.
type State struct {
	Dir    string // for rustc
	Reused bool   // an earlier compilation filled it
	Reason string // why existing state was not reused
	Bytes  int64  // after Keep
	path   string
	own    string
}

type stateRecord struct {
	Boot  string
	Bytes int64
}

func stateRoot(s *store.Store) string { return filepath.Join(s.Dir, "rust-state") }

func bootID() string {
	data, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
	return strings.TrimSpace(string(data))
}

// HasKept reports whether a state directory exists. Another job can still take it.
func HasKept(s *store.Store, client string, a Action) bool {
	_, err := os.Lstat(filepath.Join(stateRoot(s), client, a.StateKey()))
	return err == nil
}

// TakeState moves the crate's state to a private directory, so that no other
// job can use it, or starts an empty one. The caller must Close it.
func TakeState(s *store.Store, client string, a Action) (*State, error) {
	if !store.ValidHash(client) {
		return nil, errors.New("invalid owner of Rust state")
	}
	dir := filepath.Join(stateRoot(s), client)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	own, err := os.MkdirTemp(dir, "busy-")
	if err != nil {
		return nil, err
	}
	st := &State{Dir: filepath.Join(own, "incremental"), path: filepath.Join(dir, a.StateKey()), own: own}
	if err := syscall.Rename(st.path, own); err == nil { // os.Rename refuses an existing directory.
		record, err := readState(own)
		// After a crash of the machine, files can be incomplete.
		if err == nil && record.Boot == bootID() {
			st.Reused = true
		} else {
			st.Reason = "the worker restarted since it kept this crate's state"
			err = os.RemoveAll(st.Dir)
		}
		if err != nil {
			st.Close()
			return nil, err
		}
	}
	now := time.Now()
	if err := errors.Join(os.MkdirAll(st.Dir, 0700), os.Chtimes(own, now, now)); err != nil {
		st.Close()
		return nil, err
	}
	return st, nil
}

func readState(dir string) (stateRecord, error) {
	var r stateRecord
	data, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err == nil {
		err = json.Unmarshal(data, &r)
	}
	return r, err
}

// Keep gives the state back for the next edit. Newer state replaces older.
func (st *State) Keep() error {
	r := stateRecord{Boot: bootID()}
	err := filepath.WalkDir(st.Dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		info, err := d.Info()
		if err == nil {
			r.Bytes += info.Size()
		}
		return err
	})
	if err != nil {
		return err
	}
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(st.own, "state.json"), data, 0600); err != nil {
		return err
	}
	now := time.Now()
	if err := os.Chtimes(st.own, now, now); err != nil {
		return err
	}
	if err := dropState(st.path); err != nil {
		return err
	}
	if err := os.Rename(st.own, st.path); err != nil {
		return err
	}
	st.Bytes = r.Bytes
	return nil
}

// Close deletes the state unless it was kept.
func (st *State) Close() { _ = os.RemoveAll(st.own) }

// dropState first moves a directory out of reach of other jobs.
func dropState(path string) error {
	own, err := os.MkdirTemp(filepath.Dir(path), "busy-")
	if err != nil {
		return err
	}
	err = syscall.Rename(path, own)
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	} else if err != nil {
		err = os.RemoveAll(path)
	}
	return errors.Join(err, os.RemoveAll(own))
}

// SweepStates deletes the oldest states beyond the limits, and what jobs that
// were killed left behind. One entry it cannot delete does not stop it.
func SweepStates(s *store.Store, now time.Time) error {
	clients, err := os.ReadDir(stateRoot(s))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	type kept struct {
		path  string
		used  time.Time
		bytes int64
	}
	var all []kept
	var total int64
	var failed []error
	for _, client := range clients {
		dir := filepath.Join(stateRoot(s), client.Name())
		entries, err := os.ReadDir(dir)
		if err != nil {
			failed = append(failed, err)
			continue
		}
		for _, entry := range entries {
			path := filepath.Join(dir, entry.Name())
			info, err := entry.Info()
			if err != nil {
				continue // Another job took it.
			}
			if strings.HasPrefix(entry.Name(), "busy-") {
				if now.Sub(info.ModTime()) > stateAbandoned {
					failed = append(failed, os.RemoveAll(path))
				}
				continue
			}
			r, err := readState(path)
			if err != nil {
				// Keep publishes a complete directory. Without a record it is
				// damaged, unless another job has just taken it.
				if _, gone := os.Lstat(path); !errors.Is(gone, fs.ErrNotExist) {
					failed = append(failed, dropState(path))
				}
				continue
			}
			all = append(all, kept{path, info.ModTime(), r.Bytes})
			total += r.Bytes
		}
		_ = os.Remove(dir) // Only an empty directory disappears.
	}
	limit := int64(stateBytes)
	var disk syscall.Statfs_t
	if syscall.Statfs(s.Dir, &disk) == nil {
		limit = min(limit, (int64(disk.Bavail)*int64(disk.Bsize)+total)/4)
	}
	slices.SortFunc(all, func(a, b kept) int { return b.used.Compare(a.used) })
	var used int64
	for i, k := range all {
		used += k.bytes
		if i >= stateCount || used > limit || now.Sub(k.used) > StateAge {
			failed = append(failed, dropState(k.path))
			used -= k.bytes
		}
	}
	return errors.Join(failed...)
}

// ForgetStates deletes everything kept for one client.
func ForgetStates(s *store.Store, client string) error {
	if !store.ValidHash(client) {
		return errors.New("invalid owner of Rust state")
	}
	return os.RemoveAll(filepath.Join(stateRoot(s), client))
}
