// Command zigsurvey ranks compiler pass-throughs in isolated Zig builds.
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const usage = `USAGE
  scripts/headless.sh go run ./scripts/zigsurvey [options] --public
  scripts/headless.sh go run ./scripts/zigsurvey [options] --project DIR [-- build arguments]

INPUTS
  --public        Download the pinned public survey (requires zig and zig16)
  --public-c      Download pinned C packages and rank why steps are not cached
                  or cannot use a worker
  --project DIR   Use one trusted project with dependencies already in zig-pkg

OPTIONS
  --check-shared  Require clean hits for pinned shared links (with --public)
  --gust PATH     Gust executable (default bin/gust)
  --zig PATH      Project compiler or public Zig 0.17.1 (default zig)
  --zig16 PATH    Public Zig 0.16.0 (default zig16)
  --samples N     Plain, cold and clean triples per project (default 1)
  --jobs N        Jobs per build (default 2)
  --timeout T     Time limit for the whole survey (default 15m)

EXAMPLES
  scripts/headless.sh go run ./scripts/zigsurvey --project examples/zig -- -Doptimize=small
  scripts/headless.sh go run ./scripts/zigsurvey --public --samples 3
`

type options struct {
	gust, zig, zig16, project string
	public, publicC           bool
	checkShared               bool
	jobs, samples             int
	timeout                   time.Duration
}
type project struct {
	name, dir, zig string
	args           []string
	library        string
}

func parse(args []string, w io.Writer) (options, []string, error) {
	var o options
	f := flag.NewFlagSet("zigsurvey", flag.ContinueOnError)
	f.SetOutput(w)
	f.Usage = func() { fmt.Fprint(w, usage) }
	f.StringVar(&o.gust, "gust", "bin/gust", "")
	f.StringVar(&o.zig, "zig", "zig", "")
	f.StringVar(&o.zig16, "zig16", "zig16", "")
	f.StringVar(&o.project, "project", "", "")
	f.BoolVar(&o.public, "public", false, "")
	f.BoolVar(&o.publicC, "public-c", false, "")
	f.BoolVar(&o.checkShared, "check-shared", false, "")
	f.IntVar(&o.jobs, "jobs", 2, "")
	f.IntVar(&o.samples, "samples", 1, "")
	f.DurationVar(&o.timeout, "timeout", 15*time.Minute, "")
	if err := f.Parse(args); err != nil {
		return o, nil, err
	}
	download := o.public || o.publicC
	if o.public && o.publicC || download == (o.project != "") || download && f.NArg() > 0 {
		return o, nil, errors.New("choose --public, --public-c or --project DIR with optional build arguments")
	}
	if o.checkShared && !o.public {
		return o, nil, errors.New("--check-shared requires --public")
	}
	if o.jobs < 1 || o.samples < 1 || o.timeout <= 0 {
		return o, nil, errors.New("jobs, samples and timeout must be positive")
	}
	return o, f.Args(), nil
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

// Only project inputs, the selected toolchain and system tools are visible
// to build scripts. Exclude user outputs, credentials and live workers.
func sandbox(p project, gust, root string) ([]string, error) {
	entries, err := os.ReadDir(p.dir)
	if err != nil {
		return nil, err
	}
	args := []string{"--unshare-all", "--die-with-parent", "--new-session",
		"--tmpfs", "/tmp", "--dev", "/dev", "--proc", "/proc", "--tmpfs", "/build",
		"--ro-bind", p.zig, "/zig/zig", "--ro-bind", filepath.Join(filepath.Dir(p.zig), "lib"), "/zig/lib",
		"--ro-bind", gust, "/gust"}
	for _, dir := range []string{"/usr", "/lib", "/lib64", "/bin", "/etc/os-release"} {
		args = append(args, "--ro-bind", dir, dir)
	}
	for _, e := range entries {
		name := e.Name()
		if slices.Contains([]string{".git", ".scratch", ".zig-cache", "zig-out"}, name) {
			continue
		}
		if e.Type()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("unsupported top-level symlink %q", name)
		}
		args = append(args, "--ro-bind", filepath.Join(p.dir, name), "/build/"+name)
	}
	for _, dir := range []string{"zig", "gust", ".zig-cache", "zig-out"} {
		dest := "/build/" + dir
		if dir == "zig" || dir == "gust" {
			dest = "/cache/" + dir
		}
		args = append(args, "--bind", filepath.Join(root, dir), dest)
	}
	// Measure inside the sandbox. The outer bubblewrap process does not
	// include the compiler's CPU and peak RSS in its own wait status.
	return append(args, "--remount-ro", "/build", "--chdir", "/build", "--", "/usr/bin/time", "-f", "\nZIGSURVEY %U %S %M %I %O"), nil
}

func usageRow(data []byte) (string, error) {
	// GNU time writes its result last. Do not copy the compiler transcript.
	data = bytes.TrimSpace(data)
	return formatUsage(string(data[bytes.LastIndexByte(data, '\n')+1:]))
}

func formatUsage(line string) (string, error) {
	fields := strings.Fields(line)
	if len(fields) != 6 || fields[0] != "ZIGSURVEY" {
		return "", errors.New("missing GNU time result")
	}
	var cpu time.Duration
	for _, s := range fields[1:3] {
		d, err := time.ParseDuration(s + "s")
		if err != nil || d < 0 {
			return "", fmt.Errorf("invalid CPU time %q", s)
		}
		cpu += d
	}
	var counters [3]uint64
	for i, s := range fields[3:] {
		v, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			return "", err
		}
		counters[i] = v
	}
	return fmt.Sprintf("%9d %9d %9d %9d", cpu.Milliseconds(), counters[0], counters[1]/2, counters[2]/2), nil
}

