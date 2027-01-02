package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gust/internal/fleet"
	"gust/scripts/internal/zigcheck"
)

var liveRoot = flag.String("live-load", "", "private instrumented study directory")
var liveSize = flag.Int("live-programs", 8192, "numbered program count in one Zig build")
var liveFields = flag.Int("live-fields", 0, "additional typed JSON fields in each program")
var liveRecords = flag.Int("live-records", 1, "distinct typed JSON records in each program")
var liveOptimization = flag.String("live-optimization", "small", "Zig optimization for the whole measured comparison (small or fast)")
var liveTrial = flag.Int("live-trial", 1, "new workload number for this pair")
var probeOnly = flag.Bool("probe-only", false, "check the five observers without building")
var repeatCache = flag.Bool("repeat-cache", false, "rebuild the original inputs with empty and retained client stores")
var checkCopies = flag.Bool("check-copies", false, "independently verify worker copies before a separate same-input rebuild")

type meter struct {
	cmd    *exec.Cmd
	in     io.WriteCloser
	reader *bufio.Reader
}
type reading struct {
	Ticks, ExtraTicks, Peak, Full, Scans, ElapsedMS int
	Seen                                            []int
}
type interval struct {
	StartUS, EndUS int64
	Machines       []reading // the client, then each worker
}
type instrumented struct {
	workScreen
	Overtaken [4]int
	Windows   []interval
	Controls  []control
	journal   *os.File
	replay    []workScreen
	copies    *copyProbe
}

type control struct {
	Phase                                       string
	Exit                                        int
	WallUS, CPUUS, PeakKiB, InBlocks, OutBlocks int64
	Windows                                     []interval
	Verified                                    bool
}

func (r *instrumented) save(v any) error {
	if err := json.NewEncoder(r.journal).Encode(v); err != nil {
		return err
	}
	return r.journal.Sync()
}

func (r *instrumented) capture(o observation, exit int) error {
	v := control{Phase: o.Phase, Exit: exit, WallUS: o.WallUS, CPUUS: o.CPUUS, PeakKiB: o.PeakKiB, InBlocks: o.InBlocks, OutBlocks: o.OutBlocks, Windows: r.Windows}
	r.Controls = append(r.Controls, v)
	return r.save(v)
}

func (r *instrumented) verify(name string) error {
	i := len(r.Controls) - 1
	if i < 0 || r.Controls[i].Phase != name || r.Controls[i].WallUS <= 0 || r.Controls[i].Exit != 0 {
		return fmt.Errorf("missing timing or unsuccessful %s", name)
	}
	r.Controls[i].Verified = true
	return r.save(struct{ Verified string }{name})
}

func (r *instrumented) complete() error {
	if len(r.Controls) != 4 {
		return fmt.Errorf("all four routes required")
	}
	steps := []string{"plain", "historical", "local", "first"}
	if r.replay != nil {
		if len(r.replay) != 2 {
			return fmt.Errorf("both rebuilds required")
		}
		steps = []string{"plain", "local", "fresh", "clean"}
	}
	for i, phase := range steps {
		c := r.Controls[i]
		if c.Phase != phase || !c.Verified || c.Exit != 0 || c.WallUS <= 0 || c.CPUUS <= 0 || len(c.Windows) == 0 {
			return fmt.Errorf("missing verified baseline for %s", phase)
		}
	}
	return nil
}

func (m *meter) close() {
	if m.in == nil {
		return
	}
	fmt.Fprintln(m.in, "stop")
	m.in.Close()
	if m.cmd.Process != nil {
		m.cmd.Wait()
	}
}

