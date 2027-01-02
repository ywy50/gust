//go:build linux

package app

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Each program notes how many of them run at that moment.
const jobLimitBuild = `const std = @import("std");
pub fn build(b: *std.Build) void {
    const tests = b.step("test", "200 small tests");
    for (0..200) |i| tests.dependOn(program(b, i));
    const few = b.step("few", "Three programs and a compile");
    for (200..203) |i| few.dependOn(program(b, i));
    few.dependOn(&b.addExecutable(.{ .name = "app", .root_module = b.createModule(.{
        .root_source_file = b.path("main.zig"),
        .target = b.graph.host,
    }) }).step);
}
fn program(b: *std.Build, i: usize) *std.Build.Step {
    const run = b.addSystemCommand(&.{ "sh", "-c", ": >running/$0; ls running | wc -l >>peaks; sleep 0.05; rm running/$0", b.fmt("{d}", .{i}) });
    run.has_side_effects = true;
    run.expectExitCode(0); // Zig runs programs that share its terminal one by one.
    return &run.step;
}
`

// Enrolling a worker must not start more of a project's own tests at once.
func TestRunStepsKeepTheirLimit(t *testing.T) {
	f := newLongFixture(t)
	dir := filepath.Join(f.root, "limit")
	for name, text := range map[string]string{"build.zig": jobLimitBuild, "main.zig": "pub fn main() void {}\n"} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gust := gustBinary(t)
	// Two client slots and one worker that never answers: 3 jobs today, 8 at most.
	env := append(f.env, "GOMAXPROCS=2", "GUST_LOCAL_JOBS=2", "GUST_WORKERS=gust-1", "GUST_SORTIE=false", "GUST_KEEPALIVE=off")
	run := func(tool string, args ...string) (peak int, jobs uint64) {
		t.Helper()
		if err := os.RemoveAll(filepath.Join(dir, "peaks")); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir, "running"), 0o700); err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), tool, args...)
		cmd.Dir, cmd.Env = dir, env
		log, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%q: %v\n%s", args, err, log)
		}
		for line := range bytes.Lines(log) {
			var e event
			if json.Unmarshal(line, &e) == nil && e.Event == "summary" {
				jobs = e.Jobs
			}
		}
		data, err := os.ReadFile(filepath.Join(dir, "peaks"))
		if err != nil {
			t.Fatal(err)
		}
		for n := range strings.FieldsSeq(string(data)) {
			v, err := strconv.Atoi(n)
			if err != nil {
				t.Fatal(err)
			}
			peak = max(peak, v)
		}
		return peak, jobs
	}
	trace := []string{"--trace=json", "zig", "build"}
	today, _ := run(f.compiler, "build", "test", "-j3")
	wide, _ := run(f.compiler, "build", "test", "-j8")
	if wide <= today {
		t.Fatalf("the fixture cannot tell 3 jobs (%d at once) from 8 (%d at once)", today, wide)
	}
	// Zig runs up to one more program than its limit, on its main thread.
	if peak, jobs := run(gust, append(trace, "test")...); peak > 4 || jobs != 3 {
		t.Errorf("200 tests: %d at once with a limit of %d, plain Zig with -j3 runs %d", peak, jobs, today)
	}
	want := uint64(8)
	if f.opt != "-Doptimize=small" { // Zig 0.16 does not describe its graph.
		want = 3
	}
	if peak, jobs := run(gust, append(trace, "few")...); peak > 3 || jobs != want {
		t.Errorf("three programs: %d at once with a limit of %d, want %d", peak, jobs, want)
	}
	if _, jobs := run(gust, append(trace, "few", "-j5")...); jobs != 0 {
		t.Errorf("an explicit -j5 became an automatic limit of %d", jobs)
	}
}
