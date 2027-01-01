package fleet

import (
	"container/list"
	"context"
	"errors"
	"math/rand/v2"
	"slices"

	"gust/internal/store"
)

// Unused workers allocate no state, active workers bucket by
// load, and waiters share one FIFO queue.

// sample bounds affinity comparisons among equally loaded workers.
const sample = 16

// index buckets active workers by load with O(1) swap-remove positions.
type index struct{ byLoad [][]*host }

func (x *index) add(h *host) {
	for len(x.byLoad) <= h.active {
		x.byLoad = append(x.byLoad, nil)
	}
	h.in, h.at = x, len(x.byLoad[h.active])
	x.byLoad[h.active] = append(x.byLoad[h.active], h)
}

// remove must run before h.active changes.
func (h *host) remove() {
	if h.in == nil {
		return
	}
	group := h.in.byLoad[h.active]
	last := group[len(group)-1]
	group[h.at], last.at = last, h.at
	group[len(group)-1] = nil
	h.in.byLoad[h.active] = group[:len(group)-1]
	h.in = nil
}

// Break minimum-load ties by action affinity, known input bytes, then enrollment order.
func (x *index) best(inputs []store.File, preferred, skip *host) *host {
	for load, group := range x.byLoad {
		if preferred != nil && preferred != skip && preferred.in == x && preferred.active == load {
			return preferred
		}
		var best *host
		var most int64
		start := 0
		if len(group) > sample {
			start = rand.IntN(len(group))
		}
		for i := range min(sample, len(group)) {
			h := group[(start+i)%len(group)]
			if h == skip {
				continue
			}
			if known := localBytes(h, inputs); best == nil || known > most || (known == most && h.order < best.order) {
				best, most = h, known
			}
		}
		if best != nil {
			return best
		}
	}
	return nil
}

func localBytes(h *host, inputs []store.File) int64 {
	if len(h.blobs) == 0 {
		return 0
	}
	var total int64
	for _, f := range inputs {
		if _, ok := h.blobs[f.Hash]; ok {
			total += f.Size
		}
	}
	return total
}

// idle returns a stream without a job, preferably a connected one.
func (h *host) idle() *slot {
	var found *slot
	for _, s := range h.slots {
		if !s.busy && s.failed == nil {
			if s.conn != nil {
				return s
			}
			found = s
		}
	}
	return found
}

// file moves a worker to its load bucket, or removes it when saturated/failed.
func (p *Pool) file(h *host) {
	h.remove()
	switch s := h.idle(); {
	case s != nil && s.conn != nil:
		p.ready.add(h)
	case h.openError == nil && (s != nil || len(h.slots) < h.limit):
		p.openable.add(h)
	}
}

// Join the adjacent runs of used positions. Only their endpoints matter.
// A collision can then skip the entire used prefix in one lookup.
func (p *Pool) addHost(i int) *host {
	h := &host{name: p.workerName(i), order: i, limit: 1, blobs: make(map[string]struct{})}
	p.hosts[i] = h
	first, last := i, i
	if left := p.hosts[i-1]; left != nil {
		first = left.end
	}
	if right := p.hosts[i+1]; right != nil {
		last = right.end
	}
	p.hosts[first].end, p.hosts[last].end = last, first
	return h
}

func (p *Pool) firstUnused() int {
	if h := p.hosts[0]; h != nil {
		return h.end + 1
	}
	return 0
}

// reserve selects a stream under pool mutex: idle connected -> unused -> least loaded
// (auto/retry take connected streams only).
func (p *Pool) reserve(inputs []store.File, order int, skip *host, readyOnly bool) *slot {
	preferred := p.hosts[order]
	h := p.ready.best(inputs, preferred, skip)
	if !readyOnly && (h == nil || h.active > 0) {
		if len(p.hosts) < p.workerCount() {
			if order < 0 || preferred != nil {
				order = p.firstUnused()
			}
			h = p.addHost(order)
		} else if other := p.openable.best(inputs, preferred, skip); other != nil && (h == nil || other.active < h.active) {
			h = other
		}
	}
	if h == nil {
		return nil
	}
	return p.reserveSlot(h, h.idle())
}

func (p *Pool) reserveSlot(h *host, s *slot) *slot {
	if s == nil {
		s = &slot{host: h}
		h.slots = append(h.slots, s)
	}
	h.remove()
	s.busy = true
	if s.link != nil {
		s.link.active.Add(1)
	}
	h.active++
	p.active++
	p.file(h)
	return s
}

// waiter represents a queued job (wants stays set until it triggers one dial).
type waiter struct {
	inputs    []store.File
	preferred int
	got       chan *slot // receives nil once every worker has failed
	queued    *list.Element
	wants     *list.Element
}

