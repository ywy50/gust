package fleet

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"gust/internal/resultindex"
	"gust/internal/store"
	"gust/internal/worker"
	"gust/internal/zig"
)

// A batch can match jobs that arrive together without holding any
// compiler slots. Calls for one key share the same verified transfer.
type resultRequests struct {
	pending                        []*resultJob
	active                         map[string]*resultJob
	sparse                         map[int]*host // result-only machines outside the compiler pool's used prefix
	lookups, fetches, misses, hits atomic.Int64
}

// DiscoveryStats separates directory traffic and stale candidates from
// ordinary worker cache hits and accepted compile transfers.
type DiscoveryStats struct {
	DirectoryRequests int64 `json:"directory_requests"`
	DirectorySent     int64 `json:"directory_sent_bytes"`
	DirectoryReceived int64 `json:"directory_received_bytes"`
	ResultLookups     int64 `json:"result_lookups"`
	ResultFetches     int64 `json:"result_fetches"`
	ResultMisses      int64 `json:"result_misses"`
	ResultHits        int64 `json:"result_hits"`
}

func (p *Pool) DiscoveryStats() *DiscoveryStats {
	d := &p.discovery
	return &DiscoveryStats{
		DirectoryRequests: p.directoryRequests.Load(), DirectorySent: p.directorySent.Load(), DirectoryReceived: p.directoryReceived.Load(),
		ResultLookups: d.lookups.Load(), ResultFetches: d.fetches.Load(), ResultMisses: d.misses.Load(), ResultHits: d.hits.Load(),
	}
}

type resultJob struct {
	key      string
	action   zig.Action
	done     chan struct{}
	result   Done
	holders  []holder
	assigned *host
	more     bool
}

type holder struct {
	location resultLocation
	order    int
}

// DoZig checks previously reported results before authorizing compilation.
func (p *Pool) DoZig(key string, plan zig.Plan, local func(context.Context) (store.Result, error), retry func(string, error)) (Done, error) {
	if p.config.Route == "local" || p.workerCount() == 0 || plan.Local() {
		return p.Local(local)
	}
	ready, start := p.backlog(), time.Now()
	if p.auto && p.config.Via != "" && p.localBeforeGateway() {
		waited := time.Since(start)
		done, err := p.compile(p.ctx, local)
		done.Ready, done.Schedule = ready, waited
		return done, err
	}
	waited, search := time.Since(start), time.Now()
	done := p.discover(key, plan.Action)
	lookup := time.Since(search)
	var err error
	if done.Worker == "" {
		done, err = p.Do(plan, local, retry)
	}
	done.Ready, done.Lookup = ready, lookup
	done.Schedule += waited
	return done, err
}

// RememberResult follows the client's final input check and successful
// restoration. A directory failure must not change the compiler result.
func (p *Pool) RememberResult(key string, done Done) {
	if done.Discovered {
		p.discovery.hits.Add(1)
	}
	_ = p.recordResult(p.ctx, key, done.Worker)
}

func (p *Pool) discover(key string, action zig.Action) Done {
	if p.ctx.Err() != nil {
		return Done{}
	}
	p.mu.Lock()
	d := &p.discovery
	j, shared := d.active[key]
	if !shared {
		j = &resultJob{key: key, action: action, done: make(chan struct{})}
		if d.active == nil {
			d.active = make(map[string]*resultJob)
		}
		d.active[key] = j
		d.pending = append(d.pending, j)
		if len(d.pending) == 1 {
			p.background.Go(p.lookupBatch)
		}
	}
	p.mu.Unlock()
	select {
	case <-p.ctx.Done():
		return Done{}
	case <-j.done:
		result := j.result
		if shared {
			result.WireSent, result.WireReceived = 0, 0
		}
		return result
	}
}

func (p *Pool) finishRead(j *resultJob, result Done) {
	p.mu.Lock()
	delete(p.discovery.active, j.key)
	p.mu.Unlock()
	j.result = result
	close(j.done)
}

