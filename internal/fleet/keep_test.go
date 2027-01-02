package fleet

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"gust/internal/relay"
	"gust/internal/store"
	"gust/internal/worker"
	"gust/internal/zig"
)

// keeping runs the keeper inside this process, in a private short directory.
func keeping(t *testing.T) {
	t.Helper()
	dir, err := os.MkdirTemp("", "keep-")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", dir)
	original := startKeeper
	done := make(chan struct{}, 16)
	var started atomic.Int32 // Sessions of one build close at the same time.
	startKeeper = func(dir string) error {
		started.Add(1)
		go func() { _ = Keep(dir); done <- struct{}{} }()
		return nil
	}
	t.Cleanup(func() {
		_, _ = Disconnect()
		for range started.Load() {
			<-done
		}
		startKeeper = original
		os.RemoveAll(dir)
	})
}

// next is another command with the same configuration as p.
func next(t *testing.T, p *Pool) *Pool {
	t.Helper()
	n := New(p.ctx, p.config, p.s, zig.Tool{Version: p.hello.Version}, p.hello.ToolID)
	n.binary = p.binary
	t.Cleanup(n.Close)
	return n
}

func keepPool(t *testing.T, names ...string) *Pool {
	t.Helper()
	keeping(t) // Its cleanup must run after the pools are closed.
	p := fakePool(t, names...)
	p.config.Idle = time.Minute
	return p
}

func compiles(t *testing.T, p *Pool) {
	t.Helper()
	// The stand-in completes the protocol and rejects the fixture action.
	if _, _, err := p.Compile(fixturePlan()); !errors.Is(err, worker.ErrAction) {
		t.Fatal(err)
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting until", what)
		}
	}
}

func TestSessionServesLaterCommands(t *testing.T) {
	p := keepPool(t, "gust-1")
	for range 4 {
		compiles(t, p)
		if links := Links(); len(links) > 1 || (len(links) == 1 && !links[0].InUse) {
			t.Fatalf("unexpected sessions during a build: %+v", links)
		}
		p.Close()
		if links := Links(); len(links) != 1 || links[0].InUse || links[0].Worker != "gust-1" {
			t.Fatalf("session was not returned: %+v", links)
		}
		p = next(t, p)
	}
	contacts(t, "gust-1")
}

func TestKeptWorkersMatchProvider(t *testing.T) {
	for _, mode := range []string{"direct", "relay"} {
		t.Run(mode, func(t *testing.T) {
			p := keepPool(t, "gust-1")
			if mode == "relay" {
				behindGateway(t, p)
			}
			compiles(t, p)
			p.Close()
			check := func(c Config, open, busy bool) {
				t.Helper()
				active, found := c.KeptWorkers()["gust-1"]
				if found != open || active != busy {
					t.Fatalf("got open=%t busy=%t, want open=%t busy=%t", found, active, open, busy)
				}
			}
			c := p.config
			c.Sortie = ""
			check(c, true, false)
			c.Sortie = "/bin/false"
			check(c, false, false)
			c.Sortie, c.Provider = "", "/bin/false {name} {script}"
			check(c, false, false)
			other := p.config
			other.Via = "different"
			check(other, false, false)
			contacts(t, "gust-1")

			// Keep the same worker on another provider at the same gateway.
			if err := os.Symlink("sortie", filepath.Join(os.Getenv("HOME"), "other")); err != nil {
				t.Fatal(err)
			}
			q := next(t, p)
			q.config.Sortie, q.config.Provider = "", "other exec {name} -- {script}"
			compiles(t, q)
			check(p.config, true, false)
			q.Close()
			c = q.config
			c.Provider = "other   exec {name} -- {script}"
			check(c, true, false)
			c.Provider = "other run {name} -- {script}"
			check(c, false, false)
			r := next(t, q)
			compiles(t, r)
			check(q.config, true, true)
			check(p.config, true, false)
			r.Close()
			check(q.config, true, false)
			compiles(t, next(t, p))
			contacts(t, "gust-1", "gust-1")
			if mode == "relay" {
				logins(t, "relay relay")
			}
		})
	}
}

func TestIdlePoolLeavesKeeperAlone(t *testing.T) {
	p := keepPool(t, "gust-1")
	startKeeper = func(string) error { t.Error("started a keeper without a session"); return nil }
	p.Close()
	contacts(t)
}

func TestAnotherToolchainUsesTheSameSession(t *testing.T) {
	p := keepPool(t, "gust-1")
	compiles(t, p)
	p.Close()
	p = next(t, p)
	p.hello.ToolID = store.Sum([]byte("another toolchain"))
	compiles(t, p)
	contacts(t, "gust-1")
}

