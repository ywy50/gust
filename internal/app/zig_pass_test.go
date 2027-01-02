//go:build linux

package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// zigProject runs one Zig project with isolated homes, project caches and no workers.
type zigProject struct {
	t                  testing.TB
	root, zig, version string
	env                []string
	stdin              *os.File
}

func newZigProject(t testing.TB, root string, files map[string]string) *zigProject {
	t.Helper()
	name := os.Getenv("GUST_TEST_ZIG")
	if name == "" {
		t.Skip("set GUST_TEST_ZIG to a Zig compiler")
	}
	z, err := exec.LookPath(name)
	if err != nil {
		t.Fatal(err)
	}
	version, err := exec.CommandContext(t.Context(), z, "version").Output()
	if err != nil {
		t.Fatal(err)
	}
	global, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	p := &zigProject{t: t, root: root, zig: z, version: strings.TrimSpace(string(version)), env: []string{
		"HOME=" + root, "PATH=" + os.Getenv("PATH"), "ZIG_GLOBAL_CACHE_DIR=" + filepath.Join(global, "zig"),
		"GUST_CACHE_DIR=" + filepath.Join(root, "gust"), "GUST_ZIG=" + z, "GUST_WORKERS=off", "NO_COLOR=1", "LC_ALL=C",
		"GUST_ZIG_SHIM=" + os.Getenv("GUST_TEST_SHIM"),
	}}
	for name, data := range files {
		p.write(name, data)
	}
	return p
}

func (p *zigProject) write(name, data string) {
	p.t.Helper()
	path := filepath.Join(p.root, "project", name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		p.t.Fatal(err)
	}
	// A running build must never read half a file.
	if err := os.WriteFile(path+".new", []byte(data), 0600); err != nil {
		p.t.Fatal(err)
	}
	if err := os.Rename(path+".new", path); err != nil {
		p.t.Fatal(err)
	}
}

func (p *zigProject) command(tool string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(p.t.Context(), tool, args...)
	cmd.Dir = filepath.Join(p.root, "project")
	cmd.Env = p.env
	if p.stdin != nil {
		cmd.Stdin = p.stdin
	}
	return cmd
}

// traceEvents returns the JSON events between other lines on stderr.
func traceEvents(t testing.TB, log []byte) []event {
	t.Helper()
	var events []event
	for line := range bytes.Lines(log) {
		if !bytes.HasPrefix(line, []byte(`{"event"`)) {
			continue
		}
		var e event
		if err := json.Unmarshal(line, &e); err != nil {
			t.Fatalf("%v: %s", err, line)
		}
		events = append(events, e)
	}
	return events
}

// Two steps always stay with Zig. Zig 0.17 lets kept choose incremental
// compilation for itself and lib refuse it, and linked has an input that Gust cannot track.
var passProject = map[string]string{
	"build.zig": `const std = @import("std");
pub fn build(b: *std.Build) void {
    const target = b.standardTargetOptions(.{});
    const optimize = b.standardOptimizeOption(.{});
    const obj = b.addObject(.{ .name = "obj", .root_module = b.createModule(.{ .root_source_file = b.path("obj.zig"), .target = target, .optimize = optimize }) });
    const lib = b.addLibrary(.{ .name = "lib", .root_module = b.createModule(.{ .root_source_file = b.path("obj.zig"), .target = target, .optimize = optimize }) });
    const app = b.createModule(.{ .root_source_file = b.path("main.zig"), .target = target, .optimize = optimize });
    app.addObject(obj);
    const exe = b.addExecutable(.{ .name = "app", .root_module = app });
    const kept = b.addExecutable(.{ .name = "kept", .root_module = b.createModule(.{ .root_source_file = b.path("kept.zig"), .target = target, .optimize = optimize }) });
    if (@hasField(std.Build.Step.Compile, "incremental")) {
        kept.incremental = true;
        lib.incremental = false;
    }
    const linked = b.addExecutable(.{ .name = "linked", .root_module = b.createModule(.{ .root_source_file = b.path("link.zig"), .target = target, .optimize = optimize }) });
    // Never run the tests. Zig 0.16.0 can link a crashing one with -fincremental.
    const tests = b.addTest(.{ .name = "tests", .root_module = app });
    for ([_]*std.Build.Step.Compile{ lib, exe, kept, linked, tests }) |step| b.installArtifact(step);
}
`,
	"obj.zig": "export fn add(a: c_int, b: c_int) c_int {\n    return a + b;\n}\n",
	"main.zig": `const std = @import("std");
extern fn add(c_int, c_int) c_int;
pub fn main() void {
    std.debug.print("{d}\n", .{add(1, 2)});
}
test {
    try std.testing.expect(add(1, 2) == 3);
}
`,
	"kept.zig": "pub fn main() void {}\n",
}

