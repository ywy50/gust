package fleet

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gust/internal/relay"
	"gust/internal/store"
	"gust/internal/worker"
)

// A handshake holds this lock over I/O. Other requests can abandon
// their wait without cancelling the handshake that owns the connection.
type dialLock struct {
	once  sync.Once
	token chan struct{}
}

func (l *dialLock) acquire(ctx context.Context) error {
	l.once.Do(func() { l.token = make(chan struct{}, 1) })
	select {
	case l.token <- struct{}{}:
		if err := ctx.Err(); err != nil {
			l.Unlock()
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l *dialLock) Lock()   { _ = l.acquire(context.Background()) }
func (l *dialLock) Unlock() { <-l.token }

// gateway holds one shared SSH relay connection for all worker streams.
type gateway struct {
	mu        dialLock
	connected atomic.Bool
	t         *transport
	client    *relay.Client
	opened    int
	failed    error
}

// errLogin marks an SSH gateway auth/reachability failure (blocks all workers behind it).
var errLogin = errors.New("cannot log in to the gateway")

// Changing workers cannot repair a prerequisite common to the whole pool.
var errPoolSetup = errors.New("worker setup unavailable")

func sharedSetupFailure(err error) bool {
	return errors.Is(err, errPoolSetup) || errors.Is(err, errLogin)
}

// relay lazily opens the shared gateway connection (nil if direct; reconnects once on loss).
func (p *Pool) relay(ctx context.Context, bin binary) (*relay.Client, error) {
	if p.config.Via == "" {
		return nil, nil
	}
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(p.spare, cancel)
	defer func() { stop(); cancel() }()
	g := &p.gateway
	if p.rustLinks != nil {
		g = &p.rustLinks.gateway
	}
	if err := g.mu.acquire(ctx); err != nil {
		return nil, err
	}
	defer g.mu.Unlock()
	if err := p.spare.Err(); err != nil {
		return nil, err
	}
	if g.client != nil && g.client.Err() == nil {
		return g.client, nil
	}
	g.connected.Store(false)
	if sharedSetupFailure(g.failed) {
		return nil, g.failed
	}
	if g.failed != nil || g.opened == 2 {
		return nil, nil
	}
	if g.t != nil {
		g.t.drop()
		g.t, g.client = nil, nil
	}
	var err error
	g.t, g.client, err = p.config.openRelay(ctx, bin)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if p.spare.Err() != nil {
			return nil, p.spare.Err()
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		g.failed = err
		if sharedSetupFailure(err) {
			return nil, err
		}
		p.Unavailable("the relay", err)
		return nil, nil
	}
	g.opened++
	g.connected.Store(true)
	return g.client, nil
}

// close hands the connection to the keeper if the relay holds idle workers.
func (g *gateway) close(c Config) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.t == nil {
		return
	}
	if c.Idle > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if names, err := g.client.Detach(ctx, c.Idle); err == nil && len(names) > 0 && g.t.hand(names, c) {
			return
		}
	}
	g.t.drop()
}

func (c Config) openRelay(ctx context.Context, bin binary) (*transport, *relay.Client, error) {
	return c.dial(ctx, bin, func(ctx context.Context) (*exec.Cmd, error) {
		// The gateway's login shell may not be a POSIX shell.
		script := bootstrap(bin, len(relay.Hello()), "__relay")
		return ssh(ctx, c.Via, "sh -c "+quote(script)), nil
	})
}

// machine holds the connection to one worker process carrying all jobs on that host.
type machine struct {
	mu          dialLock
	t           *transport
	client      *relay.Client
	openError   error
	active      atomic.Int32
	connected   bool // guarded by rustWorker.mu
	unavailable bool // guarded by rustWorker.mu
}

const rustSortieConnections = 4

// RustLinks shares physical Sortie sessions across Cargo toolchain pools.
type RustLinks struct {
	mu      sync.Mutex
	workers map[string]*rustWorker
	gateway gateway
	config  Config
}

type rustWorker struct {
	mu        sync.Mutex
	machines  []*machine
	first     chan struct{} // open until the first connection's handshake finishes
	lastError error
	closed    error
}

func (r *RustLinks) worker(name string) *rustWorker {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.workers == nil {
		r.workers = make(map[string]*rustWorker)
	}
	w := r.workers[name]
	if w == nil {
		w = &rustWorker{}
		r.workers[name] = w
	}
	return w
}

