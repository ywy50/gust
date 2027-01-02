package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"gust/internal/fleet"
	"gust/scripts/internal/zigcheck"
)

var shareDir = flag.String("share-dir", "", "existing private directory for the worker share measurements")
var shareGust = flag.String("share-gust", "../../bin/gust", "Gust binary to measure")
var shareBlock = flag.Int("share-block", 0, "block number, or 0 for the pilot")
var shareLive = flag.Bool("share-live", false, "use the four enrolled workers, otherwise same-host stand-ins")

// The order of block 1. Each later block starts one route further along.
var shareRoutes = []string{"plain", "off", "auto", "j64", "j128"}

func shareOrder(block int) []string {
	if block == 0 {
		return []string{"auto"}
	}
	i := (block - 1) % len(shareRoutes)
	return slices.Concat(shareRoutes[i:], shareRoutes[:i])
}

func shareSeed(block, position int) uint64 {
	return 900_000_000 + 97*uint64(block*len(shareRoutes)+position)
}

// shareBuild is saved twice, once before and once after its outputs pass.
type shareBuild struct {
	Block    int
	Route    string // "reference" is plain Zig on the seed of the Gust build before it
	Live     bool
	Programs int
	Fields   int
	Seed     uint64
	Gust     string
	Verified bool
	Exit     int
	// One load average per machine, client first.
	LoadBefore, LoadAfter                       []string
	WallUS, CPUUS, PeakKiB, InBlocks, OutBlocks int64
	*shareCounts
	Windows []interval `json:",omitempty"`
}

// shareCounts covers the numbered programs only.
type shareCounts struct {
	Results, WorkerCacheHits                []int // accepted from each worker
	Client, Raced, ClientWon, Retries, Pass int
	SharePct                                float64
	Slots                                   int     // client compiler slots
	ClientBusyPct                           float64 // accepted client compilations over all client slots
	WaitingPct                              float64 // part of the build with at least one job waiting for a slot
	PeakClient                              int     // accepted client compilations running together
}

// countShare places every accepted job on the build's clock.
func countShare(tr zigcheck.Trace, size, slots int, workers []string, wall time.Duration) (*shareCounts, error) {
	c := &shareCounts{Results: make([]int, len(workers)), WorkerCacheHits: make([]int, len(workers)), Slots: slots, Retries: len(tr.Retries), Pass: len(tr.Passes)}
	type edge struct {
		at    int64
		delta int
	}
	sweep := func(edges []edge) (peak int, covered, total int64) {
		slices.SortFunc(edges, func(a, b edge) int { return int(a.at-b.at)*4 + a.delta - b.delta })
		running, last := 0, int64(0)
		for _, e := range edges {
			if running > 0 {
				covered += e.at - last
			}
			total += int64(running) * (e.at - last)
			running, last = running+e.delta, e.at
			peak = max(peak, running)
		}
		return peak, covered, total
	}
	var compiling, waiting []edge
	accepted := 0
	for _, name := range programs(size) {
		e, ok := tr.Actions[name]
		if !ok {
			continue // Delegated to Zig, counted as a pass.
		}
		queued := e.Start + e.Lookup
		waiting = append(waiting, edge{queued, 1}, edge{queued + e.Schedule, -1})
		if e.Raced {
			c.Raced++
		}
		if e.Event == "local" {
			end := e.Start + e.Duration - e.Restore
			compiling = append(compiling, edge{end - e.Compile, 1}, edge{end, -1})
			c.Client++
			if strings.HasPrefix(e.Reason, "finished before ") {
				c.ClientWon++
			}
			continue
		}
		i := slices.Index(workers, e.Worker)
		if e.Event != "remote" || i < 0 {
			return nil, fmt.Errorf("unexpected %s result for %s", e.Event, name)
		}
		if e.Cached {
			c.WorkerCacheHits[i]++
		} else {
			c.Results[i]++
			accepted++
		}
	}
	// Supporting jobs can be overtaken as well.
	if len(tr.Overtaken) < c.ClientWon || c.ClientWon > c.Raced {
		return nil, fmt.Errorf("%d client wins among %d races with %d ended worker attempts", c.ClientWon, c.Raced, len(tr.Overtaken))
	}
	ms := float64(wall.Milliseconds())
	peak, _, busy := sweep(compiling)
	_, covered, _ := sweep(waiting)
	c.PeakClient, c.ClientBusyPct, c.WaitingPct = peak, 100*float64(busy)/(ms*float64(slots)), 100*float64(covered)/ms
	c.SharePct = 100 * float64(accepted) / float64(size)
	return c, nil
}

