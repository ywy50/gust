package zig

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"gust/internal/store"
)

func put(t *testing.T, dir, name, data string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0644); err != nil {
		t.Fatal(err)
	}
}
func scratch(t *testing.T) string {
	t.Helper()
	path, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestOnlyLibraryKeysInvalidateOldWorkerPaths(t *testing.T) {
	for _, cmd := range []string{"build-lib", "build-obj", "build-exe", "test"} {
		a := Action{Args: []string{cmd, "unit.zig"}}
		data, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		old := store.Sum(append([]byte("gust-zig-v4\x00"), data...))
		if (a.Key() != old) != (cmd == "build-lib") {
			t.Errorf("unexpected key migration for %s", cmd)
		}
	}
}

func TestDependencies(t *testing.T) {
	dir := scratch(t)
	tool := Tool{Target: "x86_64-linux", CPU: "znver4", Version: "0.17.1"}
	put(t, dir, "src/main.zig", `// @import("ignored.zig")
const ignored = "@embedFile(\"missing\")";
const other = @import("other.zig");
const example =
    \\@import("ignored.zig")
;
const more = @import("dep");
const meta = @import("package.zon");`)
	put(t, dir, "src/other.zig", `const message = @embedFile( // explanation
  "message.txt",
); const m=@import("main.zig");`)
	put(t, dir, "src/message.txt", "before")
	put(t, dir, "src/package.zon", ".{}")
	put(t, dir, ".zig-cache/o/generated/options.zig", "pub const option = 1;")
	args := []string{"build-exe", "-Odebug", "--dep", "dep", "-Mroot=src/main.zig", "-Mdep=.zig-cache/o/generated/options.zig", "--name", "app", "--listen=-"}
	plan := func() Plan {
		p, err := PlanCompile(tool, "zig", dir, args, true)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := plan()
	var files []string
	for _, f := range p.Files {
		files = append(files, f.Path)
	}
	want := []string{".zig-cache/o/generated/options.zig", "src/main.zig", "src/message.txt", "src/other.zig", "src/package.zon"}
	if !slices.Equal(files, want) || strings.Count(strings.Join(p.Args, " "), "znver4") != 2 {
		t.Fatalf("%+v", p)
	}
	put(t, dir, "unrelated.zig", "nothing")
	if p.Key() != plan().Key() {
		t.Fatal("unrelated edit changed key")
	}
	put(t, dir, "src/message.txt", "after!")
	if p.Key() == plan().Key() {
		t.Fatal("missed @embedFile edit")
	}
	p = plan()
	put(t, dir, ".zig-cache/o/generated/options.zig", "pub const option = 2;")
	if p.Key() == plan().Key() {
		t.Fatal("missed generated file edit")
	}
}

func TestLocalOnly(t *testing.T) {
	dir := scratch(t)
	put(t, dir, "secret.key", "not a source")
	put(t, dir, "raw", "text")
	if err := os.Symlink("raw", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	put(t, dir, "id_ecdsa", "not a source")
	for _, text := range []string{`@embedFile("link")`, `@embedFile("secret.key")`, `@embedFile("id_ecdsa")`, `@import("../outside.zig")`, `@embedFile(prefix++"x")`, `@cImport({})`, `@embedFile("a" ++ suffix)`, `@embedFile("/etc/issue")`} {
		put(t, dir, "a.zig", text)
		if _, err := PlanCompile(Tool{}, "zig", dir, []string{"test", "a.zig"}, false); err == nil {
			t.Fatalf("accepted %s", text)
		}
	}
}

func TestBuildsThatStayWithZig(t *testing.T) {
	t.Setenv("ZIG_BUILD_RUNNER", "")
	for _, tc := range []struct{ args, reason string }{
		{"-fincremental --watch", "-fincremental with --watch stays with Zig"},
		{"-fincremental --listen=-", "-fincremental with --listen stays with Zig"},
		{"test --webui=[::1]:0 -fincremental", "-fincremental with --webui stays with Zig"},
		{"test --fuzz=1K -fincremental", "-fincremental with --fuzz stays with Zig"},
		{"--watch --time-report", "--time-report stays with Zig"},
		{"--zig-lib-dir lib", "--zig-lib-dir stays with Zig"},
		{"--watch --help", ""}, // compiles nothing in the project
		{"--fetch", ""},
	} {
		if ok, reason := BuildSupported(strings.Fields(tc.args)); ok || reason != tc.reason {
			t.Errorf("%s: %t %q", tc.args, ok, reason)
		}
	}
	for _, args := range []string{"", "-Doptimize=ReleaseSmall", "-- --watch", "-fincremental", "--watch", "--listen=-", "--webui=[::1]:0", "test --fuzz=1K", "--watch -fincremental -fno-incremental"} {
		if ok, reason := BuildSupported(strings.Fields(args)); !ok || reason != "" {
			t.Errorf("rejected %q: %s", args, reason)
		}
	}
	for args, want := range map[string]string{"": "", "test --fuzz=1K": "--fuzz", "--listen=-": "--listen", "-- --watch": ""} {
		if got := LongRunning(strings.Fields(args)); got != want {
			t.Errorf("%q waits because of %q, want %q", args, got, want)
		}
	}
	t.Setenv("ZIG_BUILD_RUNNER", "custom")
	if ok, reason := BuildSupported(nil); ok || reason != "ZIG_BUILD_RUNNER stays with Zig" {
		t.Errorf("%t %q", ok, reason)
	}
	for args, want := range map[string]bool{"": false, "-fincremental": true, "-fincremental -fno-incremental": false, "-- -fincremental": false} {
		if Incremental(strings.Fields(args)) != want {
			t.Errorf("incremental %q", args)
		}
	}
}

func TestExplicitCrossTarget(t *testing.T) {
	dir := scratch(t)
	put(t, dir, "main.zig", "pub fn main() void {}")
	tool := Tool{CPU: "localcpu", Target: "localhost"}
	p, err := PlanCompile(tool, "zig", dir, []string{"build-obj", "main.zig", "-target", "aarch64-linux-musl", "-femit-bin=out.o"}, false)
	if err != nil || slices.Contains(p.Args, "localcpu") || !slices.Contains(p.Args, "aarch64-linux-musl") || p.Output != "out.o" {
		t.Fatalf("%v %v", p, err)
	}
}

func TestHomebrewPrefixDefersToCompiler(t *testing.T) {
	dir := scratch(t)
	put(t, dir, "main.zig", "pub fn main() void {}")
	t.Setenv("HOMEBREW_PREFIX", "/opt/homebrew")
	_, err := PlanCompile(Tool{CPU: "base", Target: "aarch64-macos", Version: "0.17.1"}, "id", dir, []string{"build-exe", "main.zig"}, false)
	if err == nil || !strings.Contains(err.Error(), "HOMEBREW_PREFIX") {
		t.Fatalf("expected native compiler for HOMEBREW_PREFIX, got %v", err)
	}
}

func TestRealCompiler(t *testing.T) {
	name := os.Getenv("GUST_TEST_ZIG")
	if name == "" {
		t.Skip("set GUST_TEST_ZIG to exercise Zig")
	}
	exe, err := exec.LookPath(name)
	if err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(scratch(t))
	if err != nil {
		t.Fatal(err)
	}
	tool, err := Discover(context.Background(), exe, s.Dir)
	if err != nil {
		t.Fatal(err)
	}
	id, err := tool.Fingerprint(s.Dir)
	if err != nil {
		t.Fatal(err)
	}
	dir := scratch(t)
	put(t, dir, "x.zig", "export fn one() usize { return 1; }")
	for _, args := range [][]string{{"build-obj", "x.zig"}, {"build-obj", "-Mroot=x.zig", "--listen=-"}, {"build-obj", "x.zig", "-target", "aarch64-linux-musl"}} {
		p, err := PlanCompile(tool, id, dir, args, args[len(args)-1] == "--listen=-")
		if err != nil {
			t.Fatal(err)
		}
		r, err := p.Compile(t.Context(), tool, dir, p.Cache, s)
		if err != nil {
			t.Fatalf("%v: %v", p.Args, err)
		}
		if f, err := p.Primary(r.Files); err != nil || f.Size == 0 {
			t.Fatalf("unexpected output for %v: %+v", p.Args, r.Files)
		}
	}
}

func TestEffectiveTargetPerModule(t *testing.T) {
	dir := scratch(t)
	put(t, dir, "main.zig", "export fn one() usize { return 1; }")
	tool := Tool{CPU: "znver4", Target: "x86_64-linux-gnu", Version: "0.17.1"}
	const cross = "x86_64-linux-musl"
	for _, tc := range []struct {
		label   string
		options []string
		want    []string
	}{
		{"native then cross", []string{"-target", "native", "-target", cross}, nil},
		{"cross then native", []string{"-target", cross, "-target", "native"}, []string{tool.CPU}},
		{"explicit after native", []string{"-target", "native", "-mcpu", "baseline"}, []string{"baseline"}},
		{"explicit before native", []string{"-mcpu=baseline", "-target", "native"}, []string{"baseline"}},
		{"native CPU for cross", []string{"-target", cross, "-mcpu=native"}, []string{tool.CPU}},
	} {
		t.Run(tc.label, func(t *testing.T) {
			for _, module := range []bool{false, true} {
				args := append([]string{"build-obj"}, tc.options...)
				expected := slices.Clone(tc.want)
				if module {
					args = append(args, "-Mroot=main.zig", "-Mnext=main.zig")
					expected = append(expected, tool.CPU)
				} else {
					args = append(args, "main.zig")
				}
				plan, err := PlanCompile(tool, "zig", dir, args, false)
				if err != nil {
					t.Fatal(err)
				}
				var cpus []string
				for i, arg := range plan.Args {
					if arg == "-mcpu" {
						cpus = append(cpus, plan.Args[i+1])
					}
				}
				if !slices.Equal(cpus, expected) {
					t.Fatalf("%q gives CPUs %q, want %q", args, cpus, expected)
				}
				// A worker can have a different native target. Revalidation
				// must leave the launcher's normalized command unchanged.
				other := Tool{Version: tool.Version, Target: "aarch64-linux-musl", CPU: "generic"}
				next, err := PlanCompile(other, "zig", dir, append(slices.Clone(plan.Args), "--listen=-"), true)
				if err != nil || next.Key() != plan.Key() {
					t.Fatalf("worker changed %q to %q: %v", plan.Args, next.Args, err)
				}
			}
		})
	}
}

func TestRejectResponseAndAmbiguousFlags(t *testing.T) {
	dir := scratch(t)
	put(t, dir, "app.zig", "pub fn main() void {}")
	put(t, dir, "opts.zig", "app.zig --name other")
	put(t, dir, "@opts.zig", "pub fn main() void {}")
	put(t, dir, "-flag.zig", "pub fn main() void {}")
	for _, args := range [][]string{
		{"build-obj", "@opts.zig"}, {"build-obj", "./@opts.zig"}, {"build-obj", "./-flag.zig"},
		{"build-obj", "-framework", "app.zig"}, {"build-obj", "app.zig", "-fstack-report"},
		{"build-obj", "app.zig", "-fcustom-undeclared-input=secret"},
	} {
		if _, err := PlanCompile(Tool{Version: "0.17.1"}, "zig", dir, args, false); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
	args := []string{"build-obj", "app.zig", "--build-root", "."}
	if _, err := PlanCompile(Tool{Version: "0.16.0"}, "zig", dir, args, false); err == nil {
		t.Error("hid Zig 0.16's unrecognized --build-root error")
	}
	if _, err := PlanCompile(Tool{Version: "0.17.1"}, "zig", dir, args, false); err != nil {
		t.Errorf("rejected Zig 0.17 root: %v", err)
	}
}

func TestLastOutputSwitchWins(t *testing.T) {
	dir := scratch(t)
	put(t, dir, "app.zig", "pub fn main() void {}")
	for _, tc := range []struct {
		options []string
		want    string
	}{
		{[]string{"-femit-bin=other", "-femit-bin"}, ""},
		{[]string{"-femit-bin", "-femit-bin=other"}, "other"},
	} {
		p, err := PlanCompile(Tool{}, "zig", dir, append([]string{"build-exe", "app.zig"}, tc.options...), false)
		if err != nil || p.Output != tc.want {
			t.Errorf("%q: output %q, want %q; %v", tc.options, p.Output, tc.want, err)
		}
	}
}

// Compare Zig's own target model before and after normalization. --show-builtin
// only prints generated source, including when the target is foreign.
func TestCompilerTargetIdentity(t *testing.T) {
	name := os.Getenv("GUST_TEST_ZIG")
	if name == "" {
		t.Skip("set GUST_TEST_ZIG to compare target models")
	}
	exe, err := exec.LookPath(name)
	if err != nil {
		t.Fatal(err)
	}
	tool, err := Discover(t.Context(), exe, scratch(t))
	if err != nil {
		t.Fatal(err)
	}
	dir := scratch(t)
	put(t, dir, "sample.zig", "export fn one() u32 { return 1; }")
	show := func(args []string) string {
		cmd := exec.CommandContext(t.Context(), tool.Exe, append(slices.Clone(args), "--show-builtin")...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("zig %q failed: %v\n%s", args, err, out)
		}
		return string(out)
	}
	for _, opts := range [][]string{
		{},
		{"-target", "native", "-mcpu", "baseline"},
		{"-target", "native", "-target", "x86_64-linux-musl"},
		{"-target", "aarch64-linux-musl", "-target", "native"},
		{"-target", "aarch64-linux-musl", "-mcpu=baseline"},
	} {
		args := append([]string{"build-obj", "sample.zig", "-j1"}, opts...)
		p, err := PlanCompile(tool, "zig", dir, args, false)
		if err != nil {
			t.Fatal(err)
		}
		if show(args) != show(p.Args) {
			t.Errorf("normalized command %q changes target model for %q", p.Args, args)
		}
	}
}

func TestChangingSourceDuringCompile(t *testing.T) {
	dir := scratch(t)
	put(t, dir, "main.zig", `const text = @embedFile("text");`)
	put(t, dir, "text", "abc")
	p, err := PlanCompile(Tool{CPU: "base", Target: "x86_64-linux-musl"}, "test", dir, []string{"build-obj", "main.zig"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.VerifySources(dir); err != nil {
		t.Fatal(err)
	}
	put(t, dir, "text", "xyz")
	if err := p.VerifySources(dir); err == nil {
		t.Fatal("missed same-size embedded file edit")
	}
}

func TestLimitsJobs(t *testing.T) {
	for args, want := range map[string]bool{"": false, "test": false, "-j4": true, "test -j2": true, "run -- -j4": false} {
		if got := LimitsJobs(strings.Fields(args)); got != want {
			t.Errorf("%q: %t", args, got)
		}
	}
}

func TestBuildScript(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("other systems leave the build script to Zig")
	}
	dir, lib := scratch(t), scratch(t)
	put(t, lib, "compiler/configurer.zig", "")
	put(t, dir, "build.zig", `const h = @import("helper.zig"); const d = @import("dep");`)
	put(t, dir, "helper.zig", "")
	put(t, dir, "dep/build.zig", "")
	put(t, dir, ".zig-cache/o/x/dependencies.zig", "")
	tool := Tool{Version: "0.17.1", Target: "x86_64-linux-gnu", CPU: "znver4", Lib: lib}
	root := "-Mroot=" + filepath.Join(lib, "compiler/configurer.zig")
	args := func(root string) []string {
		return []string{"build-exe", "--zig-lib-dir", lib, "--name", "configurer", "-fsingle-threaded", "--dep", "@build", "--dep", "@dependencies", root,
			"-Mdep/sub=dep/build.zig", "--dep", "dep=dep/sub", "-M@dependencies=.zig-cache/o/x/dependencies.zig", "--dep", "dep=dep/sub", "-M@build=build.zig", "--listen=-"}
	}
	p, err := PlanCompile(tool, "id", dir, args(root), true)
	if err != nil || !p.Script {
		t.Fatal(p, err)
	}
	var files []string
	for _, f := range p.Files {
		files = append(files, f.Path)
	}
	if want := []string{".zig-cache/o/x/dependencies.zig", "build.zig", "dep/build.zig", "helper.zig"}; !slices.Equal(files, want) {
		t.Fatalf("inputs %q, expected %q", files, want)
	}
	for _, arg := range p.Args {
		if strings.Contains(arg, lib) || strings.Contains(arg, dir) {
			t.Errorf("%q ties the result to one directory", arg)
		}
	}
	put(t, dir, "helper.zig", "// changed")
	if q, err := PlanCompile(tool, "id", dir, args(root), true); err != nil || q.Key() == p.Key() {
		t.Fatal("an edited helper kept the key", err)
	}
	// Neither a similar project file nor the internal spelling is a script,
	// and a worker that receives one must refuse it.
	put(t, dir, "compiler/configurer.zig", "")
	for _, other := range []string{"-Mroot=compiler/configurer.zig", scriptRoot, "-Mroot=" + filepath.Join(lib, "compiler/other.zig")} {
		if q, err := PlanCompile(tool, "id", dir, args(other), true); err == nil || q.Script {
			t.Errorf("%s was accepted as a build script", other)
		}
	}
	if q, err := PlanCompile(tool, "id", dir, []string{"build-exe", "--name", "configurer", "helper.zig"}, false); err != nil || q.Script {
		t.Error("a program called configurer is an ordinary program", err)
	}

	r := Report{Inputs: []string{"\x01build.zig", "\x04b/x/builtin.zig"}}
	tool.Global = scratch(t)
	if r.HasGenerated(tool) == nil {
		t.Error("missed a deleted generated file")
	}
	put(t, tool.Global, "b/x/builtin.zig", "")
	if err := r.HasGenerated(tool); err != nil {
		t.Error(err)
	}
}

func TestSourceDateEpoch(t *testing.T) {
	dir := scratch(t)
	put(t, dir, "main.zig", "export fn one() u32 { return 1; }")
	tool := Tool{CPU: "base", Target: "x86_64-linux-musl", Version: "0.17.1"}
	planWith := func(set bool, val string) (Plan, error) {
		if set {
			t.Setenv("SOURCE_DATE_EPOCH", val)
		} else {
			t.Setenv("SOURCE_DATE_EPOCH", "0")
			if err := os.Unsetenv("SOURCE_DATE_EPOCH"); err != nil {
				t.Fatal(err)
			}
		}
		return PlanCompile(tool, "id", dir, []string{"build-obj", "main.zig"}, false)
	}

	unset, err := planWith(false, "")
	if err != nil || unset.SourceDateEpoch != "" {
		t.Fatalf("unset plan = (%q, %v)", unset.SourceDateEpoch, err)
	}
	zero, err := planWith(true, "0")
	if err != nil || zero.SourceDateEpoch != "0" {
		t.Fatalf("zero plan = (%q, %v)", zero.SourceDateEpoch, err)
	}
	t1, err := planWith(true, "1000")
	if err != nil || t1.SourceDateEpoch != "1000" {
		t.Fatalf("1000 plan = (%q, %v)", t1.SourceDateEpoch, err)
	}
	t2, err := planWith(true, "2000")
	if err != nil || t2.SourceDateEpoch != "2000" {
		t.Fatalf("2000 plan = (%q, %v)", t2.SourceDateEpoch, err)
	}

	keys := []string{unset.Key(), zero.Key(), t1.Key(), t2.Key()}
	for i := range keys {
		for j := i + 1; j < len(keys); j++ {
			if keys[i] == keys[j] {
				t.Fatalf("SOURCE_DATE_EPOCH collision between index %d and %d", i, j)
			}
		}
	}

	// Malformed SOURCE_DATE_EPOCH must defer to the native compiler.
	for _, bad := range []string{"", "-1", "+1", "abc", "1000 ", "1.5"} {
		if _, err := planWith(true, bad); err == nil {
			t.Errorf("accepted malformed SOURCE_DATE_EPOCH=%q", bad)
		}
	}

	// PlanWorker must use the action's epoch rather than the worker's env.
	t.Setenv("SOURCE_DATE_EPOCH", "9999")
	wUnset, err := PlanWorker(tool, unset.Action, dir)
	if err != nil || wUnset.SourceDateEpoch != "" || wUnset.Key() != unset.Key() {
		t.Fatalf("worker unset plan leaked env: epoch=%q err=%v", wUnset.SourceDateEpoch, err)
	}
	w1, err := PlanWorker(tool, t1.Action, dir)
	if err != nil || w1.SourceDateEpoch != "1000" || w1.Key() != t1.Key() {
		t.Fatalf("worker plan leaked env: epoch=%q err=%v", w1.SourceDateEpoch, err)
	}
	badAction := t1.Action
	badAction.SourceDateEpoch = "bad"
	if _, err := PlanWorker(tool, badAction, dir); err == nil {
		t.Fatal("worker accepted malformed SOURCE_DATE_EPOCH")
	}
}
