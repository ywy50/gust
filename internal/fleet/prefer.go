package fleet

import (
	"context"
	"errors"
	"slices"
	"time"

	"gust/internal/rustcompile"
	"gust/internal/store"
	"gust/internal/worker"
)

// preferWait bounds how long a job waits for the worker that has its state.
const preferWait = time.Second

// prefer reserves a stream on the named worker. It returns nil if the worker is
// unknown, failed or still busy after wait. Any other worker will do then.
// The caller must release the stream, as after take.
// ponytail: polls, because one named worker rarely stays busy. Queue on the
// host if many jobs prefer the same one.
func (p *Pool) prefer(name string, wait time.Duration) *slot {
	i := 0
	for ; i < p.workerCount() && p.workerName(i) != name; i++ {
	}
	if name == "" || i == p.workerCount() {
		return nil
	}
	for deadline := time.Now().Add(wait); ; time.Sleep(10 * time.Millisecond) {
		p.mu.Lock()
		for len(p.hosts) <= i {
			p.file(p.host())
		}
		h := p.hosts[i]
		free := h.idle()
		if free != nil || h.openError == nil && len(h.slots) < h.limit {
			s := p.reserveSlot(h, free)
			p.mu.Unlock()
			return s
		}
		busy := slices.ContainsFunc(h.slots, func(s *slot) bool { return s.busy })
		p.mu.Unlock()
		if !busy || p.ctx.Err() != nil || time.Now().After(deadline) {
			return nil
		}
	}
}

// doPreferred runs a job on the named worker, or else on any other one. It
// never compiles on the client.
func (p *Pool) doPreferred(name string, files []store.File, submit func(*worker.Conn) (worker.Outcome, error), retry func(worker string, err error)) (Done, error) {
	inputs := uniqueInputs(files)
	w := p.prefer(name, preferWait)
	if w == nil {
		if p.auto {
			return Done{}, errors.New("automatic scheduling cannot keep state on workers yet")
		}
		var err error
		if w, err = p.take(inputs); err != nil {
			return Done{}, err
		}
	}
	first := w.host
	done, err := p.runRemote(p.ctx, w, inputs, submit)
	if err == nil || p.ctx.Err() != nil || errors.Is(err, worker.ErrAction) && !errors.Is(err, worker.ErrBusy) {
		return done, err
	}
	p.mu.Lock()
	w = p.reserve(inputs, first, false)
	p.mu.Unlock()
	if w == nil {
		// The others can be full for a moment.
		var failed error
		if w, failed = p.take(inputs); failed != nil {
			return done, err
		}
		if w.host == first {
			p.release(w, nil, nil, nil)
			return done, err
		}
	}
	retry(done.Worker, err)
	return p.runRemote(p.ctx, w, inputs, submit)
}

// DoRustState compiles a crate where its incremental state is, or else anywhere
// else in full. That worker then keeps the state.
func (p *Pool) DoRustState(name string, action rustcompile.Action, state worker.RustState, local func(context.Context) (store.Result, error), retry func(string, error)) (Done, error) {
	submit := func(c *worker.Conn) (worker.Outcome, error) {
		ask := state
		state.Wait = true // Only the first worker asked may turn the job down.
		return c.SubmitRust(p.s, action, &ask)
	}
	if name != "" {
		done, err := p.doPreferred(name, action.Files, submit, retry)
		if err == nil || p.ctx.Err() != nil {
			return done, err
		}
		retry(done.Worker, err)
		if errors.Is(err, worker.ErrAction) && !errors.Is(err, worker.ErrBusy) {
			return p.Local(local)
		}
	}
	state.Wait = true
	return p.do(action.Files, submit, local, retry)
}
