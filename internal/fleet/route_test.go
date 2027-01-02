package fleet

import (
	"context"
	"errors"
	"io"
	"math"
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"gust/internal/cppcompile"
	"gust/internal/rustcompile"
	"gust/internal/store"
	"gust/internal/worker"
	"gust/internal/zig"
)

func TestNativeSetupRejectsLostStream(t *testing.T) {
	cfg := Config{Workers: []string{"gust-lost"}}
	slots := NewLocalSlots(1)
	for _, p := range []*Pool{
		NewRust(t.Context(), cfg, nil, rustcompile.Tool{ID: store.Sum(nil)}, slots, &RustLinks{}),
		NewCPP(t.Context(), cfg, nil, cppcompile.Bundle{}, slots, &RustLinks{}),
	} {
		conn := worker.NewConn(strings.NewReader(""), io.Discard)
		if err := p.prepare(conn, nil); !errors.Is(err, io.EOF) {
			t.Errorf("lost %s stream at setup: %v", p.hello.Compiler, err)
		}
		p.Close()
	}
}

// autoPool is a pool on the automatic route with a fixed local limit.
func autoPool(t *testing.T, jobs int, names ...string) *Pool {
	t.Helper()
	base := fakePool(t, names...)
	c := base.config
	c.Route, c.LocalJobs = "auto", jobs
	p := New(base.ctx, c, base.s, zig.Tool{Version: base.hello.Version}, base.hello.ToolID)
	p.binary = base.binary
	t.Cleanup(p.Close)
	return p
}

func TestFreeLocalSlotOpensNoSession(t *testing.T) {
	p := autoPool(t, 1, "gust-1", "gust-2")
	for range 5 {
		if _, _, err := p.Compile(fixturePlan()); !errors.Is(err, ErrLocal) {
			t.Fatal("a free client sent work away", err)
		}
		p.local.release()
	}
	contacts(t)
}

func TestOverflowUsesEverySlot(t *testing.T) {
	p := autoPool(t, 2, "gust-1", "gust-2", "gust-3", "gust-4")
	type place struct {
		w   *slot
		err error
	}
	got := make(chan place, 8)
	for range 8 {
		go func() { w, err := p.take(nil); got <- place{w, err} }()
	}
	local, workers := 0, map[*slot]bool{}
	for range 6 {
		switch g := <-got; {
		case errors.Is(g.err, ErrLocal):
			local++
		case g.err != nil || workers[g.w]:
			t.Fatal("invalid or shared worker slot", g.err)
		default:
			workers[g.w] = true
		}
	}
	if local != 2 || len(workers) != 4 {
		t.Fatalf("used %d local slots and %d workers", local, len(workers))
	}
	select {
	case <-got:
		t.Fatal("a slot ran two compilers")
	case <-time.After(20 * time.Millisecond):
	}
	// The remaining two finish as soon as any slot is free again.
	p.local.release()
	<-got
	for w := range workers {
		p.release(w, nil, nil, nil)
		break
	}
	<-got
}

func TestSlowWorkerDelaysNothing(t *testing.T) {
	p := autoPool(t, 1, "gust-slow")
	start := time.Now()
	if _, err := p.take(nil); !errors.Is(err, ErrLocal) {
		t.Fatal(err)
	}
	time.AfterFunc(50*time.Millisecond, p.local.release)
	if _, err := p.take(nil); !errors.Is(err, ErrLocal) {
		t.Fatal(err)
	}
	p.Close()
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("a connection that never opened held the build for %s", d)
	}
}

func TestLosingBackgroundOpenReleasesReservation(t *testing.T) {
	p := autoPool(t, 1, "gust-slow")
	started := make(chan struct{})
	load := p.binary
	p.binary = func() (binary, error) {
		close(started)
		return load()
	}
	if _, err := p.take(nil); !errors.Is(err, ErrLocal) {
		t.Fatal(err)
	}
	next := make(chan error, 1)
	go func() { _, err := p.take(nil); next <- err }()
	select {
	case <-started:
	case <-p.ctx.Done():
		t.Fatal("background stream never reserved a slot")
	}
	p.local.release()
	if err := <-next; !errors.Is(err, ErrLocal) {
		t.Fatal(err)
	}
	p.local.release()
	p.Close()
	h := p.hosts[0]
	if h.active != 0 || h.slots[0].busy {
		t.Fatalf("background open left a reserved stream: active=%d busy=%v", h.active, h.slots[0].busy)
	}
}

