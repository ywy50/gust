package fleet

import (
	"cmp"
	"container/list"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"gust/internal/cppcompile"
	"gust/internal/rustcompile"
	"gust/internal/store"
	"gust/internal/worker"
	"gust/internal/zig"
)

type slot struct {
	host   *host
	conn   *transport
	link   *machine // physical Sortie connection shared by Rust streams
	busy   bool
	failed error
}

type host struct {
	name      string
	order     int // position in the configuration
	slots     []*slot
	limit     int
	active    int
	blobs     map[string]struct{}
	openError error
	readError error         // a provider failure also prevents cache-only reads
	readGate  chan struct{} // one cache-only transfer at a time per physical machine
	reads     int           // queued or active transfers
	machine   machine
	in        *index // where the scheduler finds this machine, and its place there
	at        int
}

type Pool struct {
	// Unavailable reports a background connection failure.
	Unavailable func(name string, err error)

	ctx        context.Context
	config     Config
	interval   workerRange
	validate   func() error
	positions  map[string]int
	hello      worker.Hello
	s          *store.Store
	binary     func() (binary, error)
	auto       bool
	local      *limit
	patience   time.Duration                          // how long a worker may hold a job the client cannot race
	overrun    time.Duration                          // how many times the usual duration makes a worker overdue
	prepare    func(*worker.Conn, []store.File) error // makes a background stream ready for its first job
	spare      context.Context
	cancel     context.CancelFunc
	background sync.WaitGroup
	gateway    gateway
	rustLinks  *RustLinks

	mu                sync.Mutex
	hosts             []*host // machines used so far, in configured order
	discovery         resultRequests
	directoryRequests atomic.Int64
	directorySent     atomic.Int64
	directoryReceived atomic.Int64
	ready             index // machines with a connected stream to spare
	openable          index // machines that can open another stream
	waiting           list.List
	wanting           list.List
	active            int
	last              *slot

	usual          time.Duration // moving average of how long workers hold an action
	stopDials      bool          // a shared prerequisite failed during automatic dispatch
	gatewayQueue   int           // initial automatic Zig queue that can wait for the client
	gatewayTimer   bool          // one deadline for the entire build
	gatewayReady   chan struct{}
	gatewayPending int
}

func New(ctx context.Context, c Config, s *store.Store, t zig.Tool, id string) *Pool {
	p := newPool(ctx, c, s, worker.Hello{Protocol: worker.Protocol, Version: t.Version, ToolID: id})
	if p.auto && c.Via != "" {
		p.gatewayQueue = min(2, p.local.free)
	}
	return p
}

// WorkersRequested counts distinct workers reserved, even if opening was cancelled.
func (p *Pool) WorkersRequested() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.hosts) + len(p.discovery.sparse)
}

func NewRust(ctx context.Context, c Config, s *store.Store, t rustcompile.Tool, slots *LocalSlots, links *RustLinks) *Pool {
	p := nativePool(ctx, c, s, t.ID, "rustc", rustcompile.Version, slots, links)
	p.prepare = func(conn *worker.Conn, inputs []store.File) error {
		return conn.PrepareRust(s, t.ID, t.Bundle, inputs)
	}
	return p
}

func NewCPP(ctx context.Context, c Config, s *store.Store, t cppcompile.Bundle, slots *LocalSlots, links *RustLinks) *Pool {
	return newNative(ctx, c, s, t.Key(), "gcc", cppcompile.Version, t, t.Files, slots, links)
}

func newNative(ctx context.Context, c Config, s *store.Store, id, name, version string, tool any, files []store.File, slots *LocalSlots, links *RustLinks) *Pool {
	p := nativePool(ctx, c, s, id, name, version, slots, links)
	p.prepare = func(conn *worker.Conn, _ []store.File) error {
		return conn.PrepareNative(s, id, tool, files)
	}
	return p
}