func (o options) measure(ctx context.Context, p project, root string, r ranking, c coverage, w io.Writer) error {
	z, err := executable(p.zig)
	if err != nil {
		return err
	}
	p.zig = z
	base, err := sandbox(p, o.gust, root)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(root, "zig"), 0700); err != nil {
		return err
	}
	fmt.Fprintf(w, "\n%s\n%-9s %5s %5s %5s %9s %9s %9s %9s %9s\n", p.name, "PHASE", "HIT", "LOCAL", "PASS", "WALL ms", "CPU ms", "RSS KiB", "READ KiB", "WRITE KiB")
	var ref, cold snapshot
	allowed := map[string]bool{}
	for round := 0; round < o.samples; round++ {
		for _, phase := range []string{"prepare", "plain", "cold", "clean"} {
			if phase == "prepare" && round > 0 {
				continue
			}
			dirs := []string{".zig-cache", "zig-out"}
			if phase != "clean" {
				dirs = append(dirs, "gust")
			}
			for _, d := range dirs {
				path := filepath.Join(root, d)
				if err := os.RemoveAll(path); err != nil {
					return err
				}
				if err := os.Mkdir(path, 0700); err != nil {
					return err
				}
			}
			trace := phase == "cold" || phase == "clean"
			args := slices.Clone(base)
			if trace {
				args = append(args, "/gust", "--local", "--trace=json", "zig")
			} else {
				args = append(args, "/zig/zig")
			}
			args = append(args, "build", "--summary", "all", fmt.Sprintf("-j%d", o.jobs))
			cmd := exec.CommandContext(ctx, "bwrap", append(args, p.args...)...)
			cmd.Env = []string{"PATH=/zig:/usr/bin:/bin", "HOME=/tmp", "LC_ALL=C", "NO_COLOR=1", "ZIG_GLOBAL_CACHE_DIR=/cache/zig", "GUST_CACHE_DIR=/cache/gust", "GUST_WORKERS=off", "GUST_KEEPALIVE=off"}
			cmd.WaitDelay = 3 * time.Second
			start := time.Now()
			data, err := cmd.CombinedOutput()
			elapsed := time.Since(start)
			if err != nil {
				return fmt.Errorf("%s: %w\n%s", phase, err, data)
			}
			files, err := outputs(filepath.Join(root, "zig-out"), p.library)
			if err != nil {
				return err
			}
			if phase == "prepare" {
				ref = files
				continue
			}
			if err := ref.compare(files, allowed, phase == "plain"); err != nil {
				return fmt.Errorf("%s: %w", phase, err)
			}
			counts := "    -     -     -"
			if trace {
				tr, err := inspect(data)
				if err != nil {
					return fmt.Errorf("%s: %w\n%s", phase, err, data)
				}
				if phase == "cold" && tr.Summary.Hits != 0 {
					return errors.New("unexpected cold client hit")
				}
				if o.checkShared && p.library != "" {
					if phase == "cold" {
						cold = files
					}
					if err := p.checkShared(phase, tr, cold, files); err != nil {
						return err
					}
				}
				counts = fmt.Sprintf("%5d %5d %5d", tr.Summary.Hits, tr.Summary.Local, tr.Summary.Pass)
				if phase == "clean" {
					c.collect(p.name, tr)
					if err := r.collect(w, p.name, tr, data); err != nil {
						return err
					}
				}
			}
			resources, err := usageRow(data)
			if err != nil {
				return err
			}
			fmt.Fprintf(w, "%-9s %s %9d %s\n", phase, counts, elapsed.Milliseconds(), resources)
		}
	}
	fmt.Fprintf(w, "  %d installed paths verified\n", len(ref))
	for _, k := range slices.Sorted(maps.Keys(allowed)) {
		fmt.Fprintf(w, "  RUNPATH cache ID varies in plain Zig  %s\n", k)
	}
	return nil
}

func prerequisites(system, arch string) error {
	if system != "linux" || arch != "amd64" {
		return errors.New("zigsurvey requires Linux x86-64")
	}
	_, err := exec.LookPath("bwrap")
	return err
}

func run(parent context.Context, args []string, out io.Writer) error {
	o, extra, err := parse(args, out)
	if err != nil {
		return err
	}
	if err := prerequisites(runtime.GOOS, runtime.GOARCH); err != nil {
		return err
	}
	if o.gust, err = executable(o.gust); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(parent, o.timeout)
	defer cancel()
	root, err := os.MkdirTemp("", "gust-survey-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)
	var cases []project
	if o.public || o.publicC {
		cases, err = o.publicProjects(ctx, root)
		if err != nil {
			return err
		}
	} else {
		dir, err := filepath.Abs(o.project)
		if err != nil {
			return err
		}
		cases = []project{{filepath.Base(dir), dir, o.zig, extra, ""}}
	}
	totals, reasons := ranking{}, coverage{counts{}, counts{}}
	for _, p := range cases {
		if err := o.measure(ctx, p, filepath.Join(root, p.name+"-work"), totals, reasons, out); err != nil {
			return fmt.Errorf("%s: %w", p.name, err)
		}
	}
	totals.print(out)
	reasons.uncached.print(out, "NOT RESTORED   Steps that a clean build had to repeat")
	reasons.client.print(out, "CLIENT ONLY    Steps with C code that no worker may compile")
	return nil
}

func main() { os.Exit(entry(os.Args[1:], os.Stdout, os.Stderr)) }

func entry(args []string, out, errout io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, args, out); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(errout, "zigsurvey:", err)
		return 1
	}
	return 0
}