func TestRandomFailuresCompleteOnce(t *testing.T) {
	const limit = 3
	p := autoPool(t, limit, "gust-ok", "gust-drop", "gust-down", "gust-2")
	var down atomic.Int32
	p.Unavailable = func(name string, err error) {
		if name != "gust-down" || err == nil {
			t.Errorf("reported %s: %v", name, err)
		}
		down.Add(1)
	}
	random := rand.New(rand.NewPCG(1, 2))
	var running, local atomic.Int32
	var wg sync.WaitGroup
	var retries atomic.Int32
	for range 100 {
		work := time.Duration(random.IntN(4)) * time.Millisecond
		wg.Go(func() {
			finished := 0
			done, err := p.Do(fixturePlan(), func(ctx context.Context) (store.Result, error) {
				if n := running.Add(1); n > limit {
					t.Errorf("%d compilers exceed the local limit", n)
				}
				defer running.Add(-1)
				finished++
				time.Sleep(work)
				return store.Result{Reply: []byte("here")}, nil
			}, func(name string, err error) {
				// The stand-in worker rejects each action it receives.
				if name == "" || err == nil {
					t.Error("incomplete retry")
				}
				retries.Add(1)
			})
			if err != nil || finished != 1 || string(done.Result.Reply) != "here" || done.Worker != "" {
				t.Errorf("finished %d times, %+v, %v", finished, done, err)
			}
			local.Add(1)
		})
	}
	wg.Wait()
	if local.Load() != 100 || down.Load() > 1 {
		t.Fatalf("%d actions, %d unavailable", local.Load(), down.Load())
	}
	if p.local.free != limit || len(p.local.first)+len(p.local.idle) != 0 {
		t.Fatalf("local slots were lost: %+v", p.local)
	}
	t.Logf("%d actions reached a worker first", retries.Load())
}

// A worker that never answers costs nothing once the client is idle.
func TestIdleClientOvertakesWorker(t *testing.T) {
	p := autoPool(t, 1, "gust-stuck")
	if _, err := p.take(nil); !errors.Is(err, ErrLocal) {
		t.Fatal(err)
	}
	type reply struct {
		done Done
		err  error
	}
	got := make(chan reply, 1)
	go func() {
		done, err := p.Do(fixturePlan(), func(context.Context) (store.Result, error) {
			return store.Result{Reply: []byte("here")}, nil
		}, func(string, error) { t.Error("an overtaken worker is not a failure") })
		got <- reply{done, err}
	}()
	// Free the client only after the worker holds the action.
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		p.local.mu.Lock()
		waiting := len(p.local.idle)
		p.local.mu.Unlock()
		if waiting == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the worker never received the action")
		}
	}
	p.local.release()
	r := <-got
	if r.err != nil || r.done.Overtook != "gust-stuck" || r.done.Worker != "" || string(r.done.Result.Reply) != "here" {
		t.Fatalf("%+v %v", r.done, r.err)
	}
	start := time.Now()
	p.Close()
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("closing waited %s for an overtaken worker", d)
	}
	h := p.hosts[0]
	if h.active != 0 || h.slots[0].busy || h.slots[0].failed == nil {
		t.Fatalf("cancelled worker still owns the stream: active=%d busy=%v failure=%v", h.active, h.slots[0].busy, h.slots[0].failed)
	}
}

