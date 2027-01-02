package fleet

import (
	"context"
	"encoding/csv"
	"flag"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"gust/internal/store"
	"gust/internal/worker"
)

var shareCSV = flag.String("share-csv", "", "write the complete simulated worker share comparison to this new file")

// shareCase is one simulated build. Compile times average one second of
// simulated time. Every worker has four compile slots and eight open streams.
type shareCase struct {
	feeder         string // wave copies Zig 0.17.1, steady refills every free job at once
	budget         int
	workers        int
	pace, transfer float64
	racing         bool
}

type shareResult struct {
	elapsed                           time.Duration
	jobs, remote, raced               int
	won, lost                         int // races that the client finished first, and the worker attempts they ended
	clientIdle, workerIdle, duplicate float64
	peakLocal                         int
}

// simulateShare drives Pool.do without compilers, connections or a network.
func simulateShare(t *testing.T, c shareCase) (out shareResult) {
	t.Helper()
	const client, slots, streams = 32, 4, 8
	out.jobs = 2048
	synctest.Test(t, func(t *testing.T) {
		config := Config{LocalJobs: client, Workers: fleetOf(c.workers)}
		var mu sync.Mutex
		var attempts sync.WaitGroup
		p := newPool(t.Context(), config, nil, worker.Hello{})
		p.stopDials = true // Every stream below is already open.
		if !c.racing {
			p.patience = 1000 * time.Hour
		}
		gates := map[*worker.Conn]chan struct{}{}
		p.mu.Lock()
		for range c.workers {
			h := p.host()
			h.limit = streams
			gate := make(chan struct{}, slots)
			for range streams {
				conn := &worker.Conn{}
				gates[conn] = gate
				h.slots = append(h.slots, &slot{host: h, conn: &transport{cancel: func() {}, conn: conn}})
			}
			p.file(h)
		}
		p.mu.Unlock()

		random := rand.New(rand.NewPCG(2027, 103))
		lengths, copies := make([]time.Duration, out.jobs), make([]time.Duration, out.jobs)
		for i := range lengths {
			// Up to 1 ms of copying even at zero keeps simultaneous arrivals in a fixed order.
			copies[i] = time.Duration((c.transfer*(.9+.2*random.Float64()) + .001*random.Float64()) * float64(time.Second) / 2)
			lengths[i] = time.Duration((.5 + random.ExpFloat64()/2) * float64(time.Second))
		}
		scale := func(d time.Duration, by float64) time.Duration { return time.Duration(float64(d) * by) }
		var running int
		var clientTime, workerTime, useful time.Duration
		active := map[int]time.Time{} // compilations still running on workers
		began, ended := time.Now(), false
		run := func(i int) {
			done, err := p.do(nil, func(conn *worker.Conn) (worker.Outcome, error) {
				time.Sleep(copies[i])
				gates[conn] <- struct{}{}
				mu.Lock()
				active[i] = time.Now()
				mu.Unlock()
				time.Sleep(scale(lengths[i], c.pace))
				<-gates[conn]
				mu.Lock()
				if !ended {
					workerTime += time.Since(active[i])
				}
				delete(active, i)
				mu.Unlock()
				time.Sleep(copies[i])
				return worker.Outcome{}, nil
			}, func(ctx context.Context) (store.Result, error) {
				start := time.Now()
				mu.Lock()
				running++
				out.peakLocal = max(out.peakLocal, running)
				mu.Unlock()
				select {
				case <-time.After(lengths[i]):
				case <-ctx.Done():
				}
				mu.Lock()
				defer mu.Unlock()
				running--
				clientTime += time.Since(start)
				return store.Result{}, ctx.Err()
			}, func(_ string, err error) { t.Error("unexpected retry", err) })
			if err != nil {
				t.Error(err)
			}
			mu.Lock()
			defer mu.Unlock()
			if done.Worker != "" {
				out.remote++
				useful += scale(lengths[i], c.pace)
			} else {
				useful += lengths[i]
			}
			if done.Raced {
				out.raced++
			}
			if done.RaceAfter < 0 || !done.Raced && done.RaceAfter != 0 {
				t.Errorf("race %v after %v", done.Raced, done.RaceAfter)
			}
			if done.Overtook != "" {
				out.won++
				attempts.Go(func() {
					// A compile slower than the whole race ends it later.
					if a := <-done.Lost; a.Err != nil || a.Worker != done.Overtook || a.Held < done.RaceAfter+done.Compile {
						t.Errorf("client won after %v and %v, worker attempt %+v", done.RaceAfter, done.Compile, a)
					}
					mu.Lock()
					defer mu.Unlock()
					out.lost++
				})
			}
		}
		feed(c, out.jobs, run)
		mu.Lock()
		ended, out.elapsed = true, time.Since(began)
		for _, start := range active {
			workerTime += time.Since(start)
		}
		out.duplicate = 1 - float64(useful)/float64(clientTime+workerTime)
		wall := float64(out.elapsed)
		out.clientIdle = 1 - float64(clientTime)/(wall*client)
		out.workerIdle = 1 - float64(workerTime)/(wall*float64(slots*c.workers))
		mu.Unlock()
		p.background.Wait() // An overtaken worker finishes its job first.
		attempts.Wait()
		p.cancel()
	})
	return out
}

