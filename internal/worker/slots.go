package worker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"gust/internal/store"
)

func compileSlots() int { return runtime.GOMAXPROCS(0) }

// Independent worker processes use the same lock files. Never unlink these
// files while the store is in use: flock protects the inode, not its path.
func tryLock(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EINTR) {
			return nil, nil
		}
		return nil, err
	}
	return f, nil
}

func lockDir(s *store.Store) (string, error) {
	dir := filepath.Join(s.Dir, "locks")
	return dir, os.MkdirAll(dir, 0700)
}

func awaitLock(ctx context.Context, try func() (*os.File, error)) (*os.File, error) {
	var f *os.File
	err := waitLock(ctx, func() (bool, error) {
		var err error
		f, err = try()
		return f != nil, err
	})
	return f, err
}

func waitLock(ctx context.Context, try func() (bool, error)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if locked, err := try(); locked || err != nil {
		return err
	}
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if locked, err := try(); locked || err != nil {
			return err
		}
	}
}

func withCompileSlot(ctx context.Context, s *store.Store, compile func() (store.Result, error)) (store.Result, error) {
	return withCompileSlots(ctx, s, 1, compile)
}

func withCompileSlots(ctx context.Context, s *store.Store, weight int, compile func() (store.Result, error)) (store.Result, error) {
	dir, err := lockDir(s)
	if err != nil {
		return store.Result{}, err
	}
	n := compileSlots()
	weight = min(n, weight)
	if weight > 1 {
		// Multiple large links must not hold partial reservations while
		// waiting for each other's compiler slot.
		f, err := awaitLock(ctx, func() (*os.File, error) { return tryLock(filepath.Join(dir, "compile-heavy")) })
		if err != nil {
			return store.Result{}, err
		}
		defer f.Close()
	}
	for range weight {
		f, err := awaitLock(ctx, func() (*os.File, error) {
			for i := range n {
				f, err := tryLock(filepath.Join(dir, fmt.Sprintf("compile-%d", i)))
				if f != nil || err != nil {
					return f, err
				}
			}
			return nil, nil
		})
		if err != nil {
			return store.Result{}, err
		}
		defer f.Close()
	}
	return compile()
}

// receiveInputs reserves only missing blobs in digest order so overlapping
// manifests cannot deadlock.
func (c *Conn) receiveInputs(ctx context.Context, s *store.Store, files []store.File) error {
	if err := c.storePushed(s, files); err != nil {
		return err
	}
	seen := make(map[string]bool)
	var needed []store.File
	for _, f := range files {
		if seen[f.Hash] {
			continue
		}
		seen[f.Hash] = true
		if !validBlob(s, f) {
			needed = append(needed, f)
		}
	}
	if len(needed) == 0 {
		return nil
	}
	dir, err := lockDir(s)
	if err != nil {
		return err
	}
	slices.SortFunc(needed, func(a, b store.File) int { return strings.Compare(a.Hash, b.Hash) })
	unlock, err := lockInputs(ctx, dir, needed)
	if err != nil {
		return err
	}
	defer unlock()
	var request answer
	needed = slices.DeleteFunc(needed, func(f store.File) bool {
		if validBlob(s, f) {
			return true
		}
		request.Need = append(request.Need, f.Hash)
		return false
	})
	if len(needed) == 0 {
		return nil
	}
	if err := c.send(request); err != nil {
		return err
	}
	return c.readInputBatch(s, needed)
}