// Cargo's own process becomes the local compiler, so its result always counts.
func TestIdleClientTakesOverRustAction(t *testing.T) {
	base := autoPool(t, 1, "gust-multi")
	c := base.config
	c.Route = ""
	slots := NewLocalSlots(1)
	p := NewRust(base.ctx, c, base.s, rustcompile.Tool{ID: base.hello.ToolID}, slots, &RustLinks{})
	p.binary, p.patience = base.binary, time.Millisecond
	var prepared atomic.Int32
	p.prepare = func(*worker.Conn, []store.File) error { prepared.Add(1); return nil }
	defer p.Close()
	if _, err := p.take(nil); !errors.Is(err, ErrLocal) {
		t.Fatal("the default route sent work away from a free client:", err)
	}
	got, finish := make(chan Done, 1), make(chan struct{})
	go func() {
		done, err := p.do(nil, func(*worker.Conn) (worker.Outcome, error) {
			if prepared.Load() != 1 {
				t.Error("a job reached a worker without the compiler")
			}
			<-finish
			return worker.Outcome{}, nil
		}, func(context.Context) (store.Result, error) {
			return store.Result{Reply: []byte("here")}, nil
		}, func(string, error) { t.Error("an overtaken worker is not a failure") })
		if err != nil {
			t.Error(err)
		}
		got <- done
	}()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		slots.mu.Lock()
		waiting := len(slots.idle)
		slots.mu.Unlock()
		if waiting == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the worker never received the action")
		}
	}
	slots.release()
	defer close(finish)
	if d := <-got; d.Overtook != "gust-multi" || d.Worker != "" || string(d.Result.Reply) != "here" {
		t.Fatalf("%+v", d)
	}
	if ready := slots.request(false); len(slots.first) != 0 {
		t.Fatal("the local slot was not returned", ready)
	}
}

// A worker that cannot take the compiler never holds a job.
func TestUnpreparedRustWorkerGetsNoJob(t *testing.T) {
	base := autoPool(t, 1, "gust-multi")
	c := base.config
	c.Route = ""
	slots := NewLocalSlots(1)
	p := NewRust(base.ctx, c, base.s, rustcompile.Tool{ID: base.hello.ToolID}, slots, &RustLinks{})
	p.binary = base.binary
	p.prepare = func(*worker.Conn, []store.File) error { return errors.New("no room for the compiler") }
	down := make(chan error, 1)
	p.Unavailable = func(_ string, err error) { down <- err }
	defer p.Close()
	if _, err := p.take(nil); !errors.Is(err, ErrLocal) {
		t.Fatal(err)
	}
	next := make(chan error, 1)
	go func() { _, err := p.take(nil); next <- err }()
	if err := <-down; !strings.Contains(err.Error(), "no room for the compiler") {
		t.Fatal(err)
	}
	slots.release()
	if err := <-next; !errors.Is(err, ErrLocal) {
		t.Fatal(err)
	}
}

