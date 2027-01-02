package fleet

import (
	"bufio"
	"context"
	"errors"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"gust/internal/cppcompile"
	"gust/internal/rustcompile"
	"gust/internal/store"
	"gust/internal/worker"
	"gust/internal/zig"
)

const (
	defaultRoute = "auto"
	MaxLocalJobs = 1024
	// Keeps high-CPU / low-RAM clients from swapping.
	compilerMemory = 1 << 30
)

// ErrLocal says that a local slot was available before any worker.
var ErrLocal = errors.New("compile on the client")

// Slots returns local compiler concurrency (1/CPU matches Zig's default).
func (c Config) Slots() int {
	if c.LocalJobs > 0 {
		return c.LocalJobs
	}
	n := runtime.GOMAXPROCS(0)
	if free := freeMemory(); free >= 0 {
		n = min(n, int(free/compilerMemory))
	}
	return max(1, n)
}

// BuildCapacity estimates available graph jobs before workers have connected.
// The caller supplies the largest job count accepted by its build driver.
func (c Config) BuildCapacity(limit uint64) uint64 {
	local := min(limit, uint64(c.Slots()))
	workers := uint64(len(c.Workers))
	if r, _ := c.interval(); r.count > 0 && r.count <= maxRangeListing {
		workers += uint64(r.count - 1)
	}
	perWorker := uint64(max(1, c.WorkerSlots))
	if workers > 0 && perWorker > (limit-local)/workers {
		return limit
	}
	return local + workers*perWorker
}

// freeMemory returns -1 where the kernel does not report it.
func freeMemory() int64 {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return -1
	}
	defer f.Close()
	for lines := bufio.NewScanner(f); lines.Scan(); {
		if value, ok := strings.CutPrefix(lines.Text(), "MemAvailable:"); ok {
			kb, err := strconv.ParseInt(strings.TrimSpace(strings.TrimSuffix(value, "kB")), 10, 64)
			if err != nil {
				return -1
			}
			return kb << 10
		}
	}
	return -1
}

// limit allocates local slots, starving idle overtakes behind queued first attempts.
type limit struct {
	mu          sync.Mutex
	free        int
	first, idle []chan struct{}
}

// LocalSlots shares local capacity with Cargo's own uncached/local compiles.
type LocalSlots struct{ limit }

func NewLocalSlots(jobs int) *LocalSlots {
	return &LocalSlots{limit: limit{free: jobs}}
}

func (s *LocalSlots) Run(ctx context.Context, local func(context.Context) (store.Result, error)) (Done, error) {
	return s.limit.run(ctx, local)
}

// request returns a channel that is closed once the caller owns a slot.
func (l *limit) request(idle bool) chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	ready := make(chan struct{})
	switch {
	case l.free > 0:
		l.free--
		close(ready)
	case idle:
		l.idle = append(l.idle, ready)
	default:
		l.first = append(l.first, ready)
	}
	return ready
}

func (l *limit) release() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, queue := range []*[]chan struct{}{&l.first, &l.idle} {
		if len(*queue) > 0 {
			close((*queue)[0])
			*queue = (*queue)[1:]
			return
		}
	}
	l.free++
}

// withdraw ends a request, whether or not it already received its slot.
func (l *limit) withdraw(ready chan struct{}) {
	l.mu.Lock()
	for _, queue := range []*[]chan struct{}{&l.first, &l.idle} {
		if i := slices.Index(*queue, ready); i >= 0 {
			*queue = slices.Delete(*queue, i, i+1)
			l.mu.Unlock()
			return
		}
	}
	l.mu.Unlock()
	l.release()
}

// Done describes a finished action (empty Worker = local; Overtook = overtaken
// worker; Repeated = the client raced a worker, whoever won).
type Done struct {
	worker.Outcome
	Worker, Overtook string
	Discovered       bool
	Repeated         bool
}

// Do schedules an action locally or remotely, racing idle local slots against
// slow remote jobs and invoking retry before local fallback on worker failure.
func (p *Pool) Do(plan zig.Plan, local func(context.Context) (store.Result, error), retry func(worker string, err error)) (Done, error) {
	return p.do(plan.Files, func(c *worker.Conn) (worker.Outcome, error) {
		return c.Submit(p.s, plan)
	}, local, retry)
}

// DoRust schedules a Rust action. An idle client repeats it only after a worker
// has held it for a while.
func (p *Pool) DoRust(action rustcompile.Action, local func(context.Context) (store.Result, error), retry func(worker string, err error)) (Done, error) {
	return p.do(action.Files, func(c *worker.Conn) (worker.Outcome, error) {
		return c.SubmitRust(p.s, action)
	}, local, retry)
}

func (p *Pool) DoCPP(t cppcompile.Bundle, command cppcompile.Invocation, action cppcompile.Action, local func(context.Context) (store.Result, error), retry func(string, error)) (Done, error) {
	return p.do(action.Files, func(c *worker.Conn) (worker.Outcome, error) {
		return c.SubmitCPP(p.s, t, command, action)
	}, local, retry)
}