func (m *meter) start(ctx context.Context, path string, c fleet.Config, i, size int) error {
	var image []byte
	zig, err := absolute("zig")
	if err != nil {
		return err
	}
	st, err := os.Stat(zig)
	if err != nil {
		return err
	}
	if i == 0 {
		m.cmd = exec.CommandContext(ctx, path, fmt.Sprint(size), "32", fmt.Sprint(st.Size()))
	} else {
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		image = b
		tool := c.Sortie
		if tool == "" {
			tool = "sortie"
		}
		// No checkout, user configuration or environment is copied to a VM.
		script := fmt.Sprintf("set -eu; test $(getconf CLK_TCK) = 100; test $(nproc) = 4; f=$(mktemp); trap \"rm -f -- $f\" EXIT; head -c %d > \"$f\"; chmod 700 \"$f\"; \"$f\" %d 4 %d", len(image), size, st.Size())
		if c.Via == "" {
			m.cmd = exec.CommandContext(ctx, tool, "exec", c.Workers[i-1], "--", script)
		} else {
			m.cmd = exec.CommandContext(ctx, "ssh", "-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", c.Via,
				tool+" exec "+c.Workers[i-1]+" -- '"+script+"'")
		}
	}
	m.cmd.WaitDelay = 2 * time.Second
	in, err := m.cmd.StdinPipe()
	if err != nil {
		return err
	}
	m.in = in
	out, err := m.cmd.StdoutPipe()
	if err != nil {
		return err
	}
	m.reader = bufio.NewReader(out)
	if err = m.cmd.Start(); err != nil {
		return err
	}
	if image != nil {
		if _, err = m.in.Write(image); err != nil {
			return err
		}
	}
	line, err := m.reader.ReadString('\n')
	if err != nil || line != "ready\n" {
		return fmt.Errorf("observer %d handshake failed (%v)", i, err)
	}
	return nil
}

func (m *meter) read(ms int) (reading, error) {
	timer := time.AfterFunc(15*time.Second, func() { _ = m.cmd.Process.Kill() })
	defer timer.Stop()
	var r reading
	if _, err := fmt.Fprintln(m.in, ms); err != nil {
		return r, err
	}
	line, err := m.reader.ReadBytes('\n')
	if err != nil {
		return r, err
	}
	err = json.Unmarshal(line, &r)
	if err == nil && (r.Scans == 0 || r.ElapsedMS < ms || r.ElapsedMS > ms+2000 || r.Full > r.Scans || r.Peak < 0 || r.Ticks < 0) {
		err = fmt.Errorf("invalid interval")
	}
	return r, err
}

type observers []meter // the client, then each worker

func (m *observers) open(t *testing.T, root string, c fleet.Config, size int) {
	t.Helper()
	hz, err := exec.CommandContext(t.Context(), "getconf", "CLK_TCK").Output()
	if err != nil || strings.TrimSpace(string(hz)) != "100" {
		t.Fatal("expected 100 clock ticks per second")
	}
	*m = make(observers, len(c.Workers)+1)
	for i := range *m {
		slot := &(*m)[i]
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(func() {
			timer := time.AfterFunc(8*time.Second, cancel)
			slot.close()
			timer.Stop()
			cancel()
		})
		timer := time.AfterFunc(60*time.Second, cancel)
		err := slot.start(ctx, filepath.Join(root, "cpusample"), c, i, size)
		timer.Stop()
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("observer %d ready", i)
	}
	r, err := m.sample(time.Now(), 100)
	if err != nil {
		t.Fatal(err)
	}
	for i, s := range r.Machines {
		if s.Peak != 0 {
			t.Fatalf("numbered compilers already active on machine %d", i)
		}
	}
	t.Logf("%d observers verified, round trip including 100 ms sample = %d us", len(*m), r.EndUS)
}

// close stops the observers before the end of the test.
func (m *observers) close() {
	for i := range *m {
		(*m)[i].close()
		(*m)[i].in = nil
	}
}

func (m *observers) sample(start time.Time, ms int) (interval, error) {
	r := interval{StartUS: time.Since(start).Microseconds(), Machines: make([]reading, len(*m))}
	var wg sync.WaitGroup
	errs := make([]error, len(*m))
	for i := range *m {
		wg.Go(func() {
			duration := ms
			if i > 0 && ms == 950 {
				duration = 650
			}
			r.Machines[i], errs[i] = (*m)[i].read(duration)
		})
	}
	wg.Wait()
	r.EndUS = time.Since(start).Microseconds()
	for i, err := range errs {
		if err != nil {
			return r, fmt.Errorf("machine %d: %w", i, err)
		}
	}
	return r, nil
}

