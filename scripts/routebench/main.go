// Routebench times a generated Zig build across rotated routes with fresh sources
// per round: plain (no Gust), none/remote/auto (GUST_ROUTE), optional -N local cap,
// and @old (--baseline). --repeat=N also times warm, restore (deleted cache), and edit.
package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const buildZig = `const std = @import("std");
pub fn build(b: *std.Build) void {
    const target = b.standardTargetOptions(.{});
    const optimize = b.standardOptimizeOption(.{});
    for (0..%d) |i| {
        const exe = b.addExecutable(.{
            .name = b.fmt("part{d}", .{i}),
            .root_module = b.createModule(.{
                .root_source_file = b.path(b.fmt("src/part{d}.zig", .{i})),
                .target = target,
                .optimize = optimize,
            }),
        });
        b.installArtifact(exe);
    }
}
`

// Each program formats, parses and sorts, so the compiler analyzes a
// realistic share of the standard library.
const partZig = `const std = @import("std");
const Item = struct { name: []const u8, value: u64 };
fn less(_: void, a: Item, b: Item) bool {
    return a.value < b.value;
}
pub fn main() !void {
    var buf: [65536]u8 = undefined;
    var memory = std.heap.FixedBufferAllocator.init(&buf);
    const text = "[{\"name\":\"b\",\"value\":2},{\"name\":\"%s\",\"value\":1}]";
    const parsed = try std.json.parseFromSlice([]Item, memory.allocator(), text, .{});
    std.mem.sort(Item, parsed.value, {}, less);
    std.debug.print("{s} {d}\n", .{ parsed.value[0].name, parsed.value[0].value });
}
`

var routePattern = regexp.MustCompile("^(plain|none|remote|auto)(?:-([1-9][0-9]{0,3}))?(@old)?$")

// Peak single-process RSS (KiB) and disk page-cache writes (0 on tmpfs).
type result struct {
	Route     string `json:"route"`
	Parts     int    `json:"parts"`
	Round     int    `json:"round"`
	Phase     string `json:"phase"`
	WallUS    int64  `json:"wall_us"`
	CPUUS     int64  `json:"client_cpu_us"`
	MemoryKB  int64  `json:"largest_process_kb"`
	WriteKB   int64  `json:"written_kb"`
	Hits      int    `json:"hits"`
	Local     int    `json:"local"`
	Remote    int    `json:"remote"`
	Retries   int    `json:"retries"`
	Received  int64  `json:"received_bytes"`
	Requested *int   `json:"workers_requested,omitempty"`
}

func numbers(s string) ([]int, error) {
	var out []int
	for v := range strings.SplitSeq(s, ",") {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 1024 {
			return nil, fmt.Errorf("invalid count %q", v)
		}
		out = append(out, n)
	}
	return out, nil
}

func generate(dir string, parts int, nonce string) error {
	if err := os.MkdirAll(filepath.Join(dir, "src"), 0700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "build.zig"), fmt.Appendf(nil, buildZig, parts), 0600); err != nil {
		return err
	}
	for i := range parts {
		if err := writePart(dir, i, nonce); err != nil {
			return err
		}
	}
	return nil
}

func writePart(dir string, i int, nonce string) error {
	return os.WriteFile(filepath.Join(dir, "src", fmt.Sprintf("part%d.zig", i)), fmt.Appendf(nil, partZig, nonce), 0600)
}

type bench struct {
	gust, baseline, zig string
	repeat              int
	freshGlobal         bool
	extra               []string
}

func (b bench) command(ctx context.Context, route, dir, cache string) *exec.Cmd {
	m := routePattern.FindStringSubmatch(route)
	exe := b.gust
	if m[3] != "" {
		exe = b.baseline
	}
	env := append(os.Environ(), "GUST_CACHE_DIR="+cache)
	if b.freshGlobal {
		// Every route/round owns its project and cache parent. Retain this
		// compiler cache through that route's warm, restore and edit phases.
		env = slices.DeleteFunc(env, func(v string) bool {
			return strings.HasPrefix(v, "ZIG_LOCAL_CACHE_DIR=") || strings.HasPrefix(v, "ZIG_GLOBAL_CACHE_DIR=")
		})
		env = append(env, "ZIG_GLOBAL_CACHE_DIR="+filepath.Join(filepath.Dir(dir), "zig-global"))
	}
	args := []string{"--trace=json"}
	build := []string{"zig", "build"}
	switch m[1] {
	case "plain":
		exe, args, build = b.zig, nil, build[1:]
	case "none":
		args = append(args, "--local")
	default:
		env = append(env, "GUST_ROUTE="+m[1], "GUST_LOCAL_JOBS="+m[2])
	}
	if (m[1] == "plain" || m[1] == "none") && m[2] != "" {
		build = append(build, "-j"+m[2])
	}
	cmd := exec.CommandContext(ctx, exe, slices.Concat(args, build, b.extra)...)
	cmd.Dir, cmd.Env = dir, env
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 5 * time.Second
	return cmd
}

