package zig

import (
	"bytes"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestRunnerJobs(t *testing.T) {
	tool := Tool{}
	for _, args := range [][]string{{"test"}, {"-j36", "test"}} {
		cmd := tool.runnerCommand(t.Context(), "maker", "1", "zig", args)
		WithJobs(cmd, "-j128")
		if got := strings.Join(cmd.Args[1+makerArgs:], " "); got != "-j128 test" {
			t.Errorf("%v became %q", args, got)
		}
	}
	cmd := tool.runnerCommand(t.Context(), "maker", "1", "zig", nil)
	WithJobs(cmd, "-j128")
	if cmd.Args[len(cmd.Args)-1] != "-j128" || len(cmd.Args) != 2+makerArgs {
		t.Error(cmd.Args)
	}
}

// Damaged or foreign files must be refused, never misread or panic.
func TestGraphRefusesDamage(t *testing.T) {
	// One top-level step "a" that depends on a run step.
	words := []uint32{2, 2, 0, 0, 0, 0, 0, 5, 0, 0, 0}
	data := binary.NativeEndian.AppendUint32(nil, 0)[:0]
	for _, w := range words {
		data = binary.NativeEndian.AppendUint32(data, w)
	}
	data = append(data, 'a', 0)
	for _, w := range []uint32{0, 0, 0, 0, 2, 0, 0, 3, 0, 4} { // two steps
		data = binary.NativeEndian.AppendUint32(data, w)
	}
	for _, w := range []uint32{1, 1, topLevel, 0, 11} { // deps of each step, then their tags
		data = binary.NativeEndian.AppendUint32(data, w)
	}
	g, err := parseGraph(data)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := g.programs(nil); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	for size := range data {
		if g, err := parseGraph(data[:size]); err == nil {
			_, _ = g.programs([]string{"a"})
		}
	}
	for i := range len(data) / 4 {
		broken := bytes.Clone(data)
		binary.NativeEndian.PutUint32(broken[4*i:], 1<<31+7)
		if g, err := parseGraph(broken); err == nil {
			_, _ = g.programs([]string{"a"})
		}
	}
}

// Compare the reader with the text that Zig prints for the same graph.
func TestProgramsOfRealGraph(t *testing.T) {
	name := os.Getenv("GUST_TEST_ZIG")
	if name == "" {
		t.Skip("set GUST_TEST_ZIG")
	}
	exe, err := exec.LookPath(name)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for file, text := range map[string]string{
		"build.zig": `const std = @import("std");
pub fn build(b: *std.Build) void {
    std.debug.print("configured\n", .{});
    const tests = b.step("test", "Run tests");
    for (0..50) |i| {
        const t = b.addTest(.{ .name = b.fmt("t{d}", .{i}), .root_module = b.createModule(.{ .root_source_file = b.path("t.zig"), .target = b.graph.host }) });
        tests.dependOn(&b.addRunArtifact(t).step);
    }
    const gen = b.addSystemCommand(&.{"true"});
    const app = b.addExecutable(.{ .name = "app", .root_module = b.createModule(.{ .root_source_file = b.path("app.zig"), .target = b.graph.host }) });
    app.step.dependOn(&gen.step);
    b.installArtifact(app);
}
`,
		"t.zig": "test {}\n", "app.zig": "pub fn main() void {}\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)
	cache := t.TempDir()
	runner := func(args ...string) (Tool, *exec.Cmd) {
		tool, _, cmd, err := Preflight(t.Context(), exe, cache, exe, args)
		if err != nil {
			t.Fatal(err)
		}
		return tool, cmd
	}
	tool, cmd := runner()
	if tool.Version != "0.17.1" {
		if _, err := tool.Programs(t.Context(), cmd, os.Stderr); err == nil {
			t.Fatal("read the graph of an unsupported version")
		}
		return
	}
	var log bytes.Buffer
	for _, tt := range []struct {
		args []string
		want int
	}{{nil, 1}, {[]string{"test"}, 51}, {[]string{"install", "--prefix", "out"}, 1}, {[]string{"--", "test"}, 1}} {
		_, cmd := runner(tt.args...)
		if got, err := tool.Programs(t.Context(), cmd, &log); err != nil || got != tt.want {
			t.Errorf("%v: %d programs, want %d: %v", tt.args, got, tt.want, err)
		}
	}
	if log.String() != "configured\n" {
		t.Errorf("output of build.zig: %q", log.String())
	}
	text, err := exec.Command(exe, "build", "--print-configuration").Output()
	if err != nil {
		t.Fatal(err)
	}
	if n := len(regexp.MustCompile(`\.tag = \.run\b`).FindAll(text, -1)); n != 51 {
		t.Errorf("Zig lists %d run steps", n)
	}
	if err := os.WriteFile("build.zig", []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	log.Reset()
	if _, err := tool.Programs(t.Context(), cmd, &log); err == nil || log.Len() != 0 {
		t.Error("a broken build.zig must be left to the build itself", err, log.String())
	}
}