func (m *observers) run(t *testing.T, cmd *exec.Cmd, log *os.File, row *instrumented) ([]byte, time.Duration, error) {
	t.Helper()
	reset, err := m.sample(time.Now(), 0)
	if err != nil {
		return nil, 0, err
	}
	for i, w := range reset.Machines {
		if w.Peak != 0 {
			return nil, 0, fmt.Errorf("unexpected numbered programs before build on machine %d", i)
		}
	}
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	start := time.Now()
	if err := cmd.Start(); err != nil {
		return nil, 0, err
	}
	type result struct {
		elapsed time.Duration
		err     error
	}
	done := make(chan result, 1)
	go func() { err := cmd.Wait(); done <- result{time.Since(start), err} }()
	enc := json.NewEncoder(log)
	for n := 0; ; n++ {
		tick := start.Add(time.Duration(n) * time.Second)
		select {
		case res := <-done:
			return buf.Bytes(), res.elapsed, res.err
		case <-time.After(time.Until(tick)):
		}
		w, err := m.sample(start, 950)
		if err == nil {
			err = enc.Encode(w)
		}
		if err != nil {
			cmd.Process.Kill()
			res := <-done
			return buf.Bytes(), res.elapsed, err
		}
		row.Windows = append(row.Windows, w)
		if n%15 == 0 {
			cpu, peak := make([]int, len(w.Machines)), make([]int, len(w.Machines))
			for i, a := range w.Machines {
				cpu[i], peak[i] = a.Ticks, a.Peak
			}
			t.Logf("second=%d CPU ticks=%v peak compilers=%v end=%d ms", n, cpu, peak, (w.EndUS/1000)-int64(n)*1000)
		}
	}
}

func (r *instrumented) check(raw []byte, names []string) error {
	tr, err := zigcheck.Parse(raw)
	if err != nil {
		return err
	}
	for _, name := range programs(r.Automatic.Programs) {
		e := tr.Actions[name]
		if worker, ok := strings.CutPrefix(e.Reason, "finished before "); e.Event == "local" && ok {
			i := slices.Index(names, worker)
			if i < 0 {
				return fmt.Errorf("unregistered race")
			}
			r.Overtaken[i]++
		}
	}
	seen := make([]int, len(r.Overtaken)+1)
	for _, w := range r.Windows {
		for i, a := range w.Machines {
			seen[i] += len(a.Seen)
		}
	}
	if seen[0] == 0 {
		return fmt.Errorf("no local numbered compiler seen")
	}
	for i := range r.Overtaken {
		if strings.ContainsRune(r.Placement, rune('1'+i)) && seen[i+1] == 0 {
			return fmt.Errorf("worker %d supplied a result but had no compiler observations", i+1)
		}
	}
	return nil
}

func TestTimingsSurviveValidationFailure(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "timings")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r := instrumented{journal: f, Windows: []interval{{EndUS: 10}}}
	for _, name := range []string{"plain", "historical", "local", "first"} {
		if err := r.verify(name); err == nil {
			t.Fatal("accepted missing timing")
		}
		if err := r.capture(observation{Phase: name, WallUS: 50, CPUUS: 70}, 0); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(f.Name())
		if err != nil || !bytes.Contains(data, []byte(`"Phase":"`+name+`","Exit":0,"WallUS":50`)) {
			t.Fatal("timing missing before verification", err)
		}
		if r.complete() == nil {
			t.Fatal("accepted unverified output")
		}
		if err := r.verify(name); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.complete(); err != nil {
		t.Fatal(err)
	}
	for i := range r.Controls {
		r.Controls[i].WallUS = 0
		if r.complete() == nil {
			t.Fatal("accepted missing duration")
		}
		r.Controls[i].WallUS = 50
	}
}

// Check the declared workload before launching even the plain reference.
// The public importer checks the same shape again on the collected trace.
type loadProfile struct {
	Trial        int    `json:"trial"`
	Size         int    `json:"size"`
	Extra        int    `json:"extra"`
	Optimization string `json:"optimization"`
	Records      int    `json:"records"`
}