func nativePool(ctx context.Context, c Config, s *store.Store, id, name, version string, slots *LocalSlots, links *RustLinks) *Pool {
	p := newPool(ctx, c, s, worker.Hello{Protocol: worker.Protocol, Version: version, ToolID: id, Compiler: name})
	p.local = &slots.limit
	// ponytail: fixed, use this build's own compile times if it proves too long or short.
	p.patience = time.Minute
	if c.provider() == sortieProvider {
		links.mu.Lock()
		links.config = c
		links.mu.Unlock()
		p.rustLinks = links
	}
	return p
}

func newPool(ctx context.Context, c Config, s *store.Store, hello worker.Hello) *Pool {
	c.Workers = slices.Clone(c.Workers)
	spare, cancel := context.WithCancel(ctx)
	p := &Pool{
		ctx: ctx, config: c, s: s, hello: hello,
		binary:      sync.OnceValues(loadBinary),
		Unavailable: func(string, error) {},
		auto:        cmp.Or(c.Route, defaultRoute) == "auto",
		local:       &limit{free: c.Slots()}, spare: spare, cancel: cancel, overrun: 2,
	}
	p.interval, _ = c.interval() // Invalid enrollment fails validation before opening.
	p.validate = sync.OnceValue(func() error {
		if p.hello.Compiler != "" {
			return p.config.Validate()
		}
		p.positions = make(map[string]int, len(p.config.Workers))
		return p.config.validateNames(p.positions)
	})
	return p
}

// Close follows the last Do and waits for background work to return its
// streams. Each machine it used stays open for the next build.
func (p *Pool) Close() {
	p.cancel()
	p.background.Wait()
	var wg sync.WaitGroup
	for _, h := range p.hosts {
		wg.Go(func() {
			for _, s := range h.slots {
				if s.conn != nil {
					s.conn.drop()
				}
			}
			h.machine.close(p.config, h.name)
		})
	}
	for _, h := range p.discovery.sparse {
		wg.Go(func() { h.machine.close(p.config, h.name) })
	}
	wg.Wait()
	p.gateway.close(p.config)
}

func (p *Pool) connect(ctx context.Context, s *slot) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.conn != nil {
		return nil
	}
	p.mu.Lock()
	openError := s.host.openError
	p.mu.Unlock()
	if openError != nil {
		return openError
	}
	start := time.Now()
	m := &s.host.machine
	var w *rustWorker
	if p.rustLinks != nil {
		w = p.rustLinks.worker(s.host.name)
		var err error
		m, err = w.take(ctx)
		if err != nil {
			if ctx.Err() == nil {
				p.mu.Lock()
				s.host.openError = err
				p.file(s.host)
				p.mu.Unlock()
			}
			return err
		}
		s.link = m
	}
	client, err := p.open(ctx, s.host, m)
	openErr := err
	if err == nil {
		s.conn, err = converse(ctx, client, s.host.name, p.hello)
	}
	if w != nil {
		err = w.opened(m, err)
	}
	if err == nil {
		s.conn.conn.ConnectTime = time.Since(start)
	} else if s.conn != nil {
		s.conn.drop()
		s.conn = nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err != nil && ctx.Err() == nil {
		if failedOpen(ctx, openErr) {
			s.host.readError = openErr
		}
		if w == nil || w.closedError() != nil {
			s.host.openError = err
		}
		p.file(s.host)
	} else if err == nil && s == s.host.slots[0] {
		limit := p.config.WorkerSlots
		if limit == 0 {
			// Leave room for transfers while the worker limits compiles.
			cpus := s.conn.conn.CPUs()
			limit = 1
			if cpus > math.MaxInt/2 {
				limit = math.MaxInt
			} else if cpus > 0 {
				limit = 2 * cpus
			}
		}
		s.host.limit = limit
		p.file(s.host)
		p.dispatch()
	}
	return err
}

