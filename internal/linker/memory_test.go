package linker

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/fstest"
	"time"
)

func TestLinkMemorySignals(t *testing.T) {
	for _, tc := range []struct {
		name, host, group, current, high, limit string
		parent                                  string
		low                                     bool
	}{
		{"missing", "", "", "", "", "", "", false},
		{"host", "MemAvailable: 4194303 kB", "/job", "", "max", "max", "", true},
		{"threshold", "MemAvailable: 4194304 kB", "/job", "1", "max", "4294967297", "", false},
		{"nested parent", "MemAvailable: 9900000 kB", "/user/job", "4", "max", "max", "5368709120", true},
		{"high threshold", "MemAvailable: 9900000 kB", "/job", "1073741825", "5368709120", "max", "", true},
		{"at hard limit", "", "/job", "4294967296", "max", "4294967296", "", true},
		{"above limit", "", "/job", "4294967297", "max", "4294967296", "", true},
		{"scope root", "", "/", "0", "max", "100", "", true},
		{"missing usage", "", "/job", "", "max", "500", "", true},
		{"malformed", "MemAvailable: garbage kB", "/job", "-1", "bogus", "max", "max", false},
		{"invalid units", "MemAvailable: 1 MB", "/job", "0", "max", "max", "", false},
		{"overflow", "MemAvailable: 18446744073709551616 kB", "/job", "invalid", "-1", "18446744073709551615", "", false},
		{"unsafe path", "", "/../job", "0", "1", "1", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := fstest.MapFS{}
			put := func(file, value string) {
				if value != "" {
					files[file] = &fstest.MapFile{Data: []byte(value + "\n")}
				}
			}
			put("proc/meminfo", "MemTotal: 100000000 kB\n"+tc.host)
			put("proc/self/cgroup", "1:memory:/legacy\n0::"+tc.group)
			dir := filepath.Join("sys/fs/cgroup", tc.group)
			put(filepath.Join(dir, "memory.current"), tc.current)
			put(filepath.Join(dir, "memory.high"), tc.high)
			put(filepath.Join(dir, "memory.max"), tc.limit)
			put("sys/fs/cgroup/user/memory.max", tc.parent)
			put("sys/fs/cgroup/user/memory.current", "1073741825")
			if got := lowLinkMemory(files); got != tc.low {
				t.Fatalf("low=%v, want %v", got, tc.low)
			}
		})
	}
}

// Signal a failed nonblocking acquisition at the first cancellable wait.
type waitingLink struct {
	context.Context
	once    sync.Once
	waiting func()
}

func (c *waitingLink) Done() <-chan struct{} {
	c.once.Do(c.waiting)
	return c.Context.Done()
}

func TestLinkLeasePeer(t *testing.T) {
	mode := os.Getenv("GUST_TEST_LINK_LEASE")
	if mode == "" {
		return
	}
	ctx := &waitingLink{Context: t.Context(), waiting: func() { fmt.Println("waiting") }}
	f := linkLease(ctx, mode == "exclusive")
	if f == nil {
		t.Fatal("lease unavailable")
	}
	fmt.Println("acquired")
	f.Close()
}

func TestProcessLinkLeases(t *testing.T) {
	t.Setenv("GUST_CACHE_DIR", t.TempDir())
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		low   bool
		peer  string
		waits bool
	}{
		{false, "shared", false}, {false, "exclusive", true}, {true, "shared", true}, {true, "exclusive", true},
	} {
		t.Run(fmt.Sprintf("low=%v/peer=%s", tc.low, tc.peer), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			held := linkLease(ctx, tc.low)
			if held == nil {
				t.Fatal("no initial lease")
			}
			defer held.Close()
			cmd := exec.CommandContext(ctx, exe, "-test.run=^TestLinkLeasePeer$")
			cmd.Env = append(os.Environ(), "GUST_TEST_LINK_LEASE="+tc.peer, "GORACE=atexit_sleep_ms=0")
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			lines := bufio.NewScanner(out)
			lines.Scan()
			first := lines.Text()
			if tc.waits {
				held.Close()
			}
			for lines.Scan() {
			}
			if err := cmd.Wait(); err != nil {
				t.Fatalf("%v: %s", err, stderr.String())
			}
			if (tc.waits && first != "waiting") || (!tc.waits && first != "acquired") {
				t.Fatalf("unexpected peer result %q", first)
			}
		})
	}
}