func (p *Pool) do(files []store.File, submit func(*worker.Conn) (worker.Outcome, error), local func(context.Context) (store.Result, error), retry func(worker string, err error)) (Done, error) {
	if p.config.Route == "local" {
		return p.Local(local)
	}
	inputs := uniqueInputs(files)
	queued := time.Now()
	w, err := p.take(inputs)
	scheduled := time.Since(queued)
	if errors.Is(err, ErrLocal) {
		return p.compile(p.ctx, local)
	}
	if cancelled := p.ctx.Err(); cancelled != nil {
		if err == nil { // Only a successful take owns a worker slot.
			p.release(w, nil, nil, nil)
		}
		return Done{}, cancelled
	}
	if err != nil {
		if w != nil {
			retry(w.host.name, err)
		}
		return p.Local(local)
	}

	type reply struct {
		Done
		err error
	}
	remote := make(chan reply, 1)
	p.background.Go(func() {
		done, err := p.runRemote(p.spare, w, inputs, submit)
		done.Schedule = scheduled
		remote <- reply{done, err}
	})
	var idle chan struct{}
	var late <-chan time.Time
	if p.auto && p.patience > 0 {
		late = time.After(p.patience)
	} else if p.auto {
		idle = p.local.request(true)
	}
	for waiting := true; waiting; {
		select {
		case r := <-remote:
			if idle != nil {
				p.local.withdraw(idle)
			}
			if r.err == nil {
				return r.Done, nil
			}
			if p.ctx.Err() != nil {
				return Done{}, p.ctx.Err()
			}
			retry(r.Worker, r.err)
			return p.Local(local)
		case <-late:
			idle = p.local.request(true)
		case <-idle:
			waiting = false
		}
	}
	ctx, cancel := context.WithCancel(p.ctx)
	defer cancel()
	if p.patience > 0 {
		ctx = Race(ctx, w.host.name)
	}
	here := make(chan reply, 1)
	go func() {
		d, err := p.compile(ctx, local)
		here <- reply{d, err}
	}()
	select {
	case r := <-remote:
		if r.err == nil {
			cancel()
			<-here // Its compiler must not write beside the restored output.
			r.Repeated = true
			return r.Done, nil
		}
		if p.ctx.Err() == nil {
			retry(r.Worker, r.err)
		}
		l := <-here
		if errors.Is(l.err, ErrNoRace) {
			return p.Local(local)
		}
		l.Repeated = true
		return l.Done, l.err
	case l := <-here:
		if errors.Is(l.err, ErrNoRace) {
			return p.local.run(context.WithValue(p.ctx, overtaken{}, w.host.name), local)
		}
		l.Repeated = true
		if l.err != nil && p.patience > 0 && p.ctx.Err() == nil {
			// A compile error is a result. This compiler did not get to one.
			r := <-remote
			if r.err == nil {
				r.Repeated = true
				return r.Done, nil
			}
			retry(r.Worker, r.err)
			return l.Done, l.err
		}
		l.Overtook = w.host.name
		return l.Done, l.err
	}
}

type (
	racing    struct{}
	overtaken struct{}
)

// Overtaken names the worker whose result a local compile replaces, or "".
func Overtaken(ctx context.Context) string {
	name, _ := ctx.Value(overtaken{}).(string)
	return name
}

// Race marks a local compile whose job a worker still holds.
func Race(ctx context.Context, worker string) context.Context {
	return context.WithValue(context.WithValue(ctx, overtaken{}, worker), racing{}, true)
}

// Racing reports whether a worker still holds the job of this local compile.
// Ending the context must then end the compiler, and its messages must wait.
func Racing(ctx context.Context) bool { return ctx.Value(racing{}) != nil }

// ErrNoRace is returned at once by a local compile that cannot race. It then
// runs normally, and its result counts.
var ErrNoRace = errors.New("this compiler cannot race a worker")

// Local waits for a local slot and compiles there.
func (p *Pool) Local(local func(context.Context) (store.Result, error)) (Done, error) {
	return p.local.run(p.ctx, local)
}

func (l *limit) run(ctx context.Context, local func(context.Context) (store.Result, error)) (Done, error) {
	ready := l.request(false)
	select {
	case <-ready:
		defer l.release()
		result, err := local(ctx)
		return Done{Outcome: worker.Outcome{Result: result}}, err
	case <-ctx.Done():
		l.withdraw(ready)
		return Done{}, ctx.Err()
	}
}

// compile uses and then frees the local slot its caller owns.
func (p *Pool) compile(ctx context.Context, local func(context.Context) (store.Result, error)) (Done, error) {
	defer p.local.release()
	result, err := local(ctx)
	return Done{Outcome: worker.Outcome{Result: result}}, err
}