func (w *rustWorker) take(ctx context.Context) (*machine, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		w.mu.Lock()
		first := w.first
		if first == nil {
			m, err := w.reserve()
			w.mu.Unlock()
			return m, err
		}
		w.mu.Unlock()
		select {
		case <-first:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// reserve and rememberFailure run under the worker mutex.
func (w *rustWorker) reserve() (*machine, error) {
	if w.closed != nil {
		return nil, w.closed
	}
	// A link can disappear while all its streams are idle.
	for _, m := range w.machines {
		if m.connected {
			if err := m.connectionError(); err != nil {
				w.rememberFailure(err)
				break
			}
		}
	}
	if w.closed != nil {
		return nil, w.closed
	}
	var best *machine
	var load int32
	for _, m := range w.machines {
		if m.unavailable {
			continue
		}
		if n := m.active.Load(); best == nil || n < load {
			best, load = m, n
		}
	}
	if (best == nil || load > 0) && len(w.machines) < rustSortieConnections {
		best = &machine{}
		if len(w.machines) == 0 {
			w.first = make(chan struct{})
		}
		w.machines = append(w.machines, best)
	}
	if best == nil {
		return nil, w.lastError
	}
	best.active.Add(1)
	return best, nil
}

func (w *rustWorker) opened(m *machine, err error) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.first != nil {
		close(w.first)
		w.first = nil
	}
	if w.closed != nil {
		return w.closed
	}
	if err == nil {
		m.connected = true
	} else {
		m.unavailable = true
		w.rememberFailure(err)
	}
	return err
}

func (w *rustWorker) lost(err error) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed != nil {
		return w.closed
	}
	w.rememberFailure(err)
	return err
}

func (w *rustWorker) rememberFailure(err error) {
	w.lastError = err
	live := false
	for _, m := range w.machines {
		if m.connected {
			if m.connectionError() != nil {
				m.connected, m.unavailable = false, true
			} else {
				live = true
			}
		}
	}
	if !live {
		w.closed = err
	}
}

func (w *rustWorker) closedError() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.closed
}

// Close (called after every pool) parks healthy sessions for reuse by Cargo or Zig
// (keeper holds one per host; relay holds all).
func (r *RustLinks) Close() {
	var closing sync.WaitGroup
	for name, w := range r.workers {
		for _, m := range w.machines {
			closing.Go(func() { m.close(r.config, name) })
		}
	}
	closing.Wait()
	r.gateway.close(r.config)
}

func (m *machine) connectionError() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.client != nil {
		if err := m.client.Err(); err != nil {
			return err
		}
		if m.t.done != nil {
			select {
			case <-m.t.done:
				return m.t.detail(io.EOF)
			default:
			}
		}
	}
	return nil
}

// open connects a machine on first use, through the relay if there is one.
func (p *Pool) open(ctx context.Context, h *host, m *machine) (*relay.Client, error) {
	d, err := p.destination(h)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errPoolSetup, err)
	}
	if err := m.mu.acquire(ctx); err != nil {
		return nil, err
	}
	defer m.mu.Unlock()
	if m.client != nil {
		return m.client, m.client.Err()
	}
	if m.openError != nil {
		return nil, m.openError
	}
	bin, err := p.binary()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errPoolSetup, err)
	}
	r, err := p.relay(ctx, bin)
	switch {
	case err != nil:
	case r != nil:
		m.t, m.client, err = d.through(ctx, r, bin)
	default:
		m.t, m.client, err = p.config.dial(ctx, bin, func(ctx context.Context) (*exec.Cmd, error) {
			return d.exec(ctx, bootstrap(bin, len(relay.Hello()), "__worker"))
		})
	}
	if p.rustLinks != nil || failedOpen(ctx, err) {
		m.openError = err
	}
	return m.client, err
}

// A short discovery budget can expire while a normal compilation would
// still connect. Remember provider failures, never a caller's deadline.
func failedOpen(ctx context.Context, err error) bool {
	return err != nil && ctx.Err() == nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
}

// close leaves a healthy machine open for the next build.
func (m *machine) close(c Config, name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.client == nil {
		return
	}
	if c.Idle > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if _, err := m.client.Detach(ctx, c.Idle); err == nil {
			if m.t.stream != nil && m.t.stream.Keep() == nil {
				return
			}
			if m.t.stream == nil && m.t.hand([]string{name}, c) {
				return
			}
		}
	}
	m.t.drop()
}

// converse opens one job slot on a connected worker (verifies toolchain per slot).
func converse(ctx context.Context, m *relay.Client, name string, h worker.Hello) (*transport, error) {
	frame, err := h.Frame()
	if err != nil {
		return nil, err
	}
	s, _, err := m.OpenWithHello(ctx, relay.Request{Name: name, Fresh: true}, frame)
	if err != nil {
		return nil, err
	}
	t := &transport{in: s, out: s, stream: s, cancel: func() { s.Close() }, conn: worker.NewConn(s, s)}
	if err := t.within(ctx, openTimeout, func() error { return t.conn.AwaitReady(h) }); err != nil {
		t.drop()
		return nil, err
	}
	return t, nil
}

// through opens a worker stream on the gateway relay (may reuse an idle worker).
func (d destination) through(ctx context.Context, r *relay.Client, bin binary) (*transport, *relay.Client, error) {
	hello := relay.Hello()
	args := d.arguments(bootstrap(bin, len(hello), "__worker"))
	request := relay.Request{
		Name: d.name, Args: args, Key: store.Sum([]byte(strings.Join(args, "\x00"))),
		Fresh: d.config.Idle <= 0, Idle: int64(d.config.Idle / time.Second),
	}
	for {
		s, reused, err := r.OpenWithHello(ctx, request, hello)
		if err != nil {
			return nil, nil, err
		}
		t := &transport{in: s, out: s, stream: s, cancel: func() { s.Close() }}
		client, err := t.greet(ctx, bin, reused)
		if err == nil {
			return t, client, nil
		}
		t.close()
		if !reused || ctx.Err() != nil {
			return nil, nil, err
		}
		request.Fresh = true
	}
}

