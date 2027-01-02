package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gust/internal/fleet"
	"gust/scripts/internal/zigcheck"
)

var shareDir = flag.String("share-dir", "", "existing private directory for the worker share measurements")
var shareGust = flag.String("share-gust", "../../bin/gust", "Gust binary to measure")
var shareBlock = flag.Int("share-block", 0, "block number, or 0 for the pilot")
var sharePosition = flag.Int("share-position", -1, "run only this route of the block, counted from 0")
var shareQueue = flag.String("share-queue", "", "command that waits for this machine and runs its arguments, with --exclusive for a timed build")
var shareLive = flag.Bool("share-live", false, "use the four enrolled workers, otherwise same-host stand-ins")

// The order of block 1. Blocks 2 and 3 start one route further along each.
var shareRoutes = []string{"plain", "off", "auto", "j64", "j128"}
var shareBlocks = []int{0, 30, 10, 1, 2, 3, 11, 41, 42, 43, 44, 51, 52, 53, 54}

// sharePlan returns the routes, workers and programs of a block. Blocks 0 and
// 10 are pilots, 1 to 3 the primary comparison and the rest vary the workers.
func sharePlan(block int) (routes []string, workers, programs int) {
	switch {
	case block == 0 || block == 30: // 30 repeats the disturbed pilot 0
		return []string{"auto"}, 1, 1024
	case block == 10:
		return []string{"auto"}, 4, 1024
	case block == 11: // stopped after its first route
		return []string{"off", "auto", "j40", "j80"}, 1, 1024
	case block < 10:
		i := block - 1
		return slices.Concat(shareRoutes[i:], shareRoutes[:i]), 4, 1024
	}
	n := []int{22, 16, 4, 1}[block%10-1]
	programs = 1024
	if n > 4 {
		programs = 4096
	}
	routes = []string{"off", "auto", fmt.Sprintf("j%d", 32+4*n), fmt.Sprintf("j%d", 32+8*n), fmt.Sprintf("j%d", 2*(32+8*n))}
	if block > 50 {
		slices.Reverse(routes)
	}
	return routes, n, programs
}

func shareSeed(block, position int) uint64 {
	return 900_000_000 + 97*uint64(block*len(shareRoutes)+position)
}

// shareBuild is saved twice, once before and once after its outputs pass.
type shareBuild struct {
	Block    int
	Route    string // "reference" is plain Zig on the seed of the Gust build before it
	Live     bool
	Workers  int
	Programs int
	Fields   int
	Seed     uint64
	Gust     string
	Verified bool
	Exit     int
	// Other work could run at the same time, so this build has no usable times.
	Shared bool `json:",omitempty"`
	// One load average per machine, client first.
	LoadBefore, LoadAfter                       []string
	WallUS, CPUUS, PeakKiB, InBlocks, OutBlocks int64
	// The whole client side of the build, sampled every 200 ms. Zero is unknown.
	PeakMemoryMiB, PeakTasks int64
	*shareCounts
	Windows []interval `json:",omitempty"`
}

// shareCounts covers the numbered programs only.
type shareCounts struct {
	Results, WorkerCacheHits                []int // accepted from each worker
	Client, Raced, ClientWon, Retries, Pass int
	Unavailable                             int // workers that could not be opened
	SharePct                                float64
	Slots                                   int     // client compiler slots
	ClientBusyPct                           float64 // accepted client compilations over all client slots
	WaitingPct                              float64 // part of the build with at least one job waiting for a slot
	PeakClient                              int     // accepted client compilations running together
	WorkerCompileMS                         int64   // on workers, including attempts the client finished first
	ClientCPUMS, LostClientCPUMS            int64   // client compilers in total, and for copies that a worker finished first
	LostWorkerMS                            int64   // worker compile time for attempts the client finished first
	Sent, Received, WireSent, WireReceived  int64   // accepted worker jobs, bytes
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
		c.ClientCPUMS += e.CPU
		if e.Event == "remote" {
			c.LostClientCPUMS += e.CPU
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
			c.WorkerCompileMS += e.Compile
		}
		c.Sent, c.Received, c.WireSent, c.WireReceived = c.Sent+e.Sent, c.Received+e.Received, c.WireSent+e.WireSent, c.WireReceived+e.WireReceived
	}
	// Supporting jobs can be overtaken as well.
	if len(tr.Overtaken) < c.ClientWon || c.ClientWon > c.Raced {
		return nil, fmt.Errorf("%d client wins among %d races with %d ended worker attempts", c.ClientWon, c.Raced, len(tr.Overtaken))
	}
	for _, e := range tr.Overtaken {
		c.WorkerCompileMS += e.Compile
		c.LostWorkerMS += e.Compile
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
		"part2": event("remote", "b", "", true, zigcheck.Spans{Start: 300, Lookup: 100, Schedule: 100, Compile: 300, CPU: 40}, 700),
		"part3": event("remote", "a", "", false, zigcheck.Spans{Start: 900}, 100),
	}, Overtaken: make([]zigcheck.Event, 1)}
	c, err := countShare(tr, 4, 2, []string{"a", "b"}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	// The client compiles from 0 to 400 and from 500 to 800 ms. Jobs wait
	// from 200 to 300 and from 400 to 500 ms.
	want := shareCounts{Results: []int{1, 1}, WorkerCacheHits: []int{0, 0}, Client: 2, Raced: 2, ClientWon: 1, SharePct: 50, Slots: 2, ClientBusyPct: 35, WaitingPct: 20, PeakClient: 1, WorkerCompileMS: 300, ClientCPUMS: 40, LostClientCPUMS: 40}
	if fmt.Sprint(*c) != fmt.Sprint(want) {
		t.Fatalf("got  %+v\nwant %+v", *c, want)
	}
	tr.Overtaken = nil
	if _, err := countShare(tr, 4, 2, []string{"a", "b"}, time.Second); err == nil {
		t.Fatal("accepted a client win without the worker attempt it ended")
	}
}