// Trials 1–8 were declared before the structured protocol was introduced.
type loadDeclaration struct {
	loadProfile
	Plan map[string]string `json:"plan,omitempty"`
}

func (d loadDeclaration) checkPlan() error {
	if d.Trial <= 8 && d.Plan == nil {
		return nil
	}
	fields := []string{"hypothesis", "alternative", "change", "controls", "metric", "prediction", "contrary", "analysis"}
	for _, key := range fields {
		if strings.TrimSpace(d.Plan[key]) == "" {
			return fmt.Errorf("trial %d: missing plan.%s", d.Trial, key)
		}
	}
	if len(d.Plan) != len(fields) || strings.TrimSpace(d.Plan["prediction"]) == strings.TrimSpace(d.Plan["contrary"]) {
		return fmt.Errorf("trial %d: unexpected plan fields or identical predictions", d.Trial)
	}
	return nil
}

func declaredLoad(in io.Reader, want loadProfile) error {
	d := json.NewDecoder(in)
	d.DisallowUnknownFields()
	found := false
	for n := 1; ; n++ {
		got := loadDeclaration{loadProfile: loadProfile{Records: 1}}
		err := d.Decode(&got)
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if got.Trial != n || got.Size <= 0 || got.Extra < 0 || got.Records < 1 || got.Records > 1 && got.Extra == 0 {
			return fmt.Errorf("invalid workload %d", n)
		}
		if _, err := loadArgs(got.Optimization); err != nil {
			return err
		}
		if err := got.checkPlan(); err != nil {
			return err
		}
		if got.loadProfile == want {
			found = true
		}
	}
	if !found {
		return fmt.Errorf("workload %+v must match a declared trial", want)
	}
	return nil
}

func TestPilotDeclaration(t *testing.T) {
	d := loadDeclaration{loadProfile: loadProfile{Trial: 9}}
	if d.checkPlan() == nil {
		t.Fatal("accepted an undeclared prediction")
	}
	d.Plan = map[string]string{
		"hypothesis": "Additional checks increase CPU cost", "alternative": "CPU cost remains unchanged",
		"change": "Double the metrics", "controls": "Same compiler, width and optimization",
		"metric": "Plain Zig CPU seconds per program", "prediction": "Higher cost", "contrary": "Equal or lower cost",
		"analysis": "One pair in reversed order, descriptive only",
	}
	if err := d.checkPlan(); err != nil {
		t.Fatal(err)
	}
	for k, v := range d.Plan {
		d.Plan[k] = " "
		if d.checkPlan() == nil {
			t.Fatal("accepted blank", k)
		}
		d.Plan[k] = v
	}
	d.Plan["contrary"] = d.Plan["prediction"]
	if d.checkPlan() == nil {
		t.Fatal("no contrary observation")
	}
}

func TestDeclaredLoad(t *testing.T) {
	const source = `{"trial":1,"size":16,"extra":64,"optimization":"fast"}`
	for _, p := range []loadProfile{{2, 16, 64, "fast", 1}, {1, 17, 64, "fast", 1}, {1, 16, 0, "fast", 1}, {1, 16, 64, "small", 1}, {1, 16, 64, "fast", 4}} {
		if declaredLoad(strings.NewReader(source), p) == nil {
			t.Fatal("accepted changed workload", p)
		}
	}
	p := loadProfile{1, 16, 64, "fast", 1}
	if err := declaredLoad(strings.NewReader(source), p); err != nil {
		t.Fatal(err)
	}
	if declaredLoad(strings.NewReader(source+source), p) == nil {
		t.Fatal("accepted duplicate workload")
	}
}