// feed copies how the build driver hands out independent jobs. At its limit
// Zig runs the next one on the thread that starts the others.
func feed(c shareCase, jobs int, run func(int)) {
	var group sync.WaitGroup
	if c.feeder == "steady" {
		var next atomic.Int64
		for range c.budget + 1 {
			group.Go(func() {
				for i := int(next.Add(1)) - 1; i < jobs; i = int(next.Add(1)) - 1 {
					run(i)
				}
			})
			synctest.Wait()
		}
		group.Wait()
		return
	}
	var busy atomic.Int64
	for i := range jobs {
		if busy.Load() >= int64(c.budget) {
			run(i)
			continue
		}
		busy.Add(1)
		group.Go(func() { defer busy.Add(-1); run(i) })
		synctest.Wait()
	}
	group.Wait()
}

// The full comparison from docs/designs/scheduling-experiments.md.
func shareCases() []shareCase {
	var cases []shareCase
	for _, workers := range []int{1, 4, 16, 64} {
		for _, pace := range []float64{1, 1.5, 3} {
			for _, transfer := range []float64{0, .1, 1} {
				enough := 32 + 8*workers
				c := shareCase{"wave", 32 + workers, workers, pace, transfer, true}
				steady, calm := c, c
				steady.feeder, calm.racing = "steady", false
				cases = append(cases, c)
				for _, c.budget = range []int{enough, 2 * enough} {
					cases = append(cases, c)
				}
				cases = append(cases, steady, calm)
			}
		}
	}
	return cases
}

// TestSimulatedShare checks the bookkeeping on every build of the comparison.
// It sets no threshold on the share, which the report interprets.
func TestSimulatedShare(t *testing.T) {
	cases := shareCases()
	if *shareCSV == "" {
		cases = cases[len(cases)/4 : len(cases)/2] // four workers
	}
	rows := [][]string{{"feeder", "graph_jobs", "workers", "worker_pace", "transfer_s", "racing", "jobs", "worker_results", "raced", "client_won",
		"worker_share_pct", "client_slots_idle_pct", "worker_slots_idle_pct", "compiled_twice_pct", "peak_client_compilers", "simulated_s"}}
	for _, c := range cases {
		r := simulateShare(t, c)
		if c.budget == 32+c.workers {
			config := Config{LocalJobs: 32, Workers: fleetOf(c.workers)}
			if got := config.BuildCapacity(math.MaxUint32); got != uint64(c.budget) {
				t.Fatalf("the default budget is %d, the comparison calls %d the default", got, c.budget)
			}
		}
		if r.peakLocal > 32 || r.won > r.raced || r.lost != r.won || !c.racing && r.raced != 0 {
			t.Errorf("%+v: %+v", c, r)
		}
		// Goroutines that wake at the same simulated instant can still take
		// turns in either order, and more than 16 equal workers tie at random.
		if *shareCSV != "" {
			if again := simulateShare(t, c); again != r {
				t.Logf("%+v: %d worker results in %v, then %d in %v", c, r.remote, r.elapsed, again.remote, again.elapsed)
			}
		}
		pct := func(v float64) string { return fmt.Sprintf("%.2f", 100*v) }
		rows = append(rows, []string{c.feeder, fmt.Sprint(c.budget), fmt.Sprint(c.workers), fmt.Sprint(c.pace), fmt.Sprint(c.transfer), fmt.Sprint(c.racing),
			fmt.Sprint(r.jobs), fmt.Sprint(r.remote), fmt.Sprint(r.raced), fmt.Sprint(r.won), pct(float64(r.remote) / float64(r.jobs)),
			pct(r.clientIdle), pct(r.workerIdle), pct(r.duplicate), fmt.Sprint(r.peakLocal), fmt.Sprintf("%.2f", r.elapsed.Seconds())})
	}
	if *shareCSV == "" {
		return
	}
	f, err := os.OpenFile(*shareCSV, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := csv.NewWriter(f).WriteAll(rows); err != nil {
		t.Fatal(err)
	}
}