func (p *Pool) lookupBatch() {
	select {
	case <-time.After(4 * time.Millisecond):
	case <-p.spare.Done():
	}
	p.mu.Lock()
	pending := p.discovery.pending
	p.discovery.pending = nil
	p.mu.Unlock()
	for batch := range slices.Chunk(pending, resultindex.MaxKeys) {
		p.background.Go(func() { p.lookupBatchKeys(batch) })
	}
}

func (p *Pool) lookupBatchKeys(batch []*resultJob) {
	ctx, cancel := context.WithTimeout(p.spare, 45*time.Second)
	defer cancel()
	keys := make([]string, len(batch))
	for i, j := range batch {
		keys[i] = j.key
	}
	p.discovery.lookups.Add(int64(len(keys)))
	pages, err := p.lookupResults(ctx, keys)
	if err != nil {
		for _, j := range batch {
			p.finishRead(j, Done{})
		}
		return
	}
	defer pages.Close()
	var jobs []*resultJob
	for _, j := range batch {
		page := pages.First[j.key]
		j.holders = p.holders(page)
		j.more = len(page) == resultindex.PageSize
		if len(j.holders) == 0 && !j.more {
			p.finishRead(j, Done{})
			continue
		}
		jobs = append(jobs, j)
	}
	if len(jobs) == 0 {
		return
	}
	p.expandContested(ctx, pages, jobs)
	p.match(jobs)
	var reads sync.WaitGroup
	for _, j := range jobs {
		reads.Go(func() { p.finishRead(j, p.retrieve(ctx, pages, j)) })
	}
	reads.Wait()
}

func (p *Pool) nextHolders(ctx context.Context, pages *resultPages, j *resultJob) {
	page, err := pages.More(ctx, j.key)
	j.more = err == nil && len(page) == resultindex.PageSize
	if err == nil {
		j.holders = append(j.holders, p.holders(page)...)
	}
}

// A page can hide the only alternative to a contested worker. Read
// another page for each affected job in turn, with a shared batch limit.
// Retrieval can still continue beyond that limit on misses.
func (p *Pool) expandContested(ctx context.Context, pages *resultPages, jobs []*resultJob) {
	if len(jobs) < 2 || !slices.ContainsFunc(jobs, func(j *resultJob) bool { return j.more }) {
		return
	}
	for budget := 16; budget > 0 && ctx.Err() == nil; {
		claims := make(map[int]int)
		for _, j := range jobs {
			for _, h := range j.holders {
				claims[h.order]++
			}
		}
		var need []*resultJob
		p.mu.Lock()
		for _, j := range jobs {
			if !j.more {
				continue
			}
			free := 0
			private := false
			for _, h := range j.holders {
				if p.readLoad(h.order) == 0 {
					free++
					if claims[h.order] == 1 {
						private = true
						break
					}
				}
			}
			if !private && free < len(jobs) {
				need = append(need, j)
			}
		}
		p.mu.Unlock()
		if len(need) == 0 {
			return
		}
		for _, j := range need[:min(budget, len(need))] {
			p.nextHolders(ctx, pages, j)
			budget--
		}
	}
}

// Resolve returned identities only through this pool's private enrollment.
func (p *Pool) holders(page []resultLocation) []holder {
	if len(page) == 0 || p.validate() != nil {
		return nil
	}
	holders := make([]holder, 0, len(page))
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, loc := range page {
		i, ok := p.positions[loc.Name]
		if !ok && p.interval.contains(loc.Name) {
			_, digits := suffix(loc.Name)
			n, _ := strconv.Atoi(digits)
			i, ok = n-p.interval.first, true
		}
		if h := p.readHost(i); ok && (h == nil || h.readError == nil) {
			holders = append(holders, holder{loc, i})
		}
	}
	return holders
}