func TestShareOrder(t *testing.T) {
	seeds := map[uint64]bool{}
	for _, block := range shareBlocks {
		routes, _, _ := sharePlan(block)
		for i := range routes {
			seed := shareSeed(block, i)
			if seeds[seed] || seed%97 != shareSeed(0, 0)%97 {
				t.Fatal("seeds must be new and give the same program exits")
			}
			seeds[seed] = true
		}
	}
}

// The published manifest must describe what the runner does.
func TestShareManifest(t *testing.T) {
	data, err := os.ReadFile("../../docs/reports/worker-share/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Blocks []struct {
			Block, Workers, Programs int
			Routes                   []string
			Seeds                    []uint64
		}
	}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	if len(m.Blocks) != len(shareBlocks) {
		t.Fatalf("%d blocks, want %d", len(m.Blocks), len(shareBlocks))
	}
	for i, block := range shareBlocks {
		b := m.Blocks[i]
		routes, workers, size := sharePlan(block)
		seeds := make([]uint64, len(routes))
		for j := range seeds {
			seeds[j] = shareSeed(block, j)
		}
		if b.Block != block || b.Workers != workers || b.Programs != size || !slices.Equal(b.Routes, routes) || !slices.Equal(b.Seeds, seeds) {
			t.Errorf("manifest has %+v, the runner uses block %d with %d workers, %d programs, %v and seeds %v", b, block, workers, size, routes, seeds)
		}
	}
}

// waitTurn holds a place in the machine's queue until release is called. The
// queue command runs a child that does nothing but wait for that.
func waitTurn(ctx context.Context, queue string, exclusive bool) (release func() error, err error) {
	if queue == "" {
		return func() error { return nil }, nil
	}
	args := []string{"sh", "-c", "echo ready; read -r _ || :"}
	if exclusive {
		args = slices.Insert(args, 0, "--exclusive")
	}
	cmd := exec.CommandContext(ctx, queue, args...)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	if line, err := bufio.NewReader(out).ReadString('\n'); line != "ready\n" {
		return nil, errors.Join(fmt.Errorf("the queue ended early: %q", line), err, in.Close(), cmd.Wait())
	}
	return func() error { return errors.Join(in.Close(), cmd.Wait()) }, nil
}

