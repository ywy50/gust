// Command fleetcheck verifies distributed Zig caching and placement (live Sortie is opt-in).
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"debug/elf"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"gust/internal/fleet"
	"gust/internal/store"
	"gust/internal/zig"
)

const usage = `USAGE
  scripts/headless.sh go run ./scripts/fleetcheck [options]

OPTIONS
  --live             Use only already-enrolled Sortie workers
  --custom-provider  Reach the simulated workers by a custom command
  --workers NAMES    Select one to four comma-separated gust- names
  --gust PATH        Check a packaged executable (default bin/gust)
  --timeout TIME     Bound the entire run (default 15m)
  --compare-slots N  Compare one stream with N using two fresh four-action builds
  --c-objects        Check only explicit-target C and mixed Zig/C objects
  --baseline PATH    Compare a prior local Gust alongside --c-objects

ENVIRONMENT
  GUST_ZIG           Select the installed Zig 0.17 or 0.16 compiler

EXAMPLES
  scripts/headless.sh go run ./scripts/fleetcheck         Check offline
  scripts/headless.sh go run ./scripts/fleetcheck --live  Check the fleet
`

type suite struct {
	root, project, gust, zig, opt string
	cfg                           fleet.Config
	runtime                       string // nonempty while sessions are kept
	live                          bool
	out                           io.Writer
}