func TestCancelLinkWait(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("GUST_CACHE_DIR", cache)
	held := linkLease(t.Context(), true)
	if held == nil {
		t.Fatal("missing initial lease")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var trace bytes.Buffer
	called := false
	waiter := &waitingLink{Context: ctx, waiting: func() { called = true; cancel() }}
	code := attempt(waiter, "/missing", nil, "lld", "-fuse-ld=lld", Options{Trace: true, TraceWriter: &trace})
	if code != 130 || !called || trace.Len() != 0 {
		t.Fatalf("cancellation started a link: %d %q", code, trace.String())
	}
	if code := attempt(ctx, "/missing", nil, "lld", "-fuse-ld=lld", Options{Rust: true}); code != 130 {
		t.Fatal("unexpected cancellation status", code)
	}
	held.Close()
	if waitLinkLock(t.Context(), held, syscall.LOCK_EX) {
		t.Fatal("locked a closed descriptor")
	}
	next := linkLease(t.Context(), true)
	if next == nil {
		t.Fatal("no lease after cancellation")
	}
	next.Close()
}

func TestNestedLinkAdmission(t *testing.T) {
	t.Setenv("GUST_CACHE_DIR", t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	// Force a held exclusive lease even on a host with plentiful memory.
	held := linkLease(ctx, true)
	if held == nil {
		t.Fatal("no initial lease")
	}
	defer held.Close()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := driverCommand(ctx, exe, []string{"-test.run=^TestNestedLinkPeer$"}, held)
	cmd.Env = append(cmd.Env, "GUST_TEST_NESTED_LINK=1", "GORACE=atexit_sleep_ms=0")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("nested link: %v %s", err, output)
	}
	if os.Getenv(linkActive) != "" {
		t.Fatal("leaked marker into caller")
	}
}

func TestNestedLinkPeer(t *testing.T) {
	if os.Getenv("GUST_TEST_NESTED_LINK") != "1" {
		return
	}
	if os.Getenv(linkActive) != "1" {
		t.Fatal("driver lease not inherited")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if code := attempt(ctx, "/bin/true", nil, "lld", "-fuse-ld=lld", Options{}); code != 0 {
		t.Fatal("nested attempt waited on its own parent", code)
	}
}

func TestRetryKeepsLinkAdmission(t *testing.T) {
	t.Setenv("GUST_CACHE_DIR", t.TempDir())
	driver := filepath.Join(t.TempDir(), "driver")
	script := "#!/bin/sh\n[ \"$GUST_INTERNAL_LINK_ACTIVE\" = 1 ] || exit 77\n[ \"$1\" = original ] || exit 42\n"
	if err := os.WriteFile(driver, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if code := attempt(t.Context(), driver, []string{"candidate"}, "lld", "flag", Options{Original: []string{"original"}}); code != 0 {
		t.Fatal("retry lost admission", code)
	}
}

func TestNativeLinkLease(t *testing.T) {
	clearOverrides(t)
	driver, err := exec.LookPath("gcc")
	if err != nil {
		t.Skip(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := Probe(ctx, driver, "lld"); err != nil {
		t.Skip(err)
	}
	t.Chdir(t.TempDir())
	if err := os.WriteFile("main.c", []byte("int main(void) {return 0;}"), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(os.Getenv("GUST_CACHE_DIR"), "locks", "native-link")
	args := []string{"main.c", "-o", "app"}
	t.Setenv("GUST_LINKER", "default")
	if _, ok := Run(ctx, driver, args, Options{}); ok {
		t.Fatal("handled project default")
	}
	t.Setenv("GUST_LINKER", "lld")
	if _, ok := Run(ctx, driver, append(args, "-c"), Options{}); ok {
		t.Fatal("handled compile")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("default or compile participated in link admission")
	}
	var trace bytes.Buffer
	checked := false
	opts := Options{TraceJSON: true, TraceWriter: &trace, Verify: func(name string) error {
		checked = true
		f, err := os.OpenFile(path, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != syscall.EWOULDBLOCK {
			t.Fatal("driver ran without lease")
		}
		// Actual host pressure may change between admission and verification.
		// Check the mode matrix separately with fixed readings.
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
		if err != nil && err != syscall.EWOULDBLOCK {
			t.Fatal(err)
		}
		t.Logf("GCC LLD verified, exclusive=%v", err == syscall.EWOULDBLOCK)
		return nil
	}}
	if code, ok := Run(ctx, driver, args, opts); !ok || code != 0 || !checked || !strings.Contains(trace.String(), `"reason":"selected"`) || strings.Contains(trace.String(), "retry") {
		t.Fatalf("code=%d handled=%t trace=%s", code, ok, trace.String())
	}
	if err := exec.CommandContext(ctx, "./app").Run(); err != nil {
		t.Fatal(err)
	}
	next := linkLease(ctx, true)
	if next == nil {
		t.Fatal("link did not release its lease")
	}
	next.Close()
}

func TestUnavailableLease(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GUST_CACHE_DIR", dir)
	if err := os.MkdirAll(filepath.Join(dir, "locks", "native-link"), 0700); err != nil {
		t.Fatal(err)
	}
	if f := linkLease(t.Context(), true); f != nil {
		f.Close()
		t.Fatal("locked a directory")
	}
	if code := attempt(t.Context(), "/bin/true", nil, "lld", "flag", Options{}); code != 0 {
		t.Fatal("unavailable scheduling changed the driver result", code)
	}
	t.Setenv("GUST_CACHE_DIR", filepath.Join(dir, strings.Repeat("a", 300)))
	if f := linkLease(t.Context(), false); f != nil {
		f.Close()
		t.Fatal("expected cache creation error")
	}
	t.Setenv("GUST_CACHE_DIR", "")
	t.Setenv("HOME", "")
	t.Setenv("XDG_CACHE_HOME", "")
	if f := linkLease(t.Context(), true); f != nil {
		f.Close()
		t.Fatal("no configured cache")
	}
}