// count reads the trace and rejects a build that skipped or repeated work.
func count(trace []byte, r *result, hits int) error {
	for lines := bufio.NewScanner(bytes.NewReader(trace)); lines.Scan(); {
		var e struct {
			Event     string
			Cached    bool
			Received  int64 `json:"received_bytes"`
			Requested *int  `json:"workers_requested"`
		}
		if !bytes.HasPrefix(lines.Bytes(), []byte("{")) || json.Unmarshal(lines.Bytes(), &e) != nil {
			continue
		}
		switch e.Event {
		case "hit":
			r.Hits++
		case "local":
			r.Local++
		case "remote":
			r.Remote++
			r.Received += e.Received
			if e.Cached {
				return errors.New("a worker cache answered a changed source")
			}
		case "retry":
			r.Retries++
		case "summary":
			r.Requested = e.Requested
		case "pass":
			return errors.New("unexpected pass event")
		}
	}
	if r.Requested != nil && (*r.Requested < 0 || *r.Requested == 0 && r.Remote+r.Retries > 0) {
		return errors.New("worker reservation count contradicts the trace")
	}
	if r.Hits != hits || r.Hits+r.Local+r.Remote != r.Parts {
		return fmt.Errorf("%d hits, %d local and %d remote actions, expected %d hits of %d", r.Hits, r.Local, r.Remote, hits, r.Parts)
	}
	return nil
}

// build runs one timed build, then checks its trace and its first program.
func (b bench) build(ctx context.Context, r result, project, cache, nonce string, hits int) (result, error) {
	cmd := b.command(ctx, r.Route, project, cache)
	var trace bytes.Buffer
	cmd.Stderr = &trace
	start := time.Now()
	err := cmd.Run()
	r.WallUS = time.Since(start).Microseconds()
	if err != nil {
		return r, fmt.Errorf("%s %s: %w\n%s", r.Route, r.Phase, err, trace.Bytes()[max(0, trace.Len()-2000):])
	}
	r.CPUUS = (cmd.ProcessState.UserTime() + cmd.ProcessState.SystemTime()).Microseconds()
	if use, ok := cmd.ProcessState.SysUsage().(*syscall.Rusage); ok {
		r.MemoryKB, r.WriteKB = int64(use.Maxrss), int64(use.Oublock)/2
	}
	if !strings.HasPrefix(r.Route, "plain") {
		if err := count(trace.Bytes(), &r, hits); err != nil {
			return r, fmt.Errorf("%s %s: %w", r.Route, r.Phase, err)
		}
	}
	if slices.ContainsFunc(b.extra, func(s string) bool { return strings.HasPrefix(s, "-Dtarget") }) {
		return r, nil
	}
	out, err := exec.CommandContext(ctx, filepath.Join(project, "zig-out", "bin", "part0")).CombinedOutput()
	if want := nonce + " 1\n"; err != nil || string(out) != want {
		return r, fmt.Errorf("%s %s: program printed %q, expected %q: %v", r.Route, r.Phase, out, want, err)
	}
	return r, nil
}

