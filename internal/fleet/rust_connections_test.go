package fleet

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"gust/internal/rustcompile"
	"gust/internal/store"
	"gust/internal/worker"
)

func fixtureRustPool(t *testing.T, fixture *Pool, links *RustLinks, id string) *Pool {
	t.Helper()
	p := NewRust(fixture.ctx, fixture.config, fixture.s, rustcompile.Tool{ID: id}, NewLocalSlots(1), links)
	p.binary = fixture.binary
	t.Cleanup(p.Close)
	return p
}

func holdRustStream(t *testing.T, p *Pool) *slot {
	t.Helper()
	s, err := p.take(nil)
	if err == nil {
		err = p.connect(p.ctx, s)
	}
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestRustEightConcurrentWorkers(t *testing.T) {
	names := []string{"gust-1", "gust-2", "gust-3", "gust-4", "gust-5", "gust-6", "gust-7", "gust-8"}
	fixture := fakePool(t, names...)
	fixture.config.WorkerSlots = 1
	var links RustLinks
	t.Cleanup(links.Close)
	p := fixtureRustPool(t, fixture, &links, store.Sum(nil))
	var held []*slot
	for range names {
		held = append(held, holdRustStream(t, p))
	}
	contacts(t, names...)
	p.mu.Lock()
	active := p.active
	extra := p.reserve(nil, preference{first: -1}, nil, false)
	p.mu.Unlock()
	if active != len(names) || extra != nil {
		t.Fatalf("expected eight busy single-slot workers, got %d active, extra=%v", active, extra)
	}
	for _, s := range held {
		p.release(s, nil, nil, nil)
	}
}

func TestRustSortieConnectionsGrowAndReuse(t *testing.T) {
	for _, via := range []bool{false, true} {
		name := "direct"
		if via {
			name = "gateway"
		}
		t.Run(name, func(t *testing.T) {
			fixture := fakePool(t, "gust-multi")
			fixture.config.WorkerSlots = 6
			if via {
				behindGateway(t, fixture)
			}
			var links RustLinks
			t.Cleanup(links.Close)
			p := fixtureRustPool(t, fixture, &links, store.Sum(nil))
			other := fixtureRustPool(t, fixture, &links, store.Sum([]byte("another compiler")))
			for _, pool := range []*Pool{p, p, other, p} {
				if _, _, err := pool.Compile(fixturePlan()); !errors.Is(err, worker.ErrAction) {
					t.Fatal(err)
				}
				contacts(t, "gust-multi")
			}
			var held []*slot
			names := slices.Repeat([]string{"gust-multi"}, rustSortieConnections)
			for n := 1; n <= p.config.WorkerSlots; n++ {
				held = append(held, holdRustStream(t, p))
				contacts(t, names[:min(n, len(names))]...)
			}
			p.mu.Lock()
			extra := p.reserve(nil, preference{first: -1}, nil, false)
			p.mu.Unlock()
			if extra != nil {
				t.Fatal("extra connections increased the worker's scheduler slots")
			}
			secondCompiler := holdRustStream(t, other)
			contacts(t, names...)
			other.release(secondCompiler, nil, nil, nil)
			for _, s := range held {
				p.release(s, nil, nil, nil)
			}
			if _, _, err := p.Compile(fixturePlan()); !errors.Is(err, worker.ErrAction) {
				t.Fatal(err)
			}
			contacts(t, names...)
			if via {
				logins(t, "relay")
			}
			other.Close()
			p.Close()
			links.Close()
			for _, m := range links.workers["gust-multi"].machines {
				if m.client.Err() == nil {
					t.Fatal("Sortie connection survived build close")
				}
			}
		})
	}
}

func TestRustSortieFailureRetriesOnlyItsJobs(t *testing.T) {
	fixture := fakePool(t, "gust-multi")
	fixture.config.WorkerSlots = 3
	dir, err := os.MkdirTemp("/tmp", "gust-rust-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	addr := filepath.Join(dir, "action.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: addr, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	deadline, _ := fixture.ctx.Deadline()
	if err := listener.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLEET_TEST_ACTION_SOCKET", addr)
	var links RustLinks
	t.Cleanup(links.Close)
	p := fixtureRustPool(t, fixture, &links, store.Sum(nil))
	failed, busy, backup := holdRustStream(t, p), holdRustStream(t, p), holdRustStream(t, p)
	p.release(backup, nil, nil, nil)

	result := make(chan error, 1)
	held := fixturePlan()
	held.Args = append(held.Args, "hold")
	go func() {
		_, err := p.runRemote(p.ctx, busy, nil, func(c *worker.Conn) (worker.Outcome, error) {
			return c.Submit(p.s, held)
		})
		result <- err
	}()
	gate, err := listener.AcceptUnix()
	if err != nil {
		t.Fatalf("other connection did not start a job: %v", err)
	}
	defer gate.Close()

	failed.link.t.cancel()
	<-failed.link.t.done
	var attempts []*worker.Conn
	_, err = p.runRemote(p.ctx, failed, nil, func(c *worker.Conn) (worker.Outcome, error) {
		attempts = append(attempts, c)
		return c.Submit(p.s, fixturePlan())
	})
	if !errors.Is(err, worker.ErrAction) || !slices.Equal(attempts, []*worker.Conn{failed.conn.conn, backup.conn.conn}) {
		t.Fatalf("failed action did not retry on the idle connection: %d attempts, %v", len(attempts), err)
	}
	if _, err := gate.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, worker.ErrAction) {
		t.Fatalf("the active job on the other connection failed: %v", err)
	}
	contacts(t, "gust-multi", "gust-multi", "gust-multi")
}

func TestRustSortieDeadWorkerIsContactedOnce(t *testing.T) {
	fixture := fakePool(t, "gust-down")
	var links RustLinks
	t.Cleanup(links.Close)
	p := fixtureRustPool(t, fixture, &links, store.Sum(nil))
	other := fixtureRustPool(t, fixture, &links, store.Sum([]byte("another compiler")))
	var jobs sync.WaitGroup
	failures := make([]error, 6)
	for i := range failures {
		pool := []*Pool{p, other}[i%2]
		jobs.Go(func() { _, _, failures[i] = pool.Compile(fixturePlan()) })
	}
	jobs.Wait()
	contacts(t, "gust-down")
	first := failures[0]
	for _, err := range failures {
		if err == nil || !strings.Contains(err.Error(), "fixture unavailable") || err.Error() != first.Error() {
			t.Fatalf("wanted the original connection error for each job, got %v", failures)
		}
	}
}

func TestRustSortieFailedExtraConnectionKeepsFirst(t *testing.T) {
	fixture := fakePool(t, "gust-multi")
	var links RustLinks
	t.Cleanup(links.Close)
	p := fixtureRustPool(t, fixture, &links, store.Sum(nil))
	first := holdRustStream(t, p)
	if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), "deny-sortie"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.Compile(fixturePlan()); err == nil || !strings.Contains(err.Error(), "fixture unavailable") {
		t.Fatalf("missing extra connection failure: %v", err)
	}
	p.release(first, nil, nil, nil)
	for range 3 {
		if _, _, err := p.Compile(fixturePlan()); !errors.Is(err, worker.ErrAction) {
			t.Fatalf("the first connection was not reused: %v", err)
		}
	}
	contacts(t, "gust-multi", "gust-multi")
}