func TestInstrumentedLoad(t *testing.T) {
	if *liveRoot == "" {
		t.Skip("requires -live-load")
	}
	if *liveTrial < 1 || *liveSize < 1 || *liveFields < 0 || os.Getenv("GUST_CONFIG") == "" || os.Getenv("FLEET_ROOT") != "" || *studyRoot != "" || *sustainedRoot != "" || *measureRemote {
		t.Fatal("expected a live default study")
	}
	const registry = "docs/reports/cache-discovery/workloads.jsonl"
	manifest, err := os.ReadFile(filepath.Join("..", "..", registry))
	if err != nil {
		t.Fatal(err)
	}
	if *liveTrial > 8 {
		committed, err := exec.CommandContext(t.Context(), "git", "show", "HEAD:"+registry).Output()
		if err != nil || !bytes.Equal(committed, manifest) {
			t.Fatal("commit the workload and prediction before running this trial")
		}
	}
	if err := declaredLoad(bytes.NewReader(manifest), loadProfile{*liveTrial, *liveSize, *liveFields, *liveOptimization, *liveRecords}); err != nil {
		t.Fatal(err)
	}
	root, err := filepath.Abs(*liveRoot)
	if err != nil {
		t.Fatal(err)
	}
	bin := studyTools(t, root)
	v, err := exec.CommandContext(t.Context(), bin("historical"), "version").Output()
	if err != nil || strings.TrimSpace(string(v)) != "gust dev (03b9bdea11bb)" {
		t.Fatal("expected historical Gust 03b9bdea11bb")
	}
	c, err := zigcheck.Configuration(true, "")
	if err != nil {
		t.Fatal(err)
	}
	if err = checkStudyFleet(c, true, false); err != nil {
		t.Fatal(err)
	}
	if c.Slots() != 32 || c.BuildCapacity(1024) != 36 || c.Sortie != "" && filepath.Base(c.Sortie) != "sortie" {
		t.Fatal("expected 32 client slots, four Sortie workers and 36 graph jobs")
	}
	kind := "observed"
	if *checkCopies && !*repeatCache {
		t.Fatal("-check-copies requires -repeat-cache")
	}
	if *repeatCache {
		kind = "replay"
		if *checkCopies {
			kind = "inventory"
		}
		if err := checkOriginalPair(*liveTrial, *liveSize, workloadLabel()); err != nil {
			t.Fatal(err)
		}
	}
	var m observers
	m.open(t, root, c, *liveSize)
	if *probeOnly {
		for _, duration := range []int{0, 0, 100, 500, 850, 950, 950, 950} {
			w, err := m.sample(time.Now(), duration)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("sampling=%d ms actual=%d us scans=%d/%d", duration, w.EndUS, w.Machines[0].Scans, w.Machines[4].Scans)
		}
		return
	}
	path := filepath.Join(root, fmt.Sprintf("%s-%d.jsonl", kind, *liveTrial))
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	for j := range 2 {
		order := j
		if *repeatCache {
			order = 1 - j
		}
		side := arms[(*liveTrial-1+order)%2]
		workload := workloadLabel()
		e := automaticEvidence{Arm: side, Mode: "default", Programs: *liveSize, Workload: workload, Pilot: true}
		seed := loadSeed(*liveTrial, order)
		var r instrumented
		if *repeatCache {
			r.replay = make([]workScreen, 0, 2)
			if *checkCopies {
				r.copies = &copyProbe{observers: &m}
			}
		}
		r.journal, err = os.OpenFile(path+"."+side+".timings", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			t.Fatal(err)
		}
		defer r.journal.Close()
		log, err := os.OpenFile(path+"."+side, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		defer log.Close()
		run := func(cmd *exec.Cmd) ([]byte, time.Duration, error) {
			return m.run(t, cmd, log, &r)
		}
		r.workScreen = measuredBuild(t, root, bin(side), c, e, *liveTrial, seed, run, &r)
		if err := r.complete(); err != nil {
			t.Fatal(err)
		}
		r.Windows = nil
		var result any = r
		if *repeatCache {
			result = r.replay
		}
		if err := json.NewEncoder(out).Encode(result); err != nil {
			t.Fatal(err)
		}
		if err := out.Sync(); err != nil {
			t.Fatal(err)
		}
		if *repeatCache {
			t.Logf("verified %s: %d worker hits on an empty client, %d local hits with Gust retained", side, r.replay[0].WorkerHits, r.replay[1].ClientHits)
		} else {
			t.Logf("verified %s: %d programs, %d new worker results, local wins by worker %v", side, *liveSize, *liveSize-strings.Count(r.Placement, "L"), r.Overtaken)
		}
	}
}