func (b bench) measure(ctx context.Context, route string, parts, round int) ([]result, error) {
	dir, err := os.MkdirTemp("", "routebench-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	project, cache := filepath.Join(dir, "project"), filepath.Join(dir, "cache")
	nonce := fmt.Sprintf("%d-%s", time.Now().UnixNano(), route)
	if err := generate(project, parts, nonce); err != nil {
		return nil, err
	}
	var all []result
	step := func(phase string, hits int, keep bool) error {
		r, err := b.build(ctx, result{Route: route, Parts: parts, Round: round, Phase: phase}, project, cache, nonce, hits)
		if keep {
			all = append(all, r)
		}
		return err
	}
	if err := step("cold", 0, true); err != nil || b.repeat == 0 {
		return all, err
	}
	// Outputs >2 s old match by metadata; skip timing the first note-writing repetition.
	time.Sleep(2200 * time.Millisecond)
	for i := range b.repeat + 1 {
		if err := step("warm", parts, i > 0); err != nil {
			return all, err
		}
	}
	for range b.repeat {
		for _, name := range []string{".zig-cache", "zig-out"} {
			if err := os.RemoveAll(filepath.Join(project, name)); err != nil {
				return all, err
			}
		}
		if err := step("restore", parts, true); err != nil {
			return all, err
		}
	}
	for i := range b.repeat {
		nonce = fmt.Sprintf("%d-edit%d", time.Now().UnixNano(), i)
		if err := writePart(project, 0, nonce); err != nil {
			return all, err
		}
		if err := step("edit", parts-1, true); err != nil {
			return all, err
		}
	}
	return all, nil
}

func median(values []int64) int64 {
	slices.Sort(values)
	n := len(values)
	return (values[(n-1)/2] + values[n/2]) / 2
}

func run(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("routebench", flag.ContinueOnError)
	var b bench
	flags.StringVar(&b.gust, "gust", "bin/gust", "Gust executable")
	flags.StringVar(&b.baseline, "baseline", "", "older Gust executable for routes ending in @old")
	flags.StringVar(&b.zig, "zig", cmp.Or(os.Getenv("GUST_ZIG"), "zig"), "Zig executable for the plain route")
	flags.IntVar(&b.repeat, "repeat", 0, "warm, restore and edit builds to time after each cold one")
	flags.BoolVar(&b.freshGlobal, "fresh-global", false, "give each route and round a fresh client Zig global cache")
	routes := flags.String("routes", "none,remote,auto", "comma-separated routes")
	partList := flags.String("parts", "1,4,16", "comma-separated numbers of programs")
	rounds := flags.Int("rounds", 3, "rounds per combination")
	file := flags.String("out", "", "also write each run as a JSON line to this file")
	if err := flags.Parse(args); err != nil {
		return err
	}
	b.extra = flags.Args()
	parts, err := numbers(*partList)
	if err != nil {
		return err
	}
	names := strings.Split(*routes, ",")
	for _, name := range names {
		if !routePattern.MatchString(name) {
			return fmt.Errorf("invalid route %q", name)
		}
		if strings.HasSuffix(name, "@old") && b.baseline == "" {
			return fmt.Errorf("route %q needs --baseline", name)
		}
	}
	if *rounds < 1 || b.repeat < 0 {
		return errors.New("--rounds must be positive and --repeat not negative")
	}
	for _, exe := range []*string{&b.gust, &b.baseline} {
		if *exe != "" {
			if *exe, err = filepath.Abs(*exe); err != nil {
				return err
			}
		}
	}
	log := io.Discard
	if *file != "" {
		f, err := os.Create(*file)
		if err != nil {
			return err
		}
		defer f.Close()
		log = f
	}
	fmt.Fprintf(out, "%-6s %-8s %-10s %11s %11s %11s %11s %9s %9s %5s %6s %7s %8s\n", "PARTS", "PHASE", "ROUTE", "MEDIAN", "BEST", "WORST", "CLIENT CPU", "MEMORY", "WRITTEN", "HITS", "LOCAL", "REMOTE", "RETRIES")
	for _, n := range parts {
		var all []result
		for round := range *rounds {
			for i := range names {
				results, err := b.measure(ctx, names[(i+round)%len(names)], n, round)
				for _, r := range results {
					line, _ := json.Marshal(r)
					if _, err := fmt.Fprintf(log, "%s\n", line); err != nil {
						return err
					}
				}
				if err != nil {
					return err
				}
				all = append(all, results...)
			}
		}
		for _, phase := range []string{"cold", "warm", "restore", "edit"} {
			for _, name := range names {
				var wall, cpu, memory, written []int64
				var hits, local, remote, retries int
				for _, r := range all {
					if r.Phase != phase || r.Route != name {
						continue
					}
					wall, cpu = append(wall, r.WallUS), append(cpu, r.CPUUS)
					memory, written = append(memory, r.MemoryKB), append(written, r.WriteKB)
					hits, local, remote, retries = hits+r.Hits, local+r.Local, remote+r.Remote, retries+r.Retries
				}
				if len(wall) == 0 {
					continue
				}
				ms := func(us int64) string { return fmt.Sprintf("%.1f ms", float64(us)/1000) }
				mib := func(kb int64) string { return fmt.Sprintf("%.1f MiB", float64(kb)/1024) }
				mid := median(wall)
				fmt.Fprintf(out, "%-6d %-8s %-10s %11s %11s %11s %11s %9s %9s %5d %6d %7d %8d\n", n, phase, name, ms(mid), ms(wall[0]), ms(wall[len(wall)-1]), ms(median(cpu)), mib(median(memory)), mib(median(written)), hits, local, remote, retries)
			}
		}
	}
	return nil
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "routebench:", err)
		os.Exit(1)
	}
}
