package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"gust/internal/fleet"
	"gust/scripts/internal/zigcheck"
)

var sustainedRoot = flag.String("sustained-pilot", "", "private directory with baseline and candidate binary trees")

// One character per numbered program in numeric order. Keep the six supporting
// actions in the totals but never count them towards the work share.
type workScreen struct {
	observation
	Placement      string
	LocalOvertakes int
}

// L and H denote a new and a cached client result respectively. Digits
// 1–4 are worker compilations. Letters a–d mark hits on submission and
// A–D mark hits through a verified directory lookup on the same workers.
func placement(tr zigcheck.Trace, size int, workers []string, phase string) (string, int, error) {
	if phase != "first" && phase != "fresh" && phase != "clean" {
		return "", 0, fmt.Errorf("unknown placement phase %q", phase)
	}
	if len(workers) != 4 || len(tr.Actions) != size+6 || len(tr.Retries)+len(tr.Passes) != 0 {
		return "", 0, fmt.Errorf("expected four workers, the complete graph and no retries or passes")
	}
	for _, name := range []string{"generator", "fixed", "dynamic", "capp", "consumer", "computed"} {
		if _, ok := tr.Actions[name]; !ok {
			return "", 0, fmt.Errorf("missing %s", name)
		}
	}
	var out strings.Builder
	overtakes := 0
	for _, name := range programs(size) {
		e := tr.Actions[name]
		if e.Command != "build-exe" || (phase == "first" && e.Cached) || (phase == "clean") != (e.Event == "hit") ||
			e.Event != "remote" && (e.Cached != (e.Event == "hit") || e.Discovered || e.Worker != "") {
			return "", 0, fmt.Errorf("unexpected %s result for %s", phase, name)
		}
		switch e.Event {
		case "hit":
			out.WriteByte('H')
		case "local":
			out.WriteByte('L')
			if worker, ok := strings.CutPrefix(e.Reason, "finished before "); ok {
				if !slices.Contains(workers, worker) {
					return "", 0, fmt.Errorf("unregistered race")
				}
				overtakes++
			}
		case "remote":
			i := slices.Index(workers, e.Worker)
			if i < 0 || e.Discovered && !e.Cached {
				return "", 0, fmt.Errorf("invalid worker result")
			}
			base := byte('1')
			if e.Discovered {
				base = 'A'
			} else if e.Cached {
				base = 'a'
			}
			out.WriteByte(base + byte(i))
		default:
			return "", 0, fmt.Errorf("invalid placement for %s", name)
		}
	}
	return out.String(), overtakes, nil
}

func (s workScreen) qualifies() bool {
	e := s.Automatic
	if e == nil || e.Mode != "default" || e.Programs <= 0 || len(s.Placement) != e.Programs ||
		s.Passes+s.Retries+s.ClientHits != 0 || s.checkCounts() != nil {
		return false
	}
	local := strings.Count(s.Placement, "L")
	if local > s.LocalCompiles || 4*(e.Programs-local) < e.Programs {
		return false
	}
	total := local
	for i, c := range e.Compiles {
		n := strings.Count(s.Placement, string(rune('1'+i)))
		if n == 0 || n > c {
			return false
		}
		total += n
	}
	return total == e.Programs
}

