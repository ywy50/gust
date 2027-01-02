//go:build linux && amd64

package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

var keepProject = map[string]string{
	"build.zig": `const std = @import("std");
pub fn build(b: *std.Build) void {
    const target = b.standardTargetOptions(.{});
    const optimize = b.standardOptimizeOption(.{});
    const options = b.addOptions();
    options.addOption(u32, "extra", b.option(u32, "extra", "A build option") orelse 0);
    const root = b.createModule(.{ .root_source_file = b.path("main.zig"), .target = target, .optimize = optimize });
    root.addOptions("options", options);
    b.installArtifact(b.addExecutable(.{ .name = "app", .root_module = root }));
    b.installArtifact(b.addTest(.{ .name = "checks", .root_module = root }));
}
`,
	"main.zig": `const std = @import("std");
const part = @import("part.zig");
pub fn main() u8 {
    std.debug.print("{s} {any} {d} {s}", .{ part.name(), part.value(), @import("options").extra, @embedFile("data.txt") });
    return part.code;
}
test {
    try std.testing.expect(part.code == 3);
}
`,
	"part.zig": keepPart,
	"data.txt": "data",
}

const keepPart = `pub const code: u8 = 3;
pub fn name() []const u8 {
    return "one";
}
pub fn value() u32 {
    return 1;
}
`

// keepBuild returns the traced events by step name, and the exit code with
// the compile errors.
func keepBuild(t *testing.T, p *zigProject, gust string, args ...string) (map[string]event, string) {
	t.Helper()
	log, err := p.command(gust, append([]string{"--trace=json", "zig", "build"}, args...)...).CombinedOutput()
	events := map[string]event{}
	for _, e := range traceEvents(t, log) {
		if e.Name != "" && e.Event != "script" && e.Event != "retry" {
			name := e.Name
			if e.Event == "unkept" {
				name += " unkept" // The compile itself has its own event.
			}
			if _, twice := events[name]; twice {
				t.Fatalf("two events for %s\n%s", name, log)
			}
			events[name] = e
		}
	}
	return events, keepFailure(t, log, err)
}

var compileError = regexp.MustCompile(`(?m)^\S+: error: .*`)

func keepFailure(t *testing.T, log []byte, err error) string {
	t.Helper()
	if err == nil {
		return ""
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		t.Fatal(err)
	}
	found := compileError.FindAllString(string(log), -1)
	if slices.Sort(found); len(found) == 0 {
		t.Fatalf("no compile error: %v\n%s", err, log)
	}
	return fmt.Sprintf("exit %d\n%s", exit.ExitCode(), strings.Join(slices.Compact(found), "\n"))
}

// behavior runs the installed program and its tests.
func behavior(t *testing.T, dir string) string {
	t.Helper()
	var all strings.Builder
	for _, name := range []string{"app", "checks"} {
		cmd := exec.CommandContext(t.Context(), filepath.Join(dir, "zig-out/bin", name))
		out, err := cmd.CombinedOutput()
		if cmd.ProcessState == nil {
			t.Fatal(err)
		}
		if name == "checks" {
			out = nil // Stack traces name files in the build directory.
		}
		fmt.Fprintf(&all, "%s: %s, %q\n", name, cmd.ProcessState, out)
	}
	return all.String()
}

// processes finds everything that a test started, by a path in its arguments.
func processes(t *testing.T, root, part string) []int {
	t.Helper()
	files, err := filepath.Glob("/proc/[0-9]*/cmdline")
	if err != nil {
		t.Fatal(err)
	}
	var found []int
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err == nil && bytes.Contains(data, []byte(root)) && bytes.Contains(data, []byte(part)) {
			pid, _ := strconv.Atoi(filepath.Base(filepath.Dir(file)))
			found = append(found, pid)
		}
	}
	return found
}

func keepUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(60 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting until", what)
		}
	}
}

func newKeepProject(t *testing.T) (*zigProject, string) {
	t.Helper()
	p := newZigProject(t, t.TempDir(), keepProject)
	if !strings.HasPrefix(p.version, "0.17.") {
		t.Skip("compilers are kept with Zig 0.17 only")
	}
	gust := gustBinary(t)
	t.Cleanup(func() {
		cmd := exec.Command(gust, "compilers", "stop")
		cmd.Env = p.env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%v: %s", err, out)
		}
		keepUntil(t, "every kept process ended", func() bool { return len(processes(t, p.root, "")) == 0 })
	})
	return p, gust
}

