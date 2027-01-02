package fleet

import (
	"cmp"
	"context"
	"encoding/json"
	"math"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"gust/internal/store"
	"gust/internal/worker"
)

// Run every build on the Scheduling page through Pool.do on a simulated clock
// and compare who starts and who finishes each file. No process is started.
func TestPagesScheduling(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required by make pagescheck")
	}
	type start struct {
		File  int
		Place string
		Time  float64
	}
	type build struct {
		Name, Mode     string
		Places, AtOnce int
		Lengths        []float64
		Workers        []struct {
			Connects *float64
			Pace     float64
		}
		Starts []start
		Winner []string
	}
	cmd := exec.CommandContext(t.Context(), node, "--input-type=module", "-e", `
		import page from './scripts/cache-scheduling.js';
		const out=[];
		for(const mode of ['auto','remote','local']) for(const [name,build] of Object.entries(page.builds)){
		  const run=page.replay(build,mode), files=Array.from({length:build.files},(_,i)=>i+1);
		  out.push({name,mode,places:page.places,atOnce:run.atOnce,lengths:files.map(page.length),workers:build.workers,
		    starts:run.bars.map(b=>({file:b.file,place:b.kind==='worker'?'ABCD'[b.lane-page.places]:b.kind,time:b.start})),
		    winner:files.map(f=>run.finished[f].who)});
		}
		console.log(JSON.stringify(out));
	`)
	cmd.Dir = "../.."
	raw, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var builds []build
	if err := json.Unmarshal(raw, &builds); err != nil {
		t.Fatal(err)
	}
	if len(builds) != 15 {
		t.Fatalf("expected five builds with three settings, got %d", len(builds))
	}
	units := func(n float64) time.Duration { return time.Duration(math.Round(n * float64(time.Second))) }
	for _, b := range builds {
		offline := slices.ContainsFunc(b.Workers, func(w struct {
			Connects *float64
			Pace     float64
		}) bool {
			return w.Connects == nil
		})
		if b.Mode == "remote" && offline {
			continue // Needs a failing connection. TestPagesRouting covers that retry.
		}
		t.Run(b.Mode+"/"+b.Name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				config := Config{Route: b.Mode, LocalJobs: b.Places, WorkerSlots: 1}
				for i := range b.Workers {
					config.Workers = append(config.Workers, "gust-"+strings.ToLower("ABCD"[i:i+1]))
				}
				if got := config.BuildCapacity(math.MaxUint32); b.Mode != "local" && got != uint64(b.AtOnce) {
					t.Fatalf("Zig asks for %d files at once, the page shows %d", got, b.AtOnce)
				}
				p := newPool(t.Context(), config, nil, worker.Hello{})
				p.stopDials = true // Connections below arrive on the simulated clock.
				began := time.Now()
				conns := map[*worker.Conn]int{}
				hosts := make([]*host, len(b.Workers))
				p.mu.Lock()
				for i := range b.Workers {
					hosts[i] = p.host()
					hosts[i].limit = 0
				}
				p.active = len(hosts) // A connecting stream counts as active.
				p.mu.Unlock()
				for i, w := range b.Workers {
					if w.Connects == nil {
						continue
					}
					conn := &worker.Conn{}
					conns[conn] = i
					time.AfterFunc(units(*w.Connects), func() {
						p.mu.Lock()
						defer p.mu.Unlock()
						hosts[i].limit = 1
						hosts[i].slots = []*slot{{host: hosts[i], conn: &transport{cancel: func() {}, conn: conn}}}
						p.active--
						p.file(hosts[i])
						p.dispatch()
					})
				}

				var mu sync.Mutex
				var starts []start
				winner := make([]string, len(b.Lengths))
				var next atomic.Int32
				compile := func(file int) {
					attempts := 0
					note := func(place string) {
						mu.Lock()
						defer mu.Unlock()
						if place == "client" && attempts > 0 {
							place = "copy"
						}
						attempts++
						starts = append(starts, start{file, place, time.Since(began).Seconds()})
					}
					length := b.Lengths[file-1]
					done, err := p.do(nil, func(c *worker.Conn) (worker.Outcome, error) {
						w := conns[c]
						note("ABCD"[w : w+1])
						time.Sleep(units(length * b.Workers[w].Pace))
						return worker.Outcome{}, nil
					}, func(ctx context.Context) (store.Result, error) {
						note("client")
						select {
						case <-time.After(units(length)):
						case <-ctx.Done():
							time.Sleep(time.Microsecond) // A compiler needs a moment to stop.
						}
						return store.Result{}, ctx.Err()
					}, func(_ string, err error) { t.Error("unexpected retry", err) })
					if err != nil {
						t.Error(err)
					}
					winner[file-1] = "client"
					if done.Worker != "" {
						winner[file-1] = strings.ToUpper(strings.TrimPrefix(done.Worker, "gust-"))
					}
				}
				var zig sync.WaitGroup
				for range min(b.AtOnce, len(b.Lengths)) {
					zig.Go(func() {
						for file := int(next.Add(1)); file <= len(b.Lengths); file = int(next.Add(1)) {
							compile(file)
						}
					})
					synctest.Wait() // Zig asks for the first files in order.
				}
				zig.Wait()
				p.background.Wait() // An overtaken worker finishes its file first.
				p.cancel()

				if !slices.Equal(winner, b.Winner) {
					t.Errorf("finished by\n%v, the page shows\n%v", winner, b.Winner)
				}
				order := func(a, b start) int {
					return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.Place, b.Place))
				}
				slices.SortFunc(starts, order)
				slices.SortFunc(b.Starts, order)
				same := slices.EqualFunc(starts, b.Starts, func(a, b start) bool {
					return a.File == b.File && a.Place == b.Place && math.Abs(a.Time-b.Time) < .001
				})
				if !same {
					t.Errorf("started\n%v, the page shows\n%v", starts, b.Starts)
				}
			})
		})
	}
}