func TestWorkScreen(t *testing.T) {
	const valid = "1234LLLLLLLLLLLL"
	example := func() workScreen {
		return workScreen{Placement: valid, observation: observation{
			Phase: "first", WallUS: 1, Workers: 4, Requested: 4, RemoteCompiles: 4,
			LocalCompiles: 18, WireSent: 1, WireReceived: 1,
			Automatic: &automaticEvidence{Programs: 16, Mode: "default", Compiles: [4]int{1, 1, 1, 1}},
		}}
	}
	if !example().qualifies() {
		t.Fatal("exactly one quarter on four VMs should pass")
	}
	for name, change := range map[string]func(*workScreen){
		"below quarter": func(s *workScreen) { s.Automatic.Programs++; s.Placement += "L"; s.LocalCompiles++ },
		"only three": func(s *workScreen) {
			s.Automatic.Compiles = [4]int{1, 1, 2, 0}
			s.Placement = "1233" + valid[4:]
			s.Workers--
		},
		"supporting action": func(s *workScreen) { s.Placement = "123L" + valid[4:] },
		"hit": func(s *workScreen) {
			s.WorkerHits++
			s.RemoteCompiles--
			s.Automatic.Compiles[1]--
			s.Automatic.Hits[1]++
		},
		"retry":      func(s *workScreen) { s.Retries++ },
		"diagnostic": func(s *workScreen) { s.Automatic.Mode = "j64" },
		"unknown":    func(s *workScreen) { s.Placement = "X" + valid[1:] },
		"short":      func(s *workScreen) { s.Placement = valid[:15] },
	} {
		s := example()
		change(&s)
		if s.qualifies() {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestNumberedPlacement(t *testing.T) {
	names := []string{"gust-a", "gust-b", "gust-c", "gust-d"}
	actions := map[string]zigcheck.Event{"generator": {}, "fixed": {}, "dynamic": {}, "capp": {}, "computed": {}, "consumer": {},
		"part0": {Event: "local", Command: "build-exe", Reason: "finished before gust-a"},
		"part1": {Event: "remote", Worker: names[2], Command: "build-exe"}}
	tr := zigcheck.Trace{Actions: actions}
	if p, o, err := placement(tr, 2, names, "first"); err != nil || p != "L3" || o != 1 {
		t.Fatal(p, o, err)
	}
	for _, bad := range []zigcheck.Event{
		{Event: "remote", Worker: names[2], Command: "build-exe", Cached: true},
		{Event: "remote", Worker: "gust-other", Command: "build-exe"},
		{Event: "hit", Command: "build-exe"},
		{Event: "local", Command: "build-lib"},
		{Event: "local", Command: "build-exe", Reason: "finished before guest"},
	} {
		actions["part1"] = bad
		if _, _, err := placement(tr, 2, names, "first"); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func screenBuild(t *testing.T, root, binary string, cfg fleet.Config, e automaticEvidence, trial int, seed uint64) workScreen {
	return measuredBuild(t, root, binary, cfg, e, trial, seed, nil, nil)
}

func measuredBuild(t *testing.T, root, binary string, cfg fleet.Config, e automaticEvidence, trial int, seed uint64, runMeasured func(*exec.Cmd) ([]byte, time.Duration, error), detail *instrumented) workScreen {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	dir, err := os.MkdirTemp(root, "graph-")
	must(err)
	defer os.RemoveAll(dir)
	run, err := os.MkdirTemp("", "gs-")
	must(err)
	defer os.RemoveAll(run)
	zig, err := absolute("zig")
	must(err)
	must(zigcheck.Setup(dir, zig))
	env, err := zigcheck.Environment(dir, zig, run, "store", cfg, true, false)
	must(err)
	env = defaultEnvironment(env)
	args := []string{"build", "-Doptimize=small"}
	must(checkDefaults(env, args))
	if detail != nil {
		args, err = loadArgs(*liveOptimization)
		must(err)
	}
	if e.Mode == "j64" {
		args = append(args, "-j64")
	}
	s := suite{options: options{size: e.Programs, seed: seed, zig: zig, gust: binary}, root: dir, env: env}
	defer func() {
		s.dir = dir
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := s.command(ctx, binary, "workers", "disconnect").Run(); err != nil {
			t.Errorf("closing private sessions: %v", err)
		}
	}()
	var reference map[string][32]byte
	var row workScreen
	steps := []string{"plain", "first"}
	if detail != nil {
		steps = []string{"plain", "historical", "local", "first"}
		if detail.replay != nil {
			steps = []string{"plain", "local", "fresh", "clean"}
		}
	}
	for _, name := range steps {
		t.Logf("programs=%d mode=%s arm=%s step=%s", e.Programs, e.Mode, e.Arm, name)
		limit := 10 * time.Minute
		if runMeasured != nil {
			limit += time.Duration(s.size) * time.Second / 5
		}
		ctx, cancel := context.WithTimeout(t.Context(), limit)
		defer cancel()
		if name == "clean" {
			// Keep the fresh checkout, Gust store and global toolchain cache.
			if s.dir != filepath.Join(dir, "fresh") {
				t.Fatal("expected the private rebuild checkout")
			}
			for _, item := range []string{".zig-cache", "zig-out"} {
				must(os.RemoveAll(filepath.Join(s.dir, item)))
			}
		} else {
			s.dir = filepath.Join(dir, name)
			s.env = append(slices.Clone(env), "GUST_CACHE_DIR="+filepath.Join(dir, "cache-"+name))
			_, err = generate(ctx, s.dir, zig, env, s.size, seed)
			must(err)
			if detail != nil {
				must(writeRecords(s.dir, s.size, seed, *liveFields, *liveRecords))
			} else {
				must(writeJSONPrograms(s.dir, s.size, seed))
			}
		}
		cmd := s.command(ctx, zig, args...)
		switch name {
		case "historical":
			cmd = s.command(ctx, filepath.Join(root, "historical", "bin", "gust"), append([]string{"--trace", "zig"}, args...)...)
		case "local":
			cmd = s.command(ctx, binary, append([]string{"--local", "--trace=json", "zig"}, args...)...)
		case "first", "fresh", "clean":
			cmd = s.command(ctx, binary, append([]string{"--trace=json", "zig"}, args...)...)
		}
		if name == "fresh" && detail.copies != nil {
			snapshot, err := detail.copies.inspect(trial, seed, e.Arm)
			if err != nil {
				must(detail.save(struct{ Incomplete string }{e.Arm}))
				t.Fatal(err)
			}
			must(detail.save(snapshot))
		}
		var raw []byte
		var elapsed time.Duration
		if runMeasured != nil {
			detail.Windows = nil
			raw, elapsed, err = runMeasured(cmd)
			if cmd.ProcessState != nil {
				must(detail.capture(resourceSample(trial, seed, name, elapsed, cmd.ProcessState), cmd.ProcessState.ExitCode()))
				t.Logf("%s captured in %.3fs before verification", name, elapsed.Seconds())
			}
		} else {
			start := time.Now()
			raw, err = cmd.CombinedOutput()
			elapsed = time.Since(start)
		}
		if err != nil {
			t.Fatalf("%s: %v\n%s", name, err, raw)
		}
		files, err := s.outputs(ctx, phase{name: name})
		must(err)
		if name == "plain" {
			reference = files
			if detail != nil {
				must(detail.verify(name))
			}
			must(os.RemoveAll(s.dir))
			continue
		}
		if !maps.Equal(reference, files) {
			t.Fatal("different installed files from plain Zig")
		}
		if name == "historical" || name == "local" {
			if name == "local" {
				var local observation
				must(local.count(raw, cfg.Workers))
				if local.RemoteCompiles+local.ClientHits+local.WorkerHits+local.Retries+local.Passes != 0 || local.LocalCompiles != s.size+6 {
					t.Fatalf("unexpected local trace %+v", local)
				}
				if detail.copies != nil {
					trace, err := zigcheck.Parse(raw)
					must(err)
					must(detail.copies.prepare(trace, reference, s.size))
				}
			}
			must(detail.verify(name))
			must(os.RemoveAll(s.dir))
			must(os.RemoveAll(filepath.Join(dir, "cache-"+name)))
			continue
		}
		row = workScreen{observation: resourceSample(trial, seed, name, elapsed, cmd.ProcessState)}
		info := e
		row.Automatic = &info
		must(row.count(raw, cfg.Workers))
		must(row.checkCounts())
		trace, err := zigcheck.Parse(raw)
		must(err)
		row.Placement, row.LocalOvertakes, err = placement(trace, s.size, cfg.Workers, name)
		must(err)
		if detail != nil && detail.replay != nil {
			must(detail.save(row))
			if name == "fresh" && detail.copies != nil {
				must(detail.copies.match(trace))
			}
			if name == "clean" && (row.ClientHits != s.size+6 || row.Requested != 0 || row.DirectoryRequests != 0) {
				t.Fatal("retained Gust results did not restore every job locally")
			}
			detail.replay = append(detail.replay, row)
			must(detail.verify(name))
			continue
		}
		if detail != nil {
			detail.workScreen = row
			must(detail.check(raw, cfg.Workers))
			must(detail.verify(name))
		}
	}
	return row
}

// This pilot can request a separate instrumented confirmation. It has no
// path into the earlier, less restrictive 100-pair study.
func TestSustainedPilot(t *testing.T) {
	if *sustainedRoot == "" {
		t.Skip("opt in with -sustained-pilot")
	}
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" || !strings.HasPrefix(runtime.Version(), "go1.27.5") ||
		os.Getenv("GUST_CONFIG") == "" || os.Getenv("FLEET_ROOT") != "" || *studyRoot != "" || *measureRemote || *measureBin != "" {
		t.Fatal("use Linux amd64, Go 1.27.5, a private live config and only -sustained-pilot")
	}
	root, err := filepath.Abs(*sustainedRoot)
	if err != nil {
		t.Fatal(err)
	}
	bin := studyTools(t, root)
	cfg, err := zigcheck.Configuration(true, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := checkStudyFleet(cfg, true, false); err != nil {
		t.Fatal(err)
	}
	if cfg.Sortie != "" && filepath.Base(cfg.Sortie) != "sortie" || cfg.Slots() != 32 || cfg.BuildCapacity(1024) != 36 {
		t.Fatal("expected Sortie with 32 client slots and 36 default graph jobs")
	}
	f, err := os.OpenFile(filepath.Join(root, "sustained.jsonl"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for k, size := range []int{512, 1024, 2048, 4096, 1024} {
		mode := "default"
		if k == 4 {
			mode = "j64"
		}
		var ok [2]bool
		for j := range 2 {
			side := arms[(j+k)%2]
			e := automaticEvidence{Arm: side, Programs: size, Mode: mode, Workload: "json", Pilot: true}
			row := screenBuild(t, root, bin(side), cfg, e, k+1, uint64(600000000+211*k+97*j))
			if t.Failed() {
				return
			}
			if err := json.NewEncoder(f).Encode(row); err != nil {
				t.Fatal(err)
			}
			if err := f.Sync(); err != nil {
				t.Fatal(err)
			}
			ok[j] = row.qualifies()
			t.Logf("verified programs=%d arm=%s mode=%s worker programs=%d screen=%v", size, side, mode, size-strings.Count(row.Placement, "L"), ok[j])
		}
		if ok[0] && ok[1] {
			t.Logf("CPU confirmation required at %d programs, comparison blocked", size)
			return
		}
	}
	t.Log("no default size qualified, comparison blocked")
}