func TestCountShare(t *testing.T) {
	event := func(kind, worker, reason string, raced bool, s zigcheck.Spans, duration int64) zigcheck.Event {
		s.Raced = raced
		return zigcheck.Event{Event: kind, Worker: worker, Reason: reason, Spans: s, Duration: duration}
	}
	tr := zigcheck.Trace{Actions: map[string]zigcheck.Event{
		"part0": event("local", "", "", false, zigcheck.Spans{Compile: 400, Restore: 100}, 500),
		"part1": event("local", "", "finished before b", true, zigcheck.Spans{Start: 200, Schedule: 100, Compile: 300}, 600),
		"part2": event("remote", "b", "", true, zigcheck.Spans{Start: 300, Lookup: 100, Schedule: 100, Compile: 300}, 700),
		"part3": event("remote", "a", "", false, zigcheck.Spans{Start: 900}, 100),
	}, Overtaken: make([]zigcheck.Event, 1)}
	c, err := countShare(tr, 4, 2, []string{"a", "b"}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	// The client compiles from 0 to 400 and from 500 to 800 ms. Jobs wait
	// from 200 to 300 and from 400 to 500 ms.
	want := shareCounts{Results: []int{1, 1}, WorkerCacheHits: []int{0, 0}, Client: 2, Raced: 2, ClientWon: 1, SharePct: 50, Slots: 2, ClientBusyPct: 35, WaitingPct: 20, PeakClient: 1}
	if fmt.Sprint(*c) != fmt.Sprint(want) {
		t.Fatalf("got  %+v\nwant %+v", *c, want)
	}
	tr.Overtaken = nil
	if _, err := countShare(tr, 4, 2, []string{"a", "b"}, time.Second); err == nil {
		t.Fatal("accepted a client win without the worker attempt it ended")
	}
}

func TestShareOrder(t *testing.T) {
	seeds := map[uint64]bool{shareSeed(0, 0): true}
	for block := 1; block <= 5; block++ {
		order := shareOrder(block)
		if order[0] != shareRoutes[block-1] || len(order) != len(shareRoutes) {
			t.Fatal(block, order)
		}
		for i := range order {
			seed := shareSeed(block, i)
			if seeds[seed] || seed%97 != shareSeed(0, 0)%97 {
				t.Fatal("seeds must be new and give the same program exits")
			}
			seeds[seed] = true
		}
	}
}

// machineLoads reads one-minute load averages and changes nothing.
func machineLoads(ctx context.Context, c fleet.Config, live bool) ([]string, error) {
	data, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return nil, err
	}
	loads := []string{strings.Fields(string(data))[0]}
	if !live {
		return loads, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for _, name := range c.Workers {
		out, err := exec.CommandContext(ctx, c.Sortie, "exec", name, "--", "cat /proc/loadavg").Output()
		load, _, _ := strings.Cut(strings.TrimSpace(string(out)), " ")
		if err != nil || load == "" {
			load = "unknown"
		}
		loads = append(loads, load)
	}
	return loads, nil
}

// TestWorkerShare runs one block of docs/designs/scheduling-experiments.md.
func TestWorkerShare(t *testing.T) {
	if *shareDir == "" {
		t.Skip("opt in with -share-dir")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	root, err := filepath.Abs(*shareDir)
	must(err)
	gust, err := absolute(*shareGust)
	must(err)
	zig, err := absolute("zig")
	must(err)
	version, err := exec.CommandContext(t.Context(), gust, "version").Output()
	must(err)
	cfg, err := zigcheck.Configuration(*shareLive, "")
	must(err)
	if *shareLive {
		if len(cfg.Workers) != 4 || cfg.Via != "" || cfg.Provider != "" && cfg.Provider != "sortie" || cfg.Route != "" || cfg.LocalJobs != 0 || cfg.WorkerSlots != 0 {
			t.Fatal("expected four directly reached Sortie workers with default routing and slots")
		}
		if cfg.Sortie == "" {
			cfg.Sortie = "sortie"
		}
	}
	dir, err := os.MkdirTemp(root, "work-")
	must(err)
	defer os.RemoveAll(dir)
	must(zigcheck.Setup(dir, zig))
	runtime, err := os.MkdirTemp("", "gs-")
	must(err)
	defer os.RemoveAll(runtime)
	env, err := zigcheck.Environment(dir, zig, runtime, "store", cfg, *shareLive, false)
	must(err)
	env = defaultEnvironment(env)
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, gust, "workers", "disconnect")
		cmd.Env = env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("closing worker sessions: %v %s", err, out)
		}
	}()
	open := func(name string) *os.File {
		f, err := os.OpenFile(filepath.Join(root, name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		must(err)
		t.Cleanup(func() { f.Close() })
		return f
	}
	journal, jobs := json.NewEncoder(open("builds.jsonl")), csv.NewWriter(open("jobs.csv"))
	var watch observers
	if *shareLive {
		watch.open(t, root, cfg, *liveSize)
	}
	slots := cfg.Slots()

	build := func(route string, seed uint64) map[string][32]byte {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
		defer cancel()
		checkout, err := os.MkdirTemp(dir, route+"-")
		must(err)
		defer os.RemoveAll(checkout)
		s := suite{options: options{size: *liveSize, seed: seed, zig: zig, gust: gust}, root: dir, dir: filepath.Join(checkout, "project"),
			env: append(slices.Clone(env), "GUST_CACHE_DIR="+filepath.Join(checkout, "store"))}
		_, err = generate(ctx, s.dir, zig, s.env, s.size, seed)
		must(err)
		must(writeTypedPrograms(s.dir, s.size, seed, *liveFields))
		args := []string{"build", "-Doptimize=small"}
		if n, ok := strings.CutPrefix(route, "j"); ok {
			args = append(args, "-j"+n)
		}
		cmd := s.command(ctx, zig, args...)
		switch route {
		case "plain", "reference":
		case "off":
			cmd = s.command(ctx, gust, append([]string{"--local", "--trace=json", "zig"}, args...)...)
		default:
			cmd = s.command(ctx, gust, append([]string{"--trace=json", "zig"}, args...)...)
		}
		b := shareBuild{Block: *shareBlock, Route: route, Live: *shareLive, Programs: s.size, Fields: *liveFields + 2, Seed: seed, Gust: strings.TrimSpace(string(version))}
		b.LoadBefore, err = machineLoads(ctx, cfg, *shareLive)
		must(err)
		var raw []byte
		var elapsed time.Duration
		if *shareLive {
			var r instrumented
			raw, elapsed, err = watch.run(t, cmd, open("samples.jsonl"), &r)
			b.Windows = r.Windows
		} else {
			start := time.Now()
			raw, err = cmd.CombinedOutput()
			elapsed = time.Since(start)
		}
		if cmd.ProcessState == nil {
			t.Fatal(err)
		}
		o := resourceSample(*shareBlock, seed, route, elapsed, cmd.ProcessState)
		b.WallUS, b.CPUUS, b.PeakKiB, b.InBlocks, b.OutBlocks, b.Exit = o.WallUS, o.CPUUS, o.PeakKiB, o.InBlocks, o.OutBlocks, cmd.ProcessState.ExitCode()
		must(journal.Encode(b))
		if err != nil {
			t.Fatalf("%s: %v\n%.2000s", route, err, raw)
		}
		b.LoadAfter, err = machineLoads(ctx, cfg, *shareLive)
		must(err)
		files, err := s.outputs(ctx, phase{name: route})
		must(err)
		if route != "plain" && route != "reference" {
			tr, err := zigcheck.Parse(raw)
			must(err)
			b.shareCounts, err = countShare(tr, s.size, slots, cfg.Workers, elapsed)
			must(err)
			must(jobs.WriteAll(shareRows(*shareBlock, route, tr, s.size, cfg.Workers)))
			t.Logf("block=%d route=%s %.1fs share=%.2f%% %+v", *shareBlock, route, elapsed.Seconds(), b.SharePct, *b.shareCounts)
		} else {
			t.Logf("block=%d route=%s %.1fs", *shareBlock, route, elapsed.Seconds())
		}
		b.Windows, b.Verified = nil, true
		must(journal.Encode(b))
		return files
	}
	for i, route := range shareOrder(*shareBlock) {
		seed := shareSeed(*shareBlock, i)
		files := build(route, seed)
		if route != "plain" && !maps.Equal(files, build("reference", seed)) {
			t.Fatalf("%s differs from plain Zig", route)
		}
	}
}

var shareHeader = strings.Split("block,route,program,event,worker,raced,client_won,cached,start_ms,ready_jobs,scan_ms,lookup_ms,schedule_ms,connect_ms,send_ms,stage_ms,queue_ms,compile_ms,receive_ms,restore_ms,duration_ms", ",")

// shareRows lists accepted jobs, then the worker attempts they ended.
func shareRows(block int, route string, tr zigcheck.Trace, size int, workers []string) [][]string {
	var rows [][]string
	add := func(program string, e zigcheck.Event) {
		won := strings.HasPrefix(e.Reason, "finished before ")
		name := e.Worker
		if won {
			name = strings.TrimPrefix(e.Reason, "finished before ")
		}
		worker := ""
		if i := slices.Index(workers, name); i >= 0 {
			worker = strconv.Itoa(i + 1)
		}
		row := []string{strconv.Itoa(block), route, program, e.Event, worker, strconv.FormatBool(e.Raced), strconv.FormatBool(won), strconv.FormatBool(e.Cached)}
		for _, v := range []int64{e.Start, int64(e.Ready), e.Scan, e.Lookup, e.Schedule, e.Connect, e.Send, e.Stage, e.Queue, e.Compile, e.Receive, e.Restore, e.Duration} {
			row = append(row, strconv.FormatInt(v, 10))
		}
		rows = append(rows, row)
	}
	for _, name := range programs(size) {
		if e, ok := tr.Actions[name]; ok {
			add(strings.TrimPrefix(name, "part"), e)
		}
	}
	for _, e := range tr.Overtaken {
		add("", e)
	}
	return rows
}

func TestShareRows(t *testing.T) {
	tr := zigcheck.Trace{Actions: map[string]zigcheck.Event{"part0": {Event: "local", Reason: "finished before b"}}, Overtaken: []zigcheck.Event{{Event: "overtaken", Worker: "b"}}}
	rows := shareRows(1, "auto", tr, 1, []string{"a", "b"})
	if len(rows) != 2 || len(rows[0]) != len(shareHeader) || rows[0][4] != "2" || rows[0][6] != "true" || rows[1][4] != "2" || rows[1][2] != "" {
		t.Fatal(rows)
	}
}