func executable(name string) (string, error) {
	path, err := exec.LookPath(name)
	if err != nil {
		return "", err
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(path)
}

func (s *suite) invoke(ctx context.Context, label, cache string, args ...string) (trace, error) {
	bad := label == "invalid"
	offline := label == "outage" || bad
	env, err := s.environment(cache, offline)
	if err != nil {
		return trace{}, err
	}
	if strings.HasPrefix(label, "auto") {
		env = append(env, "GUST_ROUTE=auto", "GUST_LOCAL_JOBS=1")
	}
	cmd := s.command(ctx, env, s.gust, append([]string{"--trace=json", "zig"}, args...)...)
	var out, diagnostics bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &diagnostics
	start := time.Now()
	runErr := cmd.Run()
	elapsed := time.Since(start).Round(time.Millisecond)
	if ctx.Err() != nil {
		return trace{}, fmt.Errorf("%s: %w", label, ctx.Err())
	}
	if bad {
		var exit *exec.ExitError
		if !errors.As(runErr, &exit) || exit.ExitCode() <= 0 || !strings.Contains(diagnostics.String(), "north.zig:") || !strings.Contains(diagnostics.String(), "error:") {
			return trace{}, fmt.Errorf("invalid source did not produce a compiler failure: %s", diagnostics.String())
		}
	} else if runErr != nil {
		return trace{}, fmt.Errorf("%s: %w\n%s%s", label, runErr, out.String(), diagnostics.String())
	}
	if label == "tests" && !strings.Contains(diagnostics.String(), "4/4 tests passed") {
		return trace{}, fmt.Errorf("Zig did not report four passing tests: %s", diagnostics.String())
	}
	tr, err := parse(diagnostics.Bytes())
	if err != nil {
		return tr, fmt.Errorf("%s: %w\n%s", label, err, diagnostics.String())
	}
	var remoteHits int
	var sent, received, wireTotal int64
	for _, a := range tr.Actions {
		if a.Event == "remote" && a.Cached {
			remoteHits++
		}
		sent += a.Sent
		received += a.Received
		wireTotal += a.WireSent + a.WireReceived
	}
	fmt.Fprintf(s.out, "%-10s %6d %6d %6d %6d %6d %5d %10d %10d %10d %10s\n", label, tr.Summary.Remote, remoteHits, tr.Summary.Hits, tr.Summary.Local, len(tr.Retries), tr.Summary.Pass, sent, received, wireTotal, elapsed)
	if len(tr.Retries) > 0 && !offline {
		return tr, fmt.Errorf("%s: unexpected retry\n%s", label, diagnostics.String())
	}
	if strings.HasPrefix(label, "old-") || strings.HasPrefix(label, "c-") {
		s.resources(cmd)
	}
	return tr, nil
}

func (s *suite) resources(cmd *exec.Cmd) {
	usage := cmd.ProcessState.SysUsage().(*syscall.Rusage)
	fmt.Fprintf(s.out, "  client CPU %s   peak RSS %d KiB   block I/O %d KiB\n", (cmd.ProcessState.UserTime() + cmd.ProcessState.SystemTime()).Round(time.Millisecond), usage.Maxrss, (usage.Inblock+usage.Oublock)/2)
}

func checkELF(path string, machine elf.Machine, kind elf.Type) error {
	f, err := elf.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if f.Machine != machine || f.Class != elf.ELFCLASS64 || (f.Type != kind && !(kind == elf.ET_EXEC && f.Type == elf.ET_DYN)) {
		return fmt.Errorf("unexpected ELF output %s (%s %s)", filepath.Base(path), f.Machine, f.Type)
	}
	return nil
}

func (s *suite) checkNative(ctx context.Context, path, expected string) error {
	if err := checkELF(path, elf.EM_X86_64, elf.ET_EXEC); err != nil {
		return err
	}
	output, err := s.command(ctx, []string{"LC_ALL=C"}, path).CombinedOutput()
	if err != nil || string(output) != expected+"\n" {
		return fmt.Errorf("expected %s from %s, got %q (%v)", expected, filepath.Base(path), output, err)
	}
	return nil
}

func (s *suite) clean() error {
	// Wipe only generated fixture outputs, preserving client and worker Gust stores.
	for _, path := range []string{".zig-cache", "zig-out"} {
		if err := os.RemoveAll(filepath.Join(s.project, path)); err != nil {
			return err
		}
	}
	return nil
}

func (s *suite) graph(ctx context.Context) error {
	var first trace
	routes := map[string][]string{}
	for _, phase := range []string{"initial", "warm", "edit", "tests", "cross"} {
		if err := s.clean(); err != nil {
			return err
		}
		args := []string{"build", "-j4", "-Doptimize=" + s.opt}
		switch phase {
		case "edit":
			if err := os.WriteFile(filepath.Join(s.project, "src", "east.txt"), []byte("sunrise\n"), 0600); err != nil {
				return err
			}
		case "tests":
			args = append(args, "test", "--summary", "all")
		case "cross":
			args = append(args, "-Dtarget=aarch64-linux-musl")
		}
		log := filepath.Join(s.root, "contacts")
		if !s.live {
			if err := os.WriteFile(log, nil, 0600); err != nil {
				return err
			}
		}
		tr, err := s.invoke(ctx, phase, "client", args...)
		if err != nil {
			return err
		}
		if err := tr.checkGraph(phase, s.cfg.Workers, first); err != nil {
			return fmt.Errorf("%s: %w", phase, err)
		}
		if !s.live {
			contacts, err := os.ReadFile(log)
			if err != nil {
				return err
			}
			minimum := min(len(s.cfg.Workers), tr.Summary.Remote)
			if got := len(strings.Fields(string(contacts))); got < minimum || got > tr.Summary.Remote {
				return fmt.Errorf("%s: expected %d to %d sessions, opened %d", phase, minimum, tr.Summary.Remote, got)
			}
		}
		if phase == "initial" {
			first = tr
		}
		for _, dir := range directions {
			path := filepath.Join(s.project, "zig-out", "bin", dir)
			switch phase {
			case "cross":
				if err := checkELF(path, elf.EM_AARCH64, elf.ET_EXEC); err != nil {
					return err
				}
			case "tests":
			default:
				want := dir
				if phase == "edit" && dir == "east" {
					want = "sunrise"
				}
				if err := s.checkNative(ctx, path, want); err != nil {
					return err
				}
			}
		}
		for _, a := range tr.Actions {
			if a.Event == "remote" {
				routes[a.Worker] = append(routes[a.Worker], phase+"/"+a.Name)
			}
		}
	}
	fmt.Fprintln(s.out, "\nREMOTE ACTIONS")
	for _, name := range s.cfg.Workers {
		slices.Sort(routes[name])
		fmt.Fprintf(s.out, "  %s\n", name)
		for _, route := range routes[name] {
			fmt.Fprintln(s.out, "   ", route)
		}
	}
	return nil
}

// automatic verifies auto-route completion (1 compile/action, then full hits) without asserting split.
func (s *suite) automatic(ctx context.Context) error {
	for _, label := range []string{"auto", "auto-warm"} {
		if err := s.clean(); err != nil {
			return err
		}
		tr, err := s.invoke(ctx, label, "auto-cache", "build", "-j4", "-Doptimize="+s.opt)
		if err != nil {
			return err
		}
		sum, hits := tr.Summary, 0
		if label == "auto-warm" {
			hits = len(directions)
		}
		if len(tr.Actions) != len(directions) || sum.Pass != 0 || sum.Hits != hits {
			return fmt.Errorf("%s: %d actions, %d hits, %d pass-throughs", label, len(tr.Actions), sum.Hits, sum.Pass)
		}
		for _, dir := range directions {
			want := dir
			if dir == "east" {
				want = "sunrise" // The graph checks edited this input.
			}
			if err := s.checkNative(ctx, filepath.Join(s.project, "zig-out", "bin", dir), want); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *suite) compareSlots(ctx context.Context, parallel int) error {
	source := filepath.Join(s.project, "src", "compass.zig")
	original, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	// Distinct comments keep both arms cold without clearing worker caches or changing behavior.
	var nonce [16]byte
	rand.Read(nonce[:])
	fmt.Fprintf(s.out, "Comparison fixture seed: %x\n", nonce)
	for i, slots := range []int{1, parallel} {
		if err := s.clean(); err != nil {
			return err
		}
		if err := os.WriteFile(source, fmt.Appendf(bytes.Clone(original), "\n// fleetcheck %x/%d\n", nonce, i), 0600); err != nil {
			return err
		}
		s.cfg.WorkerSlots = slots
		label := fmt.Sprintf("slots-%d", slots)
		tr, err := s.invoke(ctx, label, label, "build", "-j4", "-Doptimize="+s.opt)
		if err != nil {
			return err
		}
		if err := tr.checkGraph("initial", s.cfg.Workers, trace{}); err != nil {
			return err
		}
		for _, a := range tr.Actions {
			if a.Cached {
				return errors.New("comparison must compile each action on the worker")
			}
		}
		for _, dir := range directions {
			if err := s.checkNative(ctx, filepath.Join(s.project, "zig-out", "bin", dir), dir); err != nil {
				return err
			}
		}
	}
	fmt.Fprintln(s.out, "PASS  Both stream limits compiled four cold actions and produced the expected programs")
	return nil
}

func (s suite) objects(ctx context.Context, version string) error {
	var first event
	var original []byte
	for _, label := range []string{"object", "replay"} {
		run := s
		if label == "replay" {
			run.cfg.Workers = slices.Clone(s.cfg.Workers)
			slices.Reverse(run.cfg.Workers)
			run.project = filepath.Join(s.root, "replay-project")
			if err := os.CopyFS(filepath.Join(run.project, "src"), os.DirFS(filepath.Join(s.project, "src"))); err != nil {
				return err
			}
		}
		if err := run.clean(); err != nil {
			return err
		}
		path := filepath.Join(run.project, "north.o")
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		tr, err := run.invoke(ctx, label, label, "build-obj", "src/north.zig", "-O"+s.opt, "-femit-bin=north.o")
		if err != nil {
			return err
		}
		want := first.Worker
		if label == "object" {
			want = tr.Actions["north"].Worker
			if !slices.Contains(s.cfg.Workers, want) {
				return fmt.Errorf("object came from unexpected worker %q", want)
			}
		}
		a, err := tr.solo(want, "build-obj", "north")
		if err != nil {
			return err
		}
		if err := checkELF(path, elf.EM_X86_64, elf.ET_REL); err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if label == "object" {
			if !s.live && a.Cached {
				return errors.New("unexpected worker hit in a new offline store")
			}
			first, original = a, data
		} else if !a.Cached || a.Sent != 0 || a.Key != first.Key || !bytes.Equal(data, original) {
			return errors.New("fresh client failed to retrieve identical object bytes from worker cache without resending inputs")
		}
	}
	if !s.live {
		// The worker that compiled north has the original input blobs.
		s.cfg.Workers = []string{first.Worker}
		return s.overlappingEdit(ctx, version)
	}
	return nil
}

// Two clean-client commands must share one session; disconnect ends it cleanly.
func (s *suite) connections(ctx context.Context) error {
	s.runtime = filepath.Join(s.root, "run")
	if err := os.Mkdir(s.runtime, 0700); err != nil {
		return err
	}
	defer func() { s.runtime = "" }()
	workers := func(args ...string) (string, error) {
		env, err := s.environment("client", false)
		if err != nil {
			return "", err
		}
		out, err := s.command(ctx, env, s.gust, append([]string{"workers"}, args...)...).CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("workers %v: %w\n%s", args, err, out)
		}
		return string(out), nil
	}
	defer workers("disconnect")
	log := filepath.Join(s.root, "contacts")
	for i, label := range []string{"connect", "reuse", "again", "reopen"} {
		if err := s.clean(); err != nil {
			return err
		}
		if label == "reopen" {
			if out, err := workers("disconnect"); err != nil || !strings.HasPrefix(out, "Closed 1 ") {
				return fmt.Errorf("expected one kept session, got %q (%v)", out, err)
			}
		}
		if !s.live && (label == "connect" || label == "reopen") {
			if err := os.WriteFile(log, nil, 0600); err != nil {
				return err
			}
		}
		tr, err := s.invoke(ctx, label, label, "build-obj", "src/south.zig", "-O"+s.opt, "--name", fmt.Sprintf("kept%d", i%2), "-femit-bin=kept.o")
		if err != nil {
			return err
		}
		if _, err := tr.solo(s.cfg.Workers[0], "build-obj", fmt.Sprintf("kept%d", i%2)); err != nil {
			return err
		}
		if err := checkELF(filepath.Join(s.project, "kept.o"), elf.EM_X86_64, elf.ET_REL); err != nil {
			return err
		}
		if s.live {
			continue
		}
		contacts, err := os.ReadFile(log)
		if err != nil {
			return err
		}
		if got := len(strings.Fields(string(contacts))); got != 1 {
			return fmt.Errorf("%s: expected one opened session in total, got %d", label, got)
		}
	}
	return nil
}

// Check mid-flight edit rejection on both a miss and a worker hit.
func (s *suite) overlappingEdit(ctx context.Context, version string) error {
	run := func(label string) (trace, error) {
		return s.invoke(ctx, label, label, "build-exe", "src/north.zig", "-O"+s.opt,
			"--name", "snapshot", "--cache-dir", label+"-zig", "-femit-bin="+label)
	}
	phases := []string{"race-new", "race-hit"}
	for _, label := range phases {
		// Fake Sortie atomically edits after planning (same size, no timers).
		if err := os.WriteFile(filepath.Join(s.root, "next-north.txt"), []byte("south\n"), 0600); err != nil {
			return err
		}
		tr, err := run(label)
		if err != nil {
			return err
		}
		if err := tr.changedInput("src/north.txt"); err != nil {
			return fmt.Errorf("%s: %w", label, err)
		}
		if err := s.checkNative(ctx, filepath.Join(s.project, label), "south"); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(s.project, "src", "north.txt"), []byte("north\n"), 0600); err != nil {
			return err
		}
	}
	// Restore original source on clean client to prove stale reply left no corrupt state.
	tr, err := run("original")
	if err != nil {
		return err
	}
	a, err := tr.solo(s.cfg.Workers[0], "build-exe", "snapshot")
	if err != nil {
		return err
	}
	if !a.Cached || a.Sent != 0 {
		return errors.New("expected a worker hit for the original source without uploading inputs")
	}
	if err := s.checkNative(ctx, filepath.Join(s.project, "original"), "north"); err != nil {
		return err
	}
	client := store.Store{Dir: filepath.Join(s.root, "original")}
	result, ok := client.Lookup(a.Key)
	if !ok {
		return errors.New("original action absent from control client")
	}
	report, err := zig.Parse(result.Reply, version)
	if err != nil {
		return err
	}
	for _, label := range phases {
		stale := store.Store{Dir: filepath.Join(s.root, label)}
		if _, ok := stale.Lookup(a.Key); ok {
			return fmt.Errorf("%s: saved a stale action", label)
		}
		if _, err := os.Lstat(filepath.Join(s.project, label+"-zig", "o", report.Digest)); err == nil {
			return fmt.Errorf("%s: staged the stale worker output", label)
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func (s *suite) failure(ctx context.Context) error {
	tr, err := s.invoke(ctx, "outage", "outage-cache", "build-exe", "src/north.zig", "-O"+s.opt, "-femit-bin=fallback")
	if err != nil {
		return err
	}
	if err := tr.outage(false); err != nil {
		return err
	}
	if err := s.checkNative(ctx, filepath.Join(s.project, "fallback"), "north"); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(s.project, "src", "north.zig"), []byte("invalid syntax\n"), 0600); err != nil {
		return err
	}
	tr, err = s.invoke(ctx, "invalid", "outage-cache", "build-exe", "src/north.zig", "-O"+s.opt, "-femit-bin=fallback")
	if err != nil {
		return err
	}
	if err := tr.outage(true); err != nil {
		return err
	}
	log, err := os.ReadFile(filepath.Join(s.root, "outage"))
	if err != nil || string(log) != "gust-outage\ngust-outage\n" {
		return errors.New("simulated provider was not used on both attempts")
	}
	return nil
}

func run(args []string, out io.Writer) error {
	var s suite
	var gust, names string
	var limit time.Duration
	var compareSlots int
	var custom, cOnly bool
	var baseline string
	fs := flag.NewFlagSet("fleetcheck", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(out, usage) }
	fs.BoolVar(&s.live, "live", false, "connect to enrolled workers")
	fs.BoolVar(&custom, "custom-provider", false, "use a provider other than Sortie")
	fs.StringVar(&names, "workers", "", "worker names")
	fs.StringVar(&gust, "gust", "bin/gust", "binary")
	fs.DurationVar(&limit, "timeout", 15*time.Minute, "time limit")
	fs.IntVar(&compareSlots, "compare-slots", 0, "compare one stream with this many")
	fs.BoolVar(&cOnly, "c-objects", false, "check C objects only")
	fs.StringVar(&baseline, "baseline", "", "prior Gust executable")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || limit <= 0 {
		return errors.New("unexpected arguments or invalid timeout. See --help")
	}
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		return errors.New("run this ELF and native worker check on Linux x86-64")
	}
	if os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "" {
		return errors.New("use scripts/headless.sh to run fleetcheck")
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	s.out = out
	var err error
	s.cfg, err = configuration(s.live, names)
	if err != nil {
		return err
	}
	if custom {
		if s.live || names != "" {
			return errors.New("--custom-provider works only with its own simulated workers")
		}
		s.cfg = fleet.Config{Workers: []string{"machine-1", "machine-2", "user@machine-3", "machine-4"}, Provider: "other-tool run {name} now {script}"}
	}
	if compareSlots != 0 {
		s.cfg.WorkerSlots = compareSlots
		if compareSlots < 2 || len(s.cfg.Workers) != 1 {
			return errors.New("--compare-slots needs at least two streams and exactly one worker")
		}
		if err := s.cfg.Validate(); err != nil {
			return err
		}
	}
	s.gust, err = executable(gust)
	if err != nil {
		return fmt.Errorf("build Gust with make build or choose --gust: %w", err)
	}
	if baseline != "" {
		if !cOnly {
			return errors.New("--baseline requires --c-objects")
		}
		if baseline, err = executable(baseline); err != nil {
			return err
		}
	}
	if cOnly && compareSlots != 0 {
		return errors.New("--c-objects and --compare-slots select different suites")
	}
	zigName := os.Getenv("GUST_ZIG")
	if zigName == "" {
		zigName = "zig"
	}
	s.zig, err = executable(zigName)
	if err != nil {
		return err
	}
	s.root, err = os.MkdirTemp("", "gust-fleet-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(s.root)
	s.project = filepath.Join(s.root, "project")
	if err := s.setup(); err != nil {
		return err
	}
	version, err := s.command(ctx, []string{"LC_ALL=C"}, s.zig, "version").Output()
	if err != nil {
		return fmt.Errorf("zig version: %w", err)
	}
	switch {
	case bytes.HasPrefix(version, []byte("0.17.")):
		s.opt = "small"
	case bytes.HasPrefix(version, []byte("0.16.")):
		s.opt = "ReleaseSmall"
	default:
		return errors.New("use a Zig 0.17 or 0.16 toolchain")
	}
	mode := "offline"
	if s.live {
		mode = "live"
	}
	fmt.Fprintf(out, "Fleet check (%s), Zig %s, %s\n", mode, bytes.TrimSpace(version), strings.Join(s.cfg.Workers, ", "))
	fmt.Fprintln(out, "W-HIT counts the worker cache hits included in REMOTE.")
	fmt.Fprintln(out, "C-HIT counts client cache hits. PASS counts compiler pass-throughs.")
	fmt.Fprintln(out, "Transfers show uncompressed file bytes and total wire bytes for accepted actions.")
	fmt.Fprintln(out)
	header := "CHECK      REMOTE  W-HIT  C-HIT  LOCAL  RETRY  PASS       SENT   RECEIVED       WIRE       TIME"
	fmt.Fprintln(out, header)
	if cOnly {
		return s.cObjects(ctx, baseline)
	}
	if compareSlots != 0 {
		return s.compareSlots(ctx, compareSlots)
	}
	if err := s.graph(ctx); err != nil {
		return err
	}
	fmt.Fprintln(out, "\n"+header)
	if err := s.objects(ctx, strings.TrimSpace(string(version))); err != nil {
		return err
	}
	if err := s.automatic(ctx); err != nil {
		return err
	}
	// Session reuse needs the same worker for different action keys.
	one := s
	one.cfg.Workers = s.cfg.Workers[:1]
	if err := one.connections(ctx); err != nil {
		return err
	}
	if err := s.failure(ctx); err != nil {
		return err
	}
	fmt.Fprintln(out, "\nPASS  Native execution, four tests, AArch64 ELF, both caches, session reuse and local retry")
	fmt.Fprintln(out, "\n"+header)
	return s.cObjects(ctx, "")
}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "fleetcheck:", err)
		os.Exit(1)
	}
}