// Match scarce requests first. An augmenting path can move a flexible
// job to another free holder before any transfer starts.
func (p *Pool) match(jobs []*resultJob) {
	slices.SortStableFunc(jobs, func(a, b *resultJob) int { return len(a.holders) - len(b.holders) })
	for _, j := range jobs {
		slices.SortFunc(j.holders, func(a, b holder) int { return a.order - b.order })
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	owners := make(map[int]*resultJob)
	seen := make(map[int]*resultJob)
	for _, start := range jobs {
		var assign func(*resultJob) bool
		assign = func(j *resultJob) bool {
			for _, h := range j.holders {
				if seen[h.order] == start || p.readLoad(h.order) != 0 {
					continue
				}
				seen[h.order] = start
				if prior := owners[h.order]; prior == nil || assign(prior) {
					owners[h.order] = j
					return true
				}
			}
			return false
		}
		assign(start)
	}
	for order, j := range owners {
		j.assigned = p.reserveRead(order)
	}
	for _, j := range jobs {
		if j.assigned == nil && len(j.holders) > 0 {
			j.assigned = p.chooseRead(j.holders)
		}
	}
}

func (p *Pool) readHost(order int) *host {
	if order < len(p.hosts) {
		return p.hosts[order]
	}
	return p.discovery.sparse[order]
}

func (p *Pool) readLoad(order int) int {
	if h := p.readHost(order); h != nil {
		return h.active + h.reads
	}
	return 0
}

func (p *Pool) chooseRead(holders []holder) *host {
	best := holders[0].order
	for _, h := range holders[1:] {
		if p.readLoad(h.order) < p.readLoad(best) {
			best = h.order
		}
	}
	return p.reserveRead(best)
}

func (p *Pool) reserveRead(order int) *host {
	h := p.readHost(order)
	if h == nil {
		h = &host{name: p.workerName(order), order: order}
		if p.discovery.sparse == nil {
			p.discovery.sparse = make(map[int]*host)
		}
		p.discovery.sparse[order] = h
	}
	if h.readGate == nil {
		h.readGate = make(chan struct{}, 1)
	}
	h.reads++
	return h
}

func (p *Pool) retrieve(ctx context.Context, pages *resultPages, j *resultJob) Done {
	for {
		for len(j.holders) == 0 {
			if !j.more || ctx.Err() != nil {
				return Done{}
			}
			p.nextHolders(ctx, pages, j)
		}
		h := j.assigned
		if h == nil {
			p.mu.Lock()
			h = p.chooseRead(j.holders)
			p.mu.Unlock()
		}
		j.assigned = nil
		out, err := p.readResult(ctx, h, j)
		if err == nil {
			return Done{Outcome: out, Worker: h.name, Discovered: true}
		}
		if ctx.Err() != nil {
			return Done{}
		}
		i := slices.IndexFunc(j.holders, func(candidate holder) bool { return candidate.order == h.order })
		if errors.Is(err, worker.ErrNoResult) {
			p.discovery.misses.Add(1)
			_ = p.forgetResult(ctx, j.key, j.holders[i].location)
		}
		j.holders = slices.Delete(j.holders, i, i+1)
	}
}

func (p *Pool) readResult(ctx context.Context, h *host, j *resultJob) (worker.Outcome, error) {
	defer func() {
		p.mu.Lock()
		h.reads--
		p.mu.Unlock()
	}()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	select {
	case h.readGate <- struct{}{}:
		defer func() { <-h.readGate }()
	case <-ctx.Done():
		return worker.Outcome{}, ctx.Err()
	}
	// Another read or compile can fail while this request waits.
	p.mu.Lock()
	unavailable := h.readError
	p.mu.Unlock()
	if unavailable != nil {
		return worker.Outcome{}, unavailable
	}
	if err := ctx.Err(); err != nil {
		return worker.Outcome{}, err
	}
	p.discovery.fetches.Add(1)
	client, err := p.open(ctx, h, &h.machine)
	if err != nil {
		if failedOpen(ctx, err) {
			p.mu.Lock()
			report := p.auto && h.openError == nil
			h.openError, h.readError = err, err
			if h.in != nil {
				p.file(h)
			}
			p.mu.Unlock()
			if report {
				p.Unavailable(h.name, err)
			}
		}
		return worker.Outcome{}, err
	}
	stream, err := converse(ctx, client, h.name, worker.ResultHello())
	if err != nil {
		return worker.Outcome{}, err
	}
	defer stream.close()
	var out worker.Outcome
	err = stream.within(ctx, 15*time.Second, func() error {
		var err error
		out, err = stream.conn.FetchZig(p.s, j.key, j.action)
		return err
	})
	return out, err
}
