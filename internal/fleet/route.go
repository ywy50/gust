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

// zigJobsPerSlot is how many jobs Zig may start for each client slot. Zig hands
// out work in waves, so workers need more jobs waiting than there are slots.
const zigJobsPerSlot = 4

// ZigJobs is the automatic job limit of a Zig build with workers. Jobs beyond
// the client's slots wait in the pool.
func (c Config) ZigJobs(limit uint64) uint64 {
	jobs := c.BuildCapacity(limit)
	if c.WorkerSlots == 0 && jobs > uint64(c.Slots()) {
		jobs = max(jobs, min(limit, zigJobsPerSlot*uint64(c.Slots())))
	}
	return jobs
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

// Done describes a finished action (empty Worker = local; Overtook = overtaken worker).
type Done struct {
	worker.Outcome
	Worker, Overtook string
	Discovered       bool
	Raced            bool           // an idle client slot also compiled the worker's action
	RaceAfter        time.Duration  // the worker's head start over that second copy
	Lost             <-chan Attempt // receives the worker's attempt after the client finished first
	Ready            int            // actions already waiting for a slot when this one arrived
	Lookup           time.Duration  // directory search before scheduling
}

// Attempt is a worker's work on an action that the client finished first.
type Attempt struct {
	Done
	Held time.Duration // from the worker getting the action to the end of its attempt
	Err  error
}

// Do schedules an action locally or remotely, racing idle local slots against
// slow remote jobs and invoking retry before local fallback on worker failure.
func (p *Pool) Do(plan zig.Plan, local func(context.Context) (store.Result, error), retry func(worker string, err error)) (Done, error) {
	return p.do(plan.Files, func(c *worker.Conn) (worker.Outcome, error) {
		return c.Submit(p.s, plan)
	}, local, retry)
}

// DoRust schedules a Rust action; because local Cargo writes outputs in place
// (preventing racing), idle clients overtake only after a worker hold delay.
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
		done, err := p.compile(p.ctx, local)
		done.Schedule = scheduled
		return done, err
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
	assigned := time.Now()
	remote := make(chan reply, 1)
	p.background.Go(func() {
		done, err := p.runRemote(p.spare, w, inputs, submit)
		done.Schedule = scheduled
		remote <- reply{done, err}
	})
	var idle chan struct{}
	var late <-chan time.Time
	if wait := p.overdue(); p.auto && wait > 0 {
		late = time.After(wait)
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
	if p.patience > 0 {
		done, err := p.compile(p.ctx, local)
		done.Overtook, done.Raced, done.Schedule = w.host.name, true, scheduled
		return done, err
	}

	raceAfter := time.Since(assigned)
	ctx, cancel := context.WithCancel(p.ctx)
	defer cancel()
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
			r.Raced, r.RaceAfter = true, raceAfter
			return r.Done, nil
		}
		if p.ctx.Err() == nil {
			retry(r.Worker, r.err)
		}
		l := <-here
		return l.Done, l.err
	case l := <-here:
		l.Overtook, l.Raced, l.RaceAfter, l.Schedule = w.host.name, true, raceAfter, scheduled
		lost := make(chan Attempt, 1)
		l.Lost = lost
		p.background.Go(func() {
			r := <-remote
			lost <- Attempt{r.Done, time.Since(assigned), r.err}
		})
		return l.Done, l.err
	}
}

// overdue is how long a worker may hold an action before an idle client slot
// repeats it. Zero repeats it at once, until this build knows its workers.
func (p *Pool) overdue() time.Duration {
	if p.patience > 0 {
		return p.patience
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.overrun * p.usual
}

// heldFor keeps a moving average of how long workers hold an action. Call it
// before the worker takes its next one.
func (p *Pool) heldFor(d time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.usual == 0 {
		p.usual = d
	}
	p.usual += (d - p.usual) / 8
}

// LocalSlot waits for a client compiler slot. The caller releases it once.
func (p *Pool) LocalSlot(ctx context.Context) (release func(), err error) {
	ready := p.local.request(false)
	select {
	case <-ready:
		return p.local.release, nil
	case <-ctx.Done():
		p.local.withdraw(ready)
		return nil, ctx.Err()
	}
}

// Local waits for a local slot and compiles there.
func (p *Pool) Local(local func(context.Context) (store.Result, error)) (Done, error) {
	return p.local.run(p.ctx, local)
}

func (l *limit) run(ctx context.Context, local func(context.Context) (store.Result, error)) (Done, error) {
	ready := l.request(false)
	select {
	case <-ready:
		defer l.release()
		return timed(ctx, local)
	case <-ctx.Done():
		l.withdraw(ready)
		return Done{}, ctx.Err()
	}
}

// compile uses and then frees the local slot its caller owns.
func (p *Pool) compile(ctx context.Context, local func(context.Context) (store.Result, error)) (Done, error) {
	defer p.local.release()
	return timed(ctx, local)
}

func timed(ctx context.Context, local func(context.Context) (store.Result, error)) (Done, error) {
	start := time.Now()
	result, err := local(ctx)
	return Done{Outcome: worker.Outcome{Result: result, Compile: time.Since(start)}}, err
}

// backlog counts actions waiting for any compiler slot.
func (p *Pool) backlog() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.waiting.Len() + p.gatewayPending
}