// Check probes one connection per worker before a build and reports results in
// configuration order regardless of boot latency.
func (p *Pool) Check() []error {
	if p.interval.count > maxRangeListing {
		return []error{errors.New("select explicit names to check a large worker range")}
	}
	result := make([]error, p.workerCount())
	var wg sync.WaitGroup
	for i := range result {
		p.mu.Lock()
		if i == len(p.hosts) {
			p.host()
		}
		h := p.hosts[i]
		if len(h.slots) == 0 {
			h.slots = []*slot{{host: h}}
		}
		s := h.slots[0]
		if s.failed != nil {
			result[i] = s.failed
			p.mu.Unlock()
			continue
		}
		p.reserveSlot(h, s)
		p.mu.Unlock()
		wg.Go(func() {
			result[i] = p.connect(p.ctx, s)
			p.release(s, result[i], nil, nil)
		})
	}
	wg.Wait()
	return result
}

func uniqueInputs(inputs []store.File) []store.File {
	unique := make([]store.File, 0, len(inputs))
	seen := make(map[string]bool, len(inputs))
	for _, f := range inputs {
		if !seen[f.Hash] {
			seen[f.Hash] = true
			unique = append(unique, f)
		}
	}
	return unique
}

// runRemote may retry on an already-open idle stream. It never queues or
// opens a new stream for the retry.
func (p *Pool) runRemote(ctx context.Context, s *slot, inputs []store.File, submit func(*worker.Conn) (worker.Outcome, error)) (Done, error) {
	out, err := p.submit(ctx, s, inputs, submit)
	if err != nil && !errors.Is(err, worker.ErrAction) && ctx.Err() == nil {
		p.mu.Lock()
		next := p.reserve(inputs, s.host, true)
		if next == nil && p.rustLinks != nil {
			if idle := s.host.idle(); idle != nil && idle.conn != nil {
				next = p.reserveSlot(s.host, idle)
			}
		}
		p.mu.Unlock()
		if next != nil {
			s = next
			out, err = p.submit(ctx, s, inputs, submit)
		}
	}
	return Done{Outcome: out, Worker: s.host.name}, err
}

func (p *Pool) submit(ctx context.Context, s *slot, inputs []store.File, submit func(*worker.Conn) (worker.Outcome, error)) (worker.Outcome, error) {
	start := time.Now()
	var zero worker.Outcome
	var failed error
	var verified, outputs []store.File
	defer func() { p.release(s, failed, verified, outputs) }()
	if err := p.connect(ctx, s); err != nil {
		if s.conn == nil && ctx.Err() == nil {
			failed = err
		}
		return zero, err
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	// Inputs this build has not seen on the worker travel with the request.
	p.mu.Lock()
	offer := make([]store.File, 0, len(inputs))
	for _, f := range inputs {
		if _, known := s.host.blobs[f.Hash]; !known {
			offer = append(offer, f)
		}
	}
	p.mu.Unlock()
	s.conn.conn.Offer(offer)
	timeout := 20 * time.Minute
	if p.hello.Compiler != "" {
		for _, f := range inputs {
			timeout += time.Duration(f.Size/(512<<10)) * time.Second
		}
	}
	timer := time.AfterFunc(timeout, s.conn.cancel)
	stop := context.AfterFunc(ctx, s.conn.cancel)
	out, err := submit(s.conn.conn)
	if !timer.Stop() && (err == nil || errors.Is(err, worker.ErrAction)) {
		err = context.DeadlineExceeded
	}
	if !stop() && (err == nil || errors.Is(err, worker.ErrAction)) {
		err = context.Cause(ctx)
	}
	if errors.Is(err, worker.ErrAction) {
		return zero, err
	}
	if err != nil {
		failed = p.retire(s, err)
		return zero, failed
	}
	if !out.Cached {
		verified = inputs
	}
	outputs = out.Result.Files
	p.heldFor(time.Since(start))
	return out, nil
}

// retire closes a stream after an error that leaves it unusable.
func (p *Pool) retire(s *slot, err error) error {
	s.conn.cancel()
	s.conn.close()
	err = fmt.Errorf("connection retired: %w", s.conn.detail(err))
	if s.link != nil && s.link.connectionError() != nil {
		err = p.rustLinks.worker(s.host.name).lost(err)
	}
	s.conn.closeLog()
	return err
}