func (p *Pool) leave(w *waiter) {
	if w.queued != nil {
		p.waiting.Remove(w.queued)
		w.queued = nil
	}
	if w.wants != nil {
		p.wanting.Remove(w.wants)
		w.wants = nil
	}
}

// dispatch assigns freed/new streams to waiters in FIFO order (caller holds mutex).
func (p *Pool) dispatch() {
	for p.waiting.Len() > 0 {
		w := p.waiting.Front().Value.(*waiter)
		s := p.reserve(w.inputs, w.preferred, nil, p.auto)
		if s == nil && (p.auto || p.active > 0) {
			break
		}
		p.leave(w)
		w.got <- s
	}
	// Auto mode dials asynchronously (≤1 dial per waiter) without blocking jobs.
	for !p.stopDials && p.wanting.Len() > 0 && p.spare.Err() == nil {
		w := p.wanting.Front().Value.(*waiter)
		s := p.reserve(w.inputs, w.preferred, nil, false)
		if s == nil {
			break
		}
		p.wanting.Remove(w.wants)
		w.wants = nil
		p.background.Go(func() {
			err := p.connect(p.spare, s)
			if err == nil && p.prepare != nil {
				stop := context.AfterFunc(p.spare, s.conn.cancel)
				if err = p.prepare(s.conn.conn, w.inputs); err != nil {
					err = p.retire(s, err)
				}
				stop()
			}
			if err != nil && p.spare.Err() == nil {
				p.mu.Lock()
				if sharedSetupFailure(err) {
					p.stopDials = true
				} else if !p.stopDials && w.queued != nil && w.wants == nil {
					// This worker failed. Try another while the request waits.
					w.wants = p.wanting.PushBack(w)
				}
				p.mu.Unlock()
				p.Unavailable(s.host.name, err)
			}
			p.release(s, err, nil, nil)
		})
	}
}

// takeFor returns a reserved stream, ErrLocal (owning a local slot), or error + last failed worker.
func (p *Pool) takeFor(inputs []store.File, key string) (*slot, error) {
	if err := p.ctx.Err(); err != nil {
		return nil, err
	}
	if len(p.config.Workers) == 0 {
		return nil, errors.New("no workers configured")
	}
	var local chan struct{}
	if p.auto {
		local = p.local.request(false)
		select {
		case <-local:
			return nil, ErrLocal
		default:
		}
	}
	w := &waiter{inputs: inputs, preferred: p.preferred(key), got: make(chan *slot, 1)}
	p.mu.Lock()
	w.queued = p.waiting.PushBack(w)
	if p.auto && !p.stopDials {
		w.wants = p.wanting.PushBack(w)
	}
	if !p.waitForClient() {
		p.dispatch()
	}
	p.mu.Unlock()

	var s *slot
	var err error
	select {
	case s = <-w.got:
		if local != nil {
			p.local.withdraw(local)
		}
		if s != nil {
			return s, nil
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.last == nil {
			return nil, errors.New("no worker is available")
		}
		return p.last, p.last.failed
	case <-local:
		err = ErrLocal
	case <-p.ctx.Done():
		if local != nil {
			p.local.withdraw(local)
		}
		err = p.ctx.Err()
	}
	// A stream may have arrived at the same moment. Pass it on.
	p.mu.Lock()
	p.leave(w)
	p.mu.Unlock()
	select {
	case s = <-w.got:
		if s != nil {
			p.release(s, nil, nil, nil)
		}
	default:
	}
	return nil, err
}

// release returns or retires a stream and records known worker blobs.
func (p *Pool) release(s *slot, failed error, inputs, outputs []store.File) {
	link := s.link
	lost := failed != nil && link != nil && link.connectionError() != nil
	var closed error
	if lost {
		closed = p.rustLinks.worker(s.host.name).closedError()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	h := s.host
	h.remove()
	s.busy = false
	h.active--
	p.active--
	if link != nil {
		link.active.Add(-1)
		if s.conn == nil {
			s.link = nil
		}
	}
	if failed != nil {
		s.failed = failed
		p.last = s
		if closed != nil {
			h.openError = closed
		}
		if p.rustLinks != nil {
			h.slots = slices.DeleteFunc(h.slots, func(other *slot) bool {
				return other == s || lost && !other.busy && other.link == link
			})
		}
	}
	if len(h.blobs)+len(outputs) > store.MaxFiles {
		clear(h.blobs)
	}
	for _, files := range [][]store.File{outputs, inputs} {
		for _, f := range files {
			if len(h.blobs) >= store.MaxFiles {
				break
			}
			h.blobs[f.Hash] = struct{}{}
		}
	}
	p.file(h)
	p.dispatch()
}
