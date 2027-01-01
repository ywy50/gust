package linker

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"gust/internal/store"
)

// Allow two threaded links at twice the compiler's 1 GiB estimate each.
const parallelHeadroom = 4 << 30

func lowLinkMemory(root fs.FS) bool {
	info, _ := fs.ReadFile(root, "proc/meminfo")
	for line := range strings.SplitSeq(string(info), "\n") {
		if value, ok := strings.CutPrefix(line, "MemAvailable:"); ok {
			fields := strings.Fields(value)
			if len(fields) == 2 && fields[1] == "kB" {
				if kb, err := strconv.ParseUint(fields[0], 10, 64); err == nil && kb < parallelHeadroom/1024 {
					return true
				}
			}
			break
		}
	}
	// A parent slice can constrain an unlimited leaf. Compare each limit
	// against the usage of that same group, including its other children.
	groups, _ := fs.ReadFile(root, "proc/self/cgroup")
	for line := range strings.SplitSeq(string(groups), "\n") {
		group, ok := strings.CutPrefix(line, "0::")
		if !ok || !path.IsAbs(group) || path.Clean(group) != group {
			continue
		}
		for {
			dir := path.Join("sys/fs/cgroup", group)
			used, _ := memoryBytes(root, dir, "memory.current")
			for _, file := range []string{"memory.high", "memory.max"} {
				if limit, ok := memoryBytes(root, dir, file); ok && (used >= limit || limit-used < parallelHeadroom) {
					return true
				}
			}
			if group == "/" {
				break
			}
			group = path.Dir(group)
		}
	}
	return false
}

func memoryBytes(root fs.FS, dir, file string) (uint64, bool) {
	data, _ := fs.ReadFile(root, path.Join(dir, file))
	value, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
	return value, err == nil // Only a numeric value sets a finite limit.
}

// Every driver runs in a separate process. Keep one inode per cache, even
// after the last close, so a waiting process cannot acquire a stale lock.
// A cache or filesystem without advisory locks keeps the ordinary link route.
func linkLease(ctx context.Context, low bool) *os.File {
	cache, err := store.UserDir()
	if err != nil {
		return nil
	}
	dir := filepath.Join(cache, "locks")
	if os.MkdirAll(dir, 0700) != nil {
		return nil
	}
	f, err := os.OpenFile(filepath.Join(dir, "native-link"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil
	}
	mode := syscall.LOCK_SH
	if low {
		mode = syscall.LOCK_EX
	}
	if waitLinkLock(ctx, f, mode) {
		return f
	}
	f.Close()
	return nil
}

func waitLinkLock(ctx context.Context, f *os.File, mode int) bool {
	for ctx.Err() == nil {
		err := syscall.Flock(int(f.Fd()), mode|syscall.LOCK_NB)
		if err == nil {
			return true
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			break
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(10 * time.Millisecond):
		}
	}
	return false
}