func TestWaitTurn(t *testing.T) {
	dir := t.TempDir()
	queue, log := filepath.Join(dir, "queue"), filepath.Join(dir, "log")
	script := fmt.Sprintf("#!/bin/sh\necho \"in $1\" >>%[1]s\n[ \"$1\" = --exclusive ] && shift\n\"$@\"\necho out >>%[1]s\n", log)
	if err := os.WriteFile(queue, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, exclusive := range []bool{true, false} {
		release, err := waitTurn(t.Context(), queue, exclusive)
		if err != nil {
			t.Fatal(err)
		}
		held, _ := os.ReadFile(log)
		if strings.HasSuffix(string(held), "out\n") {
			t.Fatal("left the queue before release")
		}
		if err := release(); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := os.ReadFile(log); string(got) != "in --exclusive\nout\nin sh\nout\n" {
		t.Fatalf("%q", got)
	}
	if _, err := waitTurn(t.Context(), "false", true); err == nil {
		t.Fatal("accepted a queue that never let the build in")
	}
}

// withoutUnavailable counts workers that Gust continued without. The strict
// trace parser accepts none, but a fleet run has to record them.
func withoutUnavailable(raw []byte) ([]byte, int) {
	var kept []byte
	lost := 0
	for line := range bytes.Lines(raw) {
		if bytes.HasPrefix(line, []byte(`{"event":"unavailable"`)) {
			lost++
			continue
		}
		kept = append(kept, line...)
	}
	return kept, lost
}

func TestWithoutUnavailable(t *testing.T) {
	kept, lost := withoutUnavailable([]byte("{\"event\":\"local\"}\n{\"event\":\"unavailable\",\"worker\":\"a\"}\nnote\n"))
	if lost != 1 || string(kept) != "{\"event\":\"local\"}\nnote\n" {
		t.Fatalf("%d %q", lost, kept)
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
	remote := make([]string, len(c.Workers))
	var group sync.WaitGroup
	for i, name := range c.Workers {
		group.Go(func() {
			out, err := exec.CommandContext(ctx, c.Sortie, "exec", name, "--", "cat /proc/loadavg").Output()
			remote[i], _, _ = strings.Cut(strings.TrimSpace(string(out)), " ")
			if err != nil || remote[i] == "" {
				remote[i] = "unknown"
			}
		})
	}
	group.Wait()
	return append(loads, remote...), nil
}

// watchClient samples the control group that scripts/headless.sh creates for
// the whole test. It contains the build, its compilers and worker connections.
func watchClient(ctx context.Context) func() (memoryMiB, tasks int64) {
	group, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return func() (int64, int64) { return 0, 0 }
	}
	_, path, _ := strings.Cut(strings.TrimSpace(string(group)), "::")
	dir := filepath.Join("/sys/fs/cgroup", path)
	ctx, cancel := context.WithCancel(ctx)
	var memory, tasks int64
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			stat, _ := os.ReadFile(filepath.Join(dir, "memory.stat"))
			for line := range strings.Lines(string(stat)) {
				if text, ok := strings.CutPrefix(line, "anon "); ok {
					n, _ := strconv.ParseInt(strings.TrimSpace(text), 10, 64)
					memory = max(memory, n>>20)
				}
			}
			pids, _ := os.ReadFile(filepath.Join(dir, "pids.current"))
			n, _ := strconv.ParseInt(strings.TrimSpace(string(pids)), 10, 64)
			tasks = max(tasks, n)
			select {
			case <-ctx.Done():
			case <-time.After(200 * time.Millisecond):
			}
		}
	}()
	return func() (int64, int64) { cancel(); <-done; return memory, tasks }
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
	if !slices.Contains(shareBlocks, *shareBlock) {
		t.Fatalf("no block %d in the manifest", *shareBlock)
	}
	routes, workers, size := sharePlan(*shareBlock)
	if *sharePosition >= len(routes) {
		t.Fatalf("block %d has %d routes", *shareBlock, len(routes))
	}
	if !*shareLive {
		size = *liveSize // Stand-in workers check the runner, usually on fewer programs.
	}
	cfg, err := zigcheck.Configuration(false, "")
	must(err)
	if *shareLive {
		cfg, err = fleet.Load("", "")
		must(err)
		if len(cfg.Workers) != workers || strings.HasPrefix(cfg.Workers[0], "[") || cfg.Via != "" || cfg.Provider != "" && cfg.Provider != "sortie" || cfg.Route != "" || cfg.LocalJobs != 0 || cfg.WorkerSlots != 0 {
			t.Fatalf("block %d needs %d directly reached Sortie workers, listed by name, with default routing and slots", *shareBlock, workers)
		}
		if cfg.Sortie == "" {
			cfg.Sortie = "sortie"
		}
	}
	workers = len(cfg.Workers)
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
	// Gust keeps sessions open. Close them so that every build connects again.
	disconnect := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, gust, "workers", "disconnect")
		cmd.Env = env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("closing worker sessions: %v %s", err, out)
		}
	}
	defer disconnect()
	open := func(name string) *os.File {
		f, err := os.OpenFile(filepath.Join(root, name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		must(err)
		t.Cleanup(func() { f.Close() })
		return f
	}
	journal, jobs := json.NewEncoder(open("builds.jsonl")), csv.NewWriter(open("jobs.csv"))
	seen := cfg
	if workers > 4 {
		seen.Workers = nil // Sample the client only.
	}
	turn := func(exclusive bool) func() {
		release, err := waitTurn(t.Context(), *shareQueue, exclusive)
		must(err)
		return func() { must(release()) }
	}
	slots := cfg.Slots()

	// Only a timed build runs alone. Its reference and the checks of the
	// outputs share the machine with other work.
	build := func(route string, seed uint64) map[string][32]byte {
		timed := route != "reference"
		checkout, err := os.MkdirTemp(dir, route+"-")
		must(err)
		defer os.RemoveAll(checkout)
		s := suite{options: options{size: size, seed: seed, zig: zig, gust: gust}, root: dir, dir: filepath.Join(checkout, "project"),
			env: append(slices.Clone(env), "GUST_CACHE_DIR="+filepath.Join(checkout, "store"))}
		_, err = generate(t.Context(), s.dir, zig, s.env, s.size, seed)
		must(err)
		must(writeTypedPrograms(s.dir, s.size, seed, *liveFields))
		release := turn(timed)
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
		defer cancel()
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
		b := shareBuild{Block: *shareBlock, Route: route, Live: *shareLive, Workers: workers, Programs: s.size, Fields: *liveFields + 2, Seed: seed, Gust: strings.TrimSpace(string(version))}
		b.Shared = !timed && *shareQueue != ""
		b.LoadBefore, err = machineLoads(ctx, cfg, *shareLive)
		must(err)
		var raw []byte
		var elapsed time.Duration
		peaks := watchClient(ctx)
		if *shareLive && timed {
			var watch observers
			watch.open(t, root, seen, size)
			var r instrumented
			raw, elapsed, err = watch.run(t, cmd, open("samples.jsonl"), &r)
			b.Windows = r.Windows
			watch.close()
		} else {
			start := time.Now()
			raw, err = cmd.CombinedOutput()
			elapsed = time.Since(start)
		}
		b.PeakMemoryMiB, b.PeakTasks = peaks()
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
		if timed {
			disconnect()
			release()
			release = turn(false)
		}
		checking, stop := context.WithTimeout(t.Context(), 10*time.Minute)
		defer stop()
		files, err := s.outputs(checking, phase{name: route})
		must(err)
		release()
		if route != "plain" && route != "reference" {
			must(os.WriteFile(filepath.Join(root, fmt.Sprintf("trace-%d-%s.log", *shareBlock, route)), raw, 0o600))
			trace, lost := withoutUnavailable(raw)
			tr, err := zigcheck.Parse(trace)
			must(err)
			b.shareCounts, err = countShare(tr, s.size, slots, cfg.Workers, elapsed)
			must(err)
			b.Unavailable = lost
			must(jobs.WriteAll(shareRows(*shareBlock, route, tr, s.size, cfg.Workers)))
			t.Logf("block=%d route=%s %.1fs share=%.2f%% %+v", *shareBlock, route, elapsed.Seconds(), b.SharePct, *b.shareCounts)
		} else {
			t.Logf("block=%d route=%s %.1fs", *shareBlock, route, elapsed.Seconds())
		}
		b.Windows, b.Verified = nil, true
		must(journal.Encode(b))
		return files
	}
	for i, route := range routes {
		if *sharePosition >= 0 && i != *sharePosition {
			continue
		}
		seed := shareSeed(*shareBlock, i)
		files := build(route, seed)
		if route != "plain" && !maps.Equal(files, build("reference", seed)) {
			t.Fatalf("%s differs from plain Zig", route)
		}
	}
}

var shareHeader = strings.Split("block,route,program,event,worker,raced,client_won,cached,start_ms,ready_jobs,scan_ms,lookup_ms,schedule_ms,connect_ms,send_ms,stage_ms,queue_ms,compile_ms,receive_ms,restore_ms,duration_ms,race_after_ms,client_cpu_ms", ",")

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
		for _, v := range []int64{e.Start, int64(e.Ready), e.Scan, e.Lookup, e.Schedule, e.Connect, e.Send, e.Stage, e.Queue, e.Compile, e.Receive, e.Restore, e.Duration, e.After, e.CPU} {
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
		add(strings.TrimPrefix(e.Name, "part"), e)
	}
	return rows
}

func TestShareRows(t *testing.T) {
	tr := zigcheck.Trace{Actions: map[string]zigcheck.Event{"part0": {Event: "local", Reason: "finished before b"}}, Overtaken: []zigcheck.Event{{Event: "overtaken", Name: "part0", Worker: "b"}}}
	rows := shareRows(1, "auto", tr, 1, []string{"a", "b"})
	if len(rows) != 2 || len(rows[0]) != len(shareHeader) || rows[0][4] != "2" || rows[0][6] != "true" || rows[1][4] != "2" || rows[1][2] != "0" {
		t.Fatal(rows)
	}
}