func TestInterruptedBuildDropsItsSession(t *testing.T) {
	p := keepPool(t, "gust-1")
	compiles(t, p)
	key := p.hosts[0].machine.t.key
	p.Close()
	borrowed := lease(key)
	if borrowed == nil {
		t.Fatal("could not borrow the kept session")
	}
	// A killed process closes its descriptors without returning the lease.
	borrowed.drop()
	eventually(t, "the keeper drops the session", func() bool { return len(Links()) == 0 })
	compiles(t, next(t, p))
	contacts(t, "gust-1", "gust-1")
}

func TestCompetingBuildsNeverShareASession(t *testing.T) {
	p := keepPool(t, "gust-1")
	compiles(t, p)
	p.Close()
	first, second := next(t, p), next(t, p)
	compiles(t, first)
	compiles(t, second)
	compiles(t, first)
	contacts(t, "gust-1", "gust-1")
	second.Close()
	first.Close()
	if links := Links(); len(links) != 1 || links[0].InUse {
		t.Fatalf("expected one idle session, got %+v", links)
	}
}

func TestCanceledBuildCannotReturnABusySession(t *testing.T) {
	p := keepPool(t, "gust-1")
	compiles(t, p)
	p.Close()
	ctx, cancel := context.WithCancel(t.Context())
	p = next(t, p)
	p.ctx = ctx
	compiles(t, p)
	cancel()
	if _, _, err := p.Compile(fixturePlan()); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	p.Close()
	// Whether select noticed the cancellation before or after taking the
	// slot, a later command must work.
	p.ctx = t.Context()
	compiles(t, next(t, p))
}

func TestOnlyGustStartsKeepers(t *testing.T) {
	if KeeperCommand != "" || startKeeper(t.TempDir()) == nil {
		t.Fatal("a test binary could start copies of itself")
	}
}

func TestIdleSessionExpires(t *testing.T) {
	p := keepPool(t, "gust-1")
	p.config.Idle = time.Second
	compiles(t, p)
	exited := p.hosts[0].machine.t.done
	p.Close()
	if len(Links()) != 1 {
		t.Fatal("session was not kept")
	}
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Fatal("the expired session process is still running")
	}
	eventually(t, "the keeper exits", func() bool {
		c, err := dialKeeper()
		if err == nil {
			c.Close()
		}
		return err != nil
	})
}

func TestDisconnectDuringBuild(t *testing.T) {
	p := keepPool(t, "gust-1")
	compiles(t, p)
	p.Close()
	p = next(t, p)
	compiles(t, p)
	if n, err := Disconnect(); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	compiles(t, p)
	contacts(t, "gust-1")
	p.Close()
	if len(Links()) != 0 {
		t.Fatal("a disconnected session came back")
	}
}

func TestOneShotAndUnsafeDirectories(t *testing.T) {
	p := keepPool(t, "gust-1")
	p.config.Idle = 0
	compiles(t, p)
	p.Close()
	if len(Links()) != 0 {
		t.Fatal("kept a session in one-shot mode")
	}
	dir := filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), "gust")
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := keepDir(); err == nil {
		t.Fatal("accepted a directory other users can enter")
	}
	p = next(t, p)
	p.config.Idle = time.Minute
	compiles(t, p)
	p.Close()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if len(Links()) != 0 {
		t.Fatal("used an unsafe directory")
	}
	for _, text := range []string{"soon", "-1s", "1ms", "25h"} {
		if _, err := parseIdle(text); err == nil {
			t.Errorf("accepted %q", text)
		}
	}
}

func TestIdleSeconds(t *testing.T) {
	for _, c := range []struct {
		in   time.Duration
		want int64
	}{
		{0, 0},
		{time.Second, 1},
		{1500 * time.Millisecond, 2},
		{10 * time.Minute, 600},
	} {
		if got := idleSeconds(c.in); got != c.want {
			t.Errorf("idleSeconds(%s)=%d, want %d", c.in, got, c.want)
		}
	}
}

// Another Gust build speaks another protocol. Neither the keeper nor the
// gateway relay may hand it this build's worker, or the reverse.
func TestKeptSessionsBelongToOneBuild(t *testing.T) {
	for _, via := range []string{"", "gateway"} {
		c := Config{Workers: []string{"gust-1"}, Sortie: "sortie", Via: via}
		keys := map[string]bool{}
		for _, build := range []string{"one", "two"} {
			for _, mode := range []string{"__worker", "__relay"} {
				script := bootstrap(binary{id: store.Sum([]byte(build))}, len(relay.Hello()), mode)
				cmd, err := c.Exec(t.Context(), "gust-1", script)
				if err != nil {
					t.Fatal(err)
				}
				keys[c.linkKey(cmd)] = true
			}
		}
		if len(keys) != 4 {
			t.Fatalf("builds share a kept session via %q", via)
		}
	}
}