func TestOvertakenWorkerReturnsHealthyStream(t *testing.T) {
	p := autoPool(t, 1, "gust-multi")
	// Unix socket names have a small limit even when the Go test work
	// directory is deep inside a checkout.
	dir, err := os.MkdirTemp("/tmp", "gust-overtake-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	address := filepath.Join(dir, "control.sock")
	control, err := net.ListenUnix("unix", &net.UnixAddr{Name: address, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer control.Close()
	deadline, _ := p.ctx.Deadline()
	if err := control.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLEET_TEST_ACTION_SOCKET", address)
	if _, err := p.take(nil); !errors.Is(err, ErrLocal) {
		t.Fatal(err)
	}
	plan := fixturePlan()
	plan.Args = append(plan.Args, "hold")
	type reply struct {
		done Done
		err  error
	}
	got := make(chan reply, 1)
	go func() {
		done, err := p.Do(plan, func(context.Context) (store.Result, error) {
			return store.Result{Reply: []byte("here")}, nil
		}, func(string, error) { t.Error("an overtaken worker is not a failure") })
		got <- reply{done, err}
	}()
	gate, err := control.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Close()
	if err := gate.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	p.local.release()
	select {
	case r := <-got:
		if r.err != nil || r.done.Overtook != "gust-multi" || r.done.Worker != "" || string(r.done.Result.Reply) != "here" {
			t.Fatalf("%+v %v", r.done, r.err)
		}
	case <-p.ctx.Done():
		t.Fatal("the client did not overtake the worker")
	}
	if _, err := gate.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
	settled := make(chan struct{})
	go func() {
		p.background.Wait()
		close(settled)
	}()
	select {
	case <-settled:
	case <-p.ctx.Done():
		t.Fatal("the overtaken worker never returned its stream")
	}
	h, s := p.hosts[0], p.hosts[0].slots[0]
	if h.active != 0 || s.busy || s.failed != nil {
		t.Fatalf("the overtaken stream did not return healthy: active=%d busy=%v failure=%v", h.active, s.busy, s.failed)
	}
	if _, err := p.take(nil); !errors.Is(err, ErrLocal) {
		t.Fatal(err)
	}
	defer p.local.release()
	if _, name, err := p.Compile(fixturePlan()); name != "gust-multi" || !errors.Is(err, worker.ErrAction) {
		t.Fatalf("the next action did not reuse the stream: %q %v", name, err)
	}
	contacts(t, "gust-multi")
}

func TestAutoOverflowUsesMultipleStreamsOnOneWorker(t *testing.T) {
	p := autoPool(t, 1, "gust-multi")
	if _, err := p.take(nil); !errors.Is(err, ErrLocal) {
		t.Fatal(err)
	}
	defer p.local.release()
	first, err := p.take(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.release(first, nil, nil, nil)
	second, err := p.take(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.release(second, nil, nil, nil)
	if first == second || first.host != second.host {
		t.Fatal("overflow did not use two streams to one worker")
	}
	contacts(t, "gust-multi")
}

func TestWaitingActionsGoBeforeCopies(t *testing.T) {
	l := &limit{free: 1}
	open := func(c chan struct{}) bool {
		select {
		case <-c:
			return true
		default:
			return false
		}
	}
	held, copied, first := l.request(false), l.request(true), l.request(false)
	if !open(held) || open(copied) || open(first) {
		t.Fatal("wrong initial grants")
	}
	l.release()
	if !open(first) || open(copied) {
		t.Fatal("a copy delayed a waiting action")
	}
	l.withdraw(first) // It already owned the slot, which moves on.
	if !open(copied) {
		t.Fatal("an idle slot stayed unused")
	}
	gone := l.request(false)
	l.withdraw(gone)
	l.release()
	if l.free != 1 || open(gone) {
		t.Fatalf("lost or duplicated a slot: %+v", l)
	}
}

func TestLostWorkersLeaveLocalSlots(t *testing.T) {
	p := autoPool(t, 1, "gust-down")
	lost := make(chan struct{})
	p.Unavailable = func(string, error) { close(lost) }
	if _, err := p.take(nil); !errors.Is(err, ErrLocal) {
		t.Fatal(err)
	}
	next := make(chan error, 1)
	go func() { _, err := p.take(nil); next <- err }()
	<-lost
	select {
	case err := <-next:
		t.Fatal("a lost worker released a waiting action", err)
	case <-time.After(20 * time.Millisecond):
	}
	p.local.release()
	if err := <-next; !errors.Is(err, ErrLocal) {
		t.Fatal(err)
	}
}

func TestCancelStopsWaiting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		p := New(ctx, Config{Route: "auto", LocalJobs: 1, Workers: []string{"gust-1"}}, nil, zig.Tool{}, "")
		p.host().openError = errors.New("test disables network") // Network I/O would leave the simulated clock.
		if _, err := p.take(nil); !errors.Is(err, ErrLocal) {
			t.Fatal(err)
		}
		done := make(chan error, 2)
		go func() { _, err := p.take(nil); done <- err }()
		go func() { _, err := p.Local(nil); done <- err }()
		synctest.Wait()
		cancel()
		for range 2 {
			if err := <-done; err == nil || errors.Is(err, ErrLocal) {
				t.Error("a cancelled action received a slot")
			}
		}
	})
}

func TestCancelAfterWorkerGrant(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		p := New(ctx, Config{Workers: []string{"gust-1"}, LocalJobs: 1}, nil, zig.Tool{}, "")
		<-p.local.request(false)
		held := p.reserveSlot(p.host(), nil)
		held.conn = &transport{in: &greetingSink{}, out: io.NopCloser(strings.NewReader("")), cancel: func() {}}
		done := make(chan error, 1)
		go func() {
			_, err := p.Do(zig.Plan{}, nil, nil)
			done <- err
		}()
		synctest.Wait()
		if p.waiting.Len() != 1 {
			t.Fatal("no queued job")
		}
		// Hold the local withdrawal until the worker grant and cancellation
		// have both arrived. The waiter must return its unused stream.
		p.local.mu.Lock()
		p.release(held, nil, nil, nil)
		cancel()
		p.local.mu.Unlock()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		p.local.release()
		p.Close()
		if held.busy || held.failed != nil || held.host.active != 0 || p.active != 0 || p.local.free != 1 {
			t.Fatalf("busy=%v failed=%v host=%d pool=%d local=%d", held.busy, held.failed, held.host.active, p.active, p.local.free)
		}
	})
}