func stored(t *testing.T, p *zigProject) []string {
	t.Helper()
	var files []string
	for _, part := range []string{"actions", "blobs", "tmp"} {
		err := filepath.WalkDir(filepath.Join(p.root, "gust", part), func(path string, _ fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) {
				return nil // before the first build
			}
			files = append(files, path)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return files
}

func TestKeptCompilerFollowsEdits(t *testing.T) {
	p, gust := newKeepProject(t)
	p.env = append(p.env, "GUST_ZIG_KEEP=on")
	followEdits(t, p, gust, nil)
}

// followEdits compares every kind of edit with a clean plain build. remote, if
// set, checks each event of a build that uses workers.
func followEdits(t *testing.T, p *zigProject, gust string, remote func(t *testing.T, e event)) {
	project := filepath.Join(p.root, "project")
	edit := func(pairs ...string) func() {
		return func() { p.write("part.zig", strings.NewReplacer(pairs...).Replace(keepPart)) }
	}
	compilers := map[string]bool{}
	for _, step := range []struct {
		name        string
		edit        func()
		event, want string // of both steps. want is the beginning of the reason
		args        []string
	}{
		{"first build", func() {}, "unkept", "first build", nil},
		{"body", edit("one", "two"), "kept", "started: no compiler was running", nil},
		{"another body", edit("one", "three"), "kept", "updated", nil},
		{"new function", edit("return 1;", "return helper();", "pub const code", "fn helper() u32 {\n    return 77;\n}\npub const code"), "kept", "updated", nil},
		{"changed type", edit("u32", "struct { a: u64 }", "return 1", "return .{ .a = 1 << 40 }"), "kept", "updated", nil},
		{"exit code", edit("u8 = 3", "u8 = 9"), "kept", "updated", nil},
		{"error", edit("return 1", "return missing"), "kept", "updated", nil},
		{"error again", edit("return 1", "return missing", "one", "six"), "kept", "updated", nil},
		{"fix", edit("return 1", "return 2"), "kept", "updated", nil},
		{"syntax error", edit("pub fn value", "pub value"), "kept", "updated", nil},
		{"syntax fix", edit("return 1", "return 3"), "kept", "updated", nil},
		{"undone edit", edit("return 1", "return 2"), "kept", "updated", nil},
		{"no edit", func() {}, "kept", "updated", nil},
		{"new file", func() {
			p.write("new.zig", "pub const v: u32 = 5;\n")
			edit("return 1", "return @import(\"new.zig\").v")()
		}, "kept", "started: the set of input files", nil},
		{"edited new file", func() { p.write("new.zig", "pub const v: u32 = 6;\n") }, "kept", "updated", nil},
		{"deleted file", func() {
			if err := os.Remove(filepath.Join(project, "new.zig")); err != nil {
				t.Fatal(err)
			}
			edit("one", "after")()
		}, "kept", "started: the set of input files", nil},
		{"embedded data", func() { p.write("data.txt", "new data") }, "kept", "started: data.txt changed", nil},
		{"edit with the old time", func() {
			path := filepath.Join(project, "part.zig")
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			edit("one", "AFTER")()
			if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
				t.Fatal(err)
			}
		}, "kept", "started: part.zig changed but kept", nil},
		{"build option", func() {}, "unkept", "first build", []string{"-Dextra=5"}},
		{"edit with the option", edit("one", "option"), "kept", "started: no compiler was running", []string{"-Dextra=5"}},
		{"back to the first build", func() {
			p.write("data.txt", "data")
			edit()()
		}, "hit", "", nil},
	} {
		if !t.Run(step.name, func(t *testing.T) {
			before := stored(t, p)
			step.edit()
			events, failure := keepBuild(t, p, gust, step.args...)
			for _, name := range []string{"app", "checks"} {
				e := events[name]
				if step.event == "unkept" {
					if e.Event != "local" && (remote == nil || e.Event != "remote") {
						t.Errorf("%s: %+v", name, e)
					}
					e = events[name+" unkept"]
				}
				want := step.want
				if remote != nil && e.Event == "kept" {
					remote(t, e)
					if failure != "" {
						want = "compile errors"
					} else if step.name == "edit with the old time" {
						want = "updated" // The worker writes a new file.
					}
				}
				if e.Event != step.event || !strings.HasPrefix(e.Reason, want) {
					t.Errorf("%s: %+v", name, e)
				}
			}
			if after := stored(t, p); step.event == "kept" && !slices.Equal(before, after) {
				t.Errorf("Gust's store changed: %q", after)
			}
			if step.event == "kept" && remote == nil {
				running := processes(t, p.root, "-fincremental")
				if len(running) < 2 {
					t.Errorf("kept compilers: %v", running)
				}
				for _, pid := range running {
					compilers[strconv.Itoa(pid)] = true
				}
			}
			clean := filepath.Join(t.TempDir(), "project")
			if err := os.CopyFS(clean, os.DirFS(project)); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{".zig-cache", "zig-out"} {
				if err := os.RemoveAll(filepath.Join(clean, name)); err != nil {
					t.Fatal(err)
				}
			}
			plain := exec.CommandContext(t.Context(), p.zig, append([]string{"build"}, step.args...)...)
			plain.Dir, plain.Env = clean, p.env
			log, err := plain.CombinedOutput()
			if want := keepFailure(t, log, err); failure != want {
				t.Fatalf("got %s\nplain Zig: %s", failure, want)
			}
			if failure != "" {
				return
			}
			if got, want := behavior(t, project), behavior(t, clean); got != want {
				t.Errorf("got %s\nplain Zig: %s", got, want)
			}
		}) {
			t.FailNow()
		}
	}
	t.Logf("%d compilers in total", len(compilers))
}

func TestPlainZigIsNotBlocked(t *testing.T) {
	p, gust := newKeepProject(t)
	plainEnv := p.env
	p.env = append(slices.Clone(p.env), "GUST_ZIG_KEEP=on")
	keepBuild(t, p, gust)
	p.write("part.zig", strings.Replace(keepPart, "one", "two", 1))
	keepBuild(t, p, gust)
	kept := processes(t, p.root, "-fincremental")
	if len(kept) != 2 {
		t.Fatalf("kept compilers: %v", kept)
	}
	for _, pid := range kept {
		files, err := filepath.Glob(fmt.Sprintf("/proc/%d/fdinfo/*", pid))
		if err != nil || len(files) == 0 {
			t.Fatalf("compiler %d: %v", pid, err)
		}
		for _, file := range files {
			if data, _ := os.ReadFile(file); bytes.Contains(data, []byte("\nlock:")) {
				t.Errorf("an idle compiler holds a lock: %s", data)
			}
		}
	}
	p.write("part.zig", strings.Replace(keepPart, "one", "three", 1))
	for _, args := range [][]string{{"build"}, {"build", "-fincremental"}} {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
		cmd := exec.CommandContext(ctx, p.zig, args...)
		cmd.Dir, cmd.Env = filepath.Join(p.root, "project"), plainEnv
		out, err := cmd.CombinedOutput()
		cancel()
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		if got := behavior(t, cmd.Dir); !strings.Contains(got, `"three`) {
			t.Errorf("%v: %s", args, got)
		}
	}
	p.write("part.zig", strings.Replace(keepPart, "one", "four", 1))
	events, _ := keepBuild(t, p, gust)
	if e := events["app"]; e.Event != "kept" || !strings.HasPrefix(e.Reason, "updated") {
		t.Errorf("%+v", e)
	}
	if got := behavior(t, filepath.Join(p.root, "project")); !strings.Contains(got, `"four`) {
		t.Error(got)
	}
	if now := processes(t, p.root, "-fincremental"); !slices.Equal(now, kept) {
		t.Errorf("compilers %v became %v", kept, now)
	}
}

func TestKeptCompilersEnd(t *testing.T) {
	p, gust := newKeepProject(t)
	env := p.env
	gone := func() bool { return len(processes(t, p.root, "")) == 0 }
	edits := 0
	edit := func() {
		edits++
		p.write("part.zig", strings.Replace(keepPart, "one", fmt.Sprint("edit ", edits), 1))
	}
	p.env = append(slices.Clone(env), "GUST_ZIG_KEEP=1s")
	keepBuild(t, p, gust)
	edit()
	if events, _ := keepBuild(t, p, gust); events["app"].Event != "kept" {
		t.Fatalf("%+v", events)
	}
	keepUntil(t, "idle compilers and their keeper ended", gone)

	p.env = append(slices.Clone(env), "GUST_ZIG_KEEP=1h")
	for name, end := range map[string]func(*exec.Cmd) error{
		"Ctrl+C":      func(c *exec.Cmd) error { return syscall.Kill(-c.Process.Pid, syscall.SIGINT) },
		"killed gust": func(c *exec.Cmd) error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) },
		"killed keeper": func(*exec.Cmd) error {
			for _, pid := range processes(t, p.root, "__keep-zig") {
				if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
					return err
				}
			}
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			edit()
			cmd := p.command(gust, "zig", "build")
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			keepUntil(t, "a compiler started", func() bool { return len(processes(t, p.root, "-fincremental")) > 0 })
			if err := end(cmd); err != nil {
				t.Fatal(err)
			}
			err := cmd.Wait()
			if name == "killed keeper" && err != nil {
				t.Errorf("the build needed its keeper: %v", err)
			}
			keepUntil(t, "no process was left", gone)
			edit()
			if events, failure := keepBuild(t, p, gust); events["app"].Event != "kept" || failure != "" {
				t.Errorf("the next build: %+v %s", events, failure)
			}
			if out, err := p.command(gust, "compilers", "stop").CombinedOutput(); err != nil || !bytes.Contains(out, []byte("Stopped 2")) {
				t.Errorf("%v: %s", err, out)
			}
			keepUntil(t, "stopped compilers ended", gone)
		})
	}
}