func TestEveryZigCompileStepIsTraced(t *testing.T) {
	p := newZigProject(t, t.TempDir(), passProject)
	if err := os.Symlink("kept.zig", filepath.Join(p.root, "project/link.zig")); err != nil {
		t.Fatal(err)
	}
	gust := gustBinary(t)
	// Zig itself names every compiler it starts.
	compile := regexp.MustCompile(`(?m)^(?:info\(verbose\): )?\S+ (build-exe|build-lib|build-obj|test|test-obj) .*--name (\S+) .*--listen=-`)
	const incremental = "incremental compilation stays with Zig"
	for _, args := range [][]string{{"--verbose"}, {"--verbose", "-fincremental"}} {
		for _, trace := range []string{"--trace=json", "--trace"} {
			for _, dir := range []string{".zig-cache", "zig-out"} {
				if err := os.RemoveAll(filepath.Join(p.root, "project", dir)); err != nil {
					t.Fatal(err)
				}
			}
			log, err := p.command(gust, append([]string{trace, "zig", "build"}, args...)...).CombinedOutput()
			if err != nil {
				t.Fatalf("%v: %v\n%s", args, err, log)
			}
			var started []string
			for _, m := range compile.FindAllSubmatch(log, -1) {
				started = append(started, string(m[2]))
			}
			want := []string{"app", "kept", "lib", "linked", "obj", "tests"}
			if strings.HasPrefix(p.version, "0.17.") {
				want = []string{"app", "configurer", "kept", "lib", "linked", "obj", "tests"}
			}
			if slices.Sort(started); !slices.Equal(started, want) {
				t.Fatalf("Zig started %q, want %q\n%s", started, want, log)
			}
			passed := func(name string) bool {
				if strings.HasPrefix(p.version, "0.17.") && name != "linked" {
					return name == "kept" || len(args) > 1 && name != "configurer" && name != "lib"
				}
				return len(args) > 1 || name == "linked"
			}
			if trace == "--trace" {
				for _, name := range started {
					line := regexp.MustCompile(`(?m)^gust: (hit|local|script) .*\b(` + name + `|build\.zig)\b`)
					if passed(name) {
						line = regexp.MustCompile(`(?m)^gust: pass      ` + name + `   \S`)
					}
					if !line.Match(log) {
						t.Errorf("%v: no text event for %s\n%s", args, name, log)
					}
				}
				continue
			}
			var traced []string
			for _, e := range traceEvents(t, log) {
				if e.Event == "summary" {
					continue
				}
				traced = append(traced, e.Name)
				if (e.Event == "pass") != passed(e.Name) || e.Event == "pass" && e.Name != "linked" && e.Reason != incremental {
					t.Errorf("%v: %+v", args, e)
				}
			}
			if slices.Sort(traced); !slices.Equal(traced, started) {
				t.Errorf("%v: Zig started %q, but the trace has %q\n%s", args, started, traced, log)
			}
		}
	}
}

// A compiler that reports its arguments proves that Gust changes nothing.
func TestWholeZigBuildPassIsTracedOnce(t *testing.T) {
	root := t.TempDir()
	zig := filepath.Join(root, "zig")
	if err := os.WriteFile(zig, []byte("#!/bin/sh\necho \"$*\"\nexit 7\n"), 0700); err != nil {
		t.Fatal(err)
	}
	gust := gustBinary(t)
	for _, tc := range []struct{ args, reason string }{
		{"build --watch -fincremental", "-fincremental with --watch stays with Zig"},
		{"build run --webui=[::1]:0 -fincremental", "-fincremental with --webui stays with Zig"},
		{"build test --fuzz -fincremental", "-fincremental with --fuzz stays with Zig"},
		{"build --listen=- -fincremental", "-fincremental with --listen stays with Zig"},
		{"build --time-report", "--time-report stays with Zig"},
		{"build-exe a.zig --listen=-", "an interactive compiler stays with Zig"},
		{"build --help", ""},
		{"version", ""},
	} {
		for _, trace := range []string{"--trace=json", "--trace"} {
			args := strings.Fields(tc.args)
			cmd := exec.CommandContext(t.Context(), gust, append([]string{trace, "zig"}, args...)...)
			cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + root, "GUST_ZIG=" + zig, "GUST_WORKERS=off"}
			var out, log bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &log
			err := cmd.Run()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 7 || out.String() != tc.args+"\n" {
				t.Fatalf("%s: %v %q", tc.args, err, out.String())
			}
			want := ""
			if tc.reason != "" {
				want = "gust: pass      " + tc.reason + "\n"
				if trace == "--trace=json" {
					events := traceEvents(t, log.Bytes())
					if len(events) != 1 || events[0].Event != "pass" || events[0].Command != args[0] || events[0].Reason != tc.reason {
						t.Errorf("%s: %s", tc.args, log.String())
					}
					continue
				}
			}
			if log.String() != want {
				t.Errorf("%s: %q, want %q", tc.args, log.String(), want)
			}
		}
	}
}
