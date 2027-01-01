package linker

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestRetryAtArgumentLimit(t *testing.T) {
	t.Setenv("GUST_CACHE_DIR", t.TempDir())
	t.Setenv(linkActive, "")
	os.Unsetenv(linkActive)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	const driver = "/bin/true"
	// Find the real execve boundary with this process's environment and
	// stack limit. Keep each argument smaller than Linux's per-string cap.
	block := strings.Repeat("x", 32<<10)
	payload := func(n int) []string {
		var args []string
		for n > 0 {
			width := min(n, len(block))
			args = append(args, block[:width])
			n -= width
		}
		return args
	}
	lo, hi := 0, 8<<20
	for lo+1 < hi {
		mid := (lo + hi) / 2
		err := exec.CommandContext(ctx, driver, payload(mid)...).Run()
		switch {
		case err == nil:
			lo = mid
		case errors.Is(err, syscall.E2BIG):
			hi = mid
		default:
			t.Fatal(err)
		}
	}
	args := payload(lo)
	held := linkLease(ctx, true)
	if held == nil {
		t.Fatal("missing initial lease")
	}
	defer held.Close()
	marked := driverCommand(ctx, driver, args, held)
	if err := marked.Run(); !errors.Is(err, syscall.E2BIG) || marked.Process != nil {
		t.Fatalf("marked driver should fail before starting: %v", err)
	}
	if code := original(ctx, driver, args, Options{}, held); code != 0 {
		t.Fatalf("original driver failed at argument boundary: %d", code)
	}
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != syscall.EBADF {
		t.Fatal("unmarked retry retained the parent lease")
	}
}