func TestKeptCompilersStayLocal(t *testing.T) {
	p, gust := newKeepProject(t)
	project := filepath.Join(p.root, "project")
	plainEnv := p.env
	// Without the setting there is no keeper, no note and no new event.
	events, _ := keepBuild(t, p, gust)
	p.write("part.zig", strings.Replace(keepPart, "one", "two", 1))
	edited, _ := keepBuild(t, p, gust)
	for e := range maps.Values(edited) {
		if e.Event != "local" {
			t.Errorf("%+v", e)
		}
	}
	for _, path := range []string{filepath.Join(p.root, "gust/compilers"), filepath.Join(project, ".zig-cache/gust/built")} {
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: %v", path, err)
		}
	}
	if len(events) != 2 || len(edited) != 2 {
		t.Errorf("events %+v, then %+v", events, edited)
	}

	// Every contact with the worker leaves a file.
	sortie := filepath.Join(p.root, "sortie")
	if err := os.WriteFile(sortie, []byte("#!/bin/sh\n: >\"$0.used\"\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	used := func() bool { _, err := os.Stat(sortie + ".used"); return err == nil }
	p.env = append(slices.Clone(plainEnv), "GUST_ZIG_KEEP=on", "GUST_WORKERS=gust-test", "GUST_LOCAL_JOBS=1", "GUST_SORTIE="+sortie, "GUST_KEEPALIVE=off", "GUST_WORKER_BIN="+gust)
	p.write("part.zig", strings.Replace(keepPart, "one", "three", 1))
	if keepBuild(t, p, gust); !used() {
		t.Fatal("the first build did not try the worker")
	}
	if err := os.Remove(sortie + ".used"); err != nil {
		t.Fatal(err)
	}
	p.write("part.zig", strings.Replace(keepPart, "one", "four", 1))
	if events, _ := keepBuild(t, p, gust); events["app"].Event != "kept" || used() {
		t.Errorf("worker used: %t, %+v", used(), events)
	}
}

func TestKeptCompilerDiscardsARace(t *testing.T) {
	p, gust := newKeepProject(t)
	p.env = append(p.env, "GUST_ZIG_KEEP=on")
	keepBuild(t, p, gust)
	p.write("part.zig", strings.Replace(keepPart, "one", "two", 1))
	cmd := p.command(gust, "--trace=json", "zig", "build")
	var log bytes.Buffer
	cmd.Stdout, cmd.Stderr = &log, &log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// Both steps have recorded their inputs once their compilers run.
	keepUntil(t, "both compilers started", func() bool { return len(processes(t, p.root, "-fincremental")) == 2 })
	p.write("part.zig", strings.Replace(keepPart, "one", "three", 1))
	if err := cmd.Wait(); err != nil {
		t.Fatalf("%v\n%s", err, log.Bytes())
	}
	discarded := 0
	for _, e := range traceEvents(t, log.Bytes()) {
		if e.Event == "kept" {
			t.Errorf("accepted a result for changed sources: %+v", e)
		}
		if e.Event == "unkept" && strings.HasPrefix(e.Reason, "input changed during compilation") {
			discarded++
		}
	}
	if discarded != 2 {
		t.Errorf("%d results discarded\n%s", discarded, log.Bytes())
	}
	if got := behavior(t, filepath.Join(p.root, "project")); !strings.Contains(got, `"three`) {
		t.Error(got)
	}
	p.write("part.zig", strings.Replace(keepPart, "one", "four", 1))
	if events, _ := keepBuild(t, p, gust); !strings.HasPrefix(events["app"].Reason, "started") {
		t.Errorf("reused a compiler after a race: %+v", events["app"])
	}
}