// dial launches a session process or borrows a matching one from the keeper.
func (c Config) dial(ctx context.Context, bin binary, command func(context.Context) (*exec.Cmd, error)) (*transport, *relay.Client, error) {
	cmd, err := command(ctx)
	if err != nil {
		return nil, nil, err
	}
	key := c.linkKey(cmd)
	if c.Idle > 0 {
		if t := lease(key); t != nil {
			if client, err := t.greet(ctx, bin, true); err == nil {
				return t, client, nil
			}
			t.drop()
		}
	}
	var client *relay.Client
	t, err := c.login(ctx, func() (*transport, error) {
		// Kept sessions outlive this build; cancel operations, not the process.
		child, cancel := context.WithCancel(context.WithoutCancel(ctx))
		cmd, err := command(child)
		if err != nil {
			cancel()
			return nil, err
		}
		t, err := launch(cmd, cancel, c.Idle > 0)
		if err != nil {
			// Local pipes, scratch storage and the provider executable
			// are shared prerequisites. No session has started yet.
			return nil, fmt.Errorf("%w: %w", errPoolSetup, err)
		}
		t.key = key
		if client, err = t.greet(ctx, bin, false); err == nil {
			return t, nil
		}
		select {
		case <-t.done: // Read the exit status before cancel changes it.
		case <-ctx.Done():
		case <-time.After(500 * time.Millisecond):
		}
		t.cancel()
		t.close()
		if c.Via != "" && t.code == 255 { // OpenSSH's own errors
			err = errLogin
		}
		err = t.detail(err)
		t.closeLog()
		return nil, err
	})
	return t, client, err
}

// greet initializes a connection (bootstrapping Gust if new, skipping if kept).
func (t *transport) greet(ctx context.Context, bin binary, running bool) (client *relay.Client, err error) {
	hello, limit := relay.Hello(), openTimeout
	if running {
		limit = renewTimeout
	}
	err = t.within(ctx, limit, func() error {
		// Gateway streams already queued the greeting in OpenWithHello.
		if t.stream == nil {
			if _, err := t.in.Write(hello); err != nil {
				return err
			}
		}
		in := bufio.NewReader(t.out)
		if !running {
			have, err := t.prepare(bin, in)
			if err != nil {
				return err
			}
			if !have {
				if _, err := t.in.Write(hello); err != nil {
					return err
				}
			}
		}
		client, err = relay.Connect(in, t.in)
		return err
	})
	// A buffered reply can complete Connect after cancellation or timeout.
	// The caller discards the transport on error, so it must not retain
	// the associated client for reuse or shutdown.
	if err != nil {
		return nil, err
	}
	return client, nil
}

// Relay serves one client on a gateway using commands from user config.
func Relay(ctx context.Context, in io.Reader, out io.Writer) error {
	return relay.Serve(ctx, in, out, func(r relay.Request) (*relay.Command, error) {
		if r.Name == directoryStream && r.Fresh && len(r.Args) == 0 && r.Key == "" && r.Idle == 0 {
			return relay.Conversation(ctx, serveDirectory), nil
		}
		cmd, err := command(ctx, r.Args)
		if err != nil {
			return nil, err
		}
		return relay.Process(cmd)
	})
}

// prepare bootstraps remote Gust (cached binary reads initial hello; miss discards it).
func (t *transport) prepare(bin binary, in *bufio.Reader) (bool, error) {
	line, err := in.ReadSlice('\n')
	if err != nil {
		return false, err
	}
	trimmed := strings.TrimSuffix(string(line), "\n")
	if trimmed == "GUST-HAVE" {
		cacheBootstrapBinary(bin.cacheDir, bin)
		return true, nil
	}
	if trimmed == "GUST-SEND" || strings.HasPrefix(trimmed, "GUST-SEND ") {
		oldID := strings.TrimSpace(strings.TrimPrefix(trimmed, "GUST-SEND"))
		if oldID != "" {
			if patch, ok := deltaBinary(bin.cacheDir, oldID, bin); ok {
				if payload, err := bin.payload(); err != nil || len(patch) < len(payload) {
					if _, err := fmt.Fprintf(t.in, "P %d\n", len(patch)); err != nil {
						return false, err
					}
					_, err = t.in.Write(patch)
					if err == nil {
						cacheBootstrapBinary(bin.cacheDir, bin)
					}
					return false, err
				}
			}
		}
		payload, err := bin.payload()
		if err != nil {
			return false, err
		}
		if _, err := fmt.Fprintf(t.in, "G %d\n", len(payload)); err != nil {
			return false, err
		}
		_, err = t.in.Write(payload)
		if err == nil {
			cacheBootstrapBinary(bin.cacheDir, bin)
		}
		return false, err
	}
	return false, errors.New("unexpected response to worker bootstrap")
}