func TestRustSortieLosingAllConnectionsClosesWorker(t *testing.T) {
	fixture := fakePool(t, "gust-multi")
	var links RustLinks
	t.Cleanup(links.Close)
	p := fixtureRustPool(t, fixture, &links, store.Sum(nil))
	other := fixtureRustPool(t, fixture, &links, store.Sum([]byte("another compiler")))
	first, last := holdRustStream(t, p), holdRustStream(t, p)
	drop := func(s *slot) error {
		t.Helper()
		s.link.t.cancel()
		<-s.link.t.done
		_, err := p.runRemote(p.ctx, s, nil, func(c *worker.Conn) (worker.Outcome, error) {
			return c.Submit(p.s, fixturePlan())
		})
		if err == nil || !strings.Contains(err.Error(), "connection retired") {
			t.Fatalf("missing connection loss: %v", err)
		}
		return err
	}
	drop(first)
	original := drop(last)
	for _, pool := range []*Pool{p, other, p, other} {
		if _, _, err := pool.Compile(fixturePlan()); err == nil || err.Error() != original.Error() {
			t.Fatalf("wanted the last connection error %q, got %v", original, err)
		}
	}
	contacts(t, "gust-multi", "gust-multi")
}

func TestRustBuildsReuseSessions(t *testing.T) {
	for _, via := range []bool{false, true} {
		fixture := keepPool(t, "gust-multi")
		fixture.config.WorkerSlots = 4
		want := []string{"gust-multi", "gust-multi", "gust-multi", "gust-multi"}
		if via {
			behindGateway(t, fixture)
		}
		build := func(streams int) {
			t.Helper()
			links := &RustLinks{}
			p := fixtureRustPool(t, fixture, links, store.Sum(nil))
			var held []*slot
			for range streams {
				held = append(held, holdRustStream(t, p))
			}
			for _, s := range held {
				p.release(s, nil, nil, nil)
			}
			p.Close()
			links.Close()
		}
		build(4)
		contacts(t, want...)
		// The next build finds one session again, or all of them on a gateway.
		build(1)
		contacts(t, want...)
		if via {
			build(4)
			contacts(t, want...)
		}
		// A Zig build uses the same session.
		p := next(t, fixture)
		compiles(t, p)
		p.Close()
		contacts(t, want...)
		if _, err := Disconnect(); err != nil {
			t.Fatal(err)
		}
	}
}