func TestRouteSettings(t *testing.T) {
	isolatedConfig(t)
	t.Setenv("GUST_ROUTE", "auto")
	t.Setenv("GUST_LOCAL_JOBS", "3")
	if c, err := Load("", ""); err != nil || c.Route != "auto" || c.Slots() != 3 {
		t.Fatalf("%+v %v", c, err)
	}
	for _, v := range []string{"0", "-1", "many", "1025"} {
		t.Setenv("GUST_LOCAL_JOBS", v)
		if _, err := Load("", ""); err == nil {
			t.Errorf("accepted GUST_LOCAL_JOBS=%s", v)
		}
	}
	t.Setenv("GUST_LOCAL_JOBS", "")
	if c, err := Load("", ""); err != nil || c.Slots() < 1 || c.Slots() > runtime.GOMAXPROCS(0) {
		t.Fatalf("%+v %v", c, err)
	}
	t.Setenv("GUST_ROUTE", "fastest")
	if _, err := Load("", ""); err == nil {
		t.Error("accepted an unknown route")
	}
}

func TestZigJobs(t *testing.T) {
	for _, tt := range []struct {
		name           string
		workers        []string
		local, slots   int
		limit, expects uint64
	}{
		{"one worker", fleetOf(1), 32, 0, math.MaxUint32, 128},
		{"22 workers", fleetOf(22), 32, 0, math.MaxUint32, 128},
		{"a range above the listing limit", []string{"[gust-1..gust-300]"}, 32, 0, math.MaxUint32, 128},
		{"a small client keeps one job per worker", fleetOf(22), 4, 0, math.MaxUint32, 26},
		{"explicit worker slots", fleetOf(2), 4, 3, math.MaxUint32, 10},
		{"no workers", nil, 32, 0, math.MaxUint32, 32},
		{"the build tool's own limit", fleetOf(1), 32, 0, 100, 100},
	} {
		c := Config{Workers: tt.workers, LocalJobs: tt.local, WorkerSlots: tt.slots}
		if got := c.ZigJobs(tt.limit); got != tt.expects {
			t.Errorf("%s: %d jobs, want %d", tt.name, got, tt.expects)
		}
	}
}

// Once a build knows its workers, an idle client waits for twice their usual
// time. A worker on time keeps its job, and a stuck one cannot hold it.
func TestIdleClientWaitsForOverdueWorker(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPool(t.Context(), Config{Workers: fleetOf(1), LocalJobs: 1}, nil, worker.Hello{})
		p.stopDials = true
		h := p.host()
		h.slots = []*slot{{host: h, conn: &transport{cancel: func() {}, conn: &worker.Conn{}}}}
		p.file(h)
		run := func(remote time.Duration) (Done, time.Duration) {
			if _, err := p.take(nil); !errors.Is(err, ErrLocal) {
				t.Fatal(err)
			}
			start := time.Now()
			time.AfterFunc(time.Millisecond, p.local.release)
			done, err := p.do(nil, func(*worker.Conn) (worker.Outcome, error) {
				time.Sleep(remote)
				return worker.Outcome{}, nil
			}, func(ctx context.Context) (store.Result, error) {
				select {
				case <-time.After(3 * time.Second):
				case <-ctx.Done():
				}
				return store.Result{}, ctx.Err()
			}, func(string, error) { t.Error("unexpected retry") })
			if err != nil {
				t.Fatal(err)
			}
			return done, time.Since(start)
		}
		if done, _ := run(time.Second); !done.Raced || done.Worker == "" {
			t.Fatalf("the first job must be repeated at once: %+v", done)
		}
		if done, _ := run(1900 * time.Millisecond); done.Raced || done.Worker == "" {
			t.Fatalf("a worker on time was repeated: %+v", done)
		}
		usual := p.usual
		done, took := run(10 * time.Minute)
		if done.Overtook == "" || done.RaceAfter != 2*usual || took != 2*usual+3*time.Second {
			t.Fatalf("a stuck worker held the job for %v, usual %v: %+v", took, usual, done)
		}
		<-done.Lost
		p.background.Wait()
	})
}
