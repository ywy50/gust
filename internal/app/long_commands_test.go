//go:build linux

package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gust/internal/store"
)

const longModules = 400

// The names are long enough for 400 modules to exceed 30 KiB of arguments.
const longBuild = `const std = @import("std");
pub fn build(b: *std.Build) void {
    const app = b.addExecutable(.{ .name = "app", .root_module = b.createModule(.{
        .root_source_file = b.path("main.zig"),
        .target = b.graph.host,
        .optimize = b.standardOptimizeOption(.{}),
    }) });
    for (0..400) |i| {
        app.root_module.addAnonymousImport(b.fmt("application_component_{d}", .{i}), .{
            .root_source_file = b.path(b.fmt("parts/application_component_{d}.zig", .{i})),
        });
    }
    b.installArtifact(app);
    // Call the build's compiler with an arbitrary argument file. Zig keeps the
    // configured graph, including zig_exe, so the option separates the tools.
    _ = b.option([]const u8, "tool", "Changes the configuration");
    const probe = b.addSystemCommand(&.{ "sh", "-c", "\"$0\" \"$@\" >probe.out 2>probe.err; echo $? >probe.code", b.graph.zig_exe, "build-exe" });
    probe.addArg(b.option([]const u8, "file", "Compiler argument") orelse "");
    probe.has_side_effects = true;
    b.step("probe", "Run the compiler").dependOn(&probe.step);
}
`

type longFixture struct {
	t              *testing.T
	root, compiler string
	opt            string
	env            []string
}

func newLongFixture(t *testing.T) *longFixture {
	t.Helper()
	name := os.Getenv("GUST_TEST_ZIG")
	if name == "" {
		t.Skip("set GUST_TEST_ZIG to zig or zig16")
	}
	compiler, err := exec.LookPath(name)
	if err != nil {
		t.Fatal(err)
	}
	global, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	f := &longFixture{t, root, compiler, "-Doptimize=small", []string{
		"HOME=" + root, "PATH=" + os.Getenv("PATH"), "ZIG_GLOBAL_CACHE_DIR=" + filepath.Join(global, "zig"),
		"GUST_ZIG=" + compiler, "GUST_CACHE_DIR=" + filepath.Join(root, "gust"), "GUST_WORKERS=off", "NO_COLOR=1", "LC_ALL=C",
		"GUST_ZIG_SHIM=" + os.Getenv("GUST_TEST_SHIM"),
	}}
	version, err := exec.CommandContext(t.Context(), compiler, "version").Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(string(version), "0.16.") {
		f.opt = "-Doptimize=ReleaseSmall"
	}
	var main strings.Builder
	main.WriteString("const std = @import(\"std\");\npub fn main() void {\n    var sum: u32 = 0;\n")
	for i := range longModules {
		f.write(fmt.Sprintf("parts/application_component_%d.zig", i), fmt.Sprintf("pub const value: u32 = %d;\n", i))
		fmt.Fprintf(&main, "    sum += @import(\"application_component_%d\").value;\n", i)
	}
	main.WriteString("    std.debug.print(\"{d}\\n\", .{sum});\n}\n")
	f.write("main.zig", main.String())
	f.write("build.zig", longBuild)
	return f
}

func (f *longFixture) write(name, data string) {
	f.t.Helper()
	path := filepath.Join(f.root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *longFixture) read(name string) []byte {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join(f.root, name))
	if err != nil {
		f.t.Fatal(err)
	}
	return data
}

// build returns the traced events of the program and of pass-throughs.
func (f *longFixture) build(tool string, args ...string) []event {
	f.t.Helper()
	args = append([]string{"build", f.opt}, args...)
	if tool != f.compiler {
		args = append([]string{"--trace=json", "zig"}, args...)
	}
	cmd := exec.CommandContext(f.t.Context(), tool, args...)
	cmd.Dir, cmd.Env = f.root, f.env
	log, err := cmd.CombinedOutput()
	if err != nil {
		f.t.Fatalf("%s %q: %v\n%s", tool, args, err, log)
	}
	var events []event
	for line := range bytes.Lines(log) {
		// Go cannot allocate an embedded pointer to an unexported type.
		e := event{rustRemoteMetrics: &rustRemoteMetrics{}}
		if json.Unmarshal(line, &e) == nil && (e.Name == "app" || e.Event == "pass") {
			events = append(events, e)
		}
	}
	return events
}

func (f *longFixture) clean() {
	f.t.Helper()
	for _, name := range []string{".zig-cache", "zig-out"} {
		if err := os.RemoveAll(filepath.Join(f.root, name)); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *longFixture) argumentFile() string {
	f.t.Helper()
	files, err := filepath.Glob(filepath.Join(f.root, ".zig-cache/args/*"))
	if err != nil || len(files) != 1 {
		f.t.Fatalf("expected one argument file: %q %v", files, err)
	}
	return files[0]
}

func TestLongZigCommand(t *testing.T) {
	f := newLongFixture(t)
	gust := gustBinary(t)
	f.build(f.compiler)
	plain := f.read("zig-out/bin/app")
	out, err := exec.CommandContext(t.Context(), filepath.Join(f.root, "zig-out/bin/app")).CombinedOutput()
	if err != nil || string(out) != "79800\n" {
		t.Fatalf("wrong program: %q %v", out, err)
	}
	f.write("sortie", "#!/bin/sh\nexec env -i PATH=/bin:/usr/bin HOME=\"$HOME/worker\" GUST_ZIG=\"$GUST_ZIG\" sh -c \"$4\"\n")
	if err := os.Chmod(filepath.Join(f.root, "sortie"), 0700); err != nil {
		t.Fatal(err)
	}
	routes := []string{"local", "hit"}
	// A new worker compiles Zig's runtime first, which takes half a minute.
	if os.Getenv("GUST_TEST_SHIM") != "" {
		routes = append(routes, "remote")
	}
	for _, want := range routes {
		f.clean()
		env := f.env
		if want == "remote" {
			f.env = append(f.env, "GUST_CACHE_DIR="+filepath.Join(f.root, "empty"), "GUST_WORKERS=gust-test", "GUST_ROUTE=remote",
				"GUST_KEEPALIVE=off", "GUST_WORKER_BIN="+gust, "GUST_SORTIE="+filepath.Join(f.root, "sortie"))
		}
		events := f.build(gust)
		f.env = env
		if len(events) != 1 || events[0].Event != want || events[0].Command != "build-exe" {
			t.Fatalf("expected one %s: %+v", want, events)
		}
		f.argumentFile()
		if !bytes.Equal(f.read("zig-out/bin/app"), plain) {
			t.Fatalf("%s differs from plain Zig", want)
		}
	}

	// A new name makes every refused command reach Zig as its own compile.
	path := f.argumentFile()
	text := string(f.read(".zig-cache/args/" + filepath.Base(path)))
	put := func(dir, text string) string {
		name := filepath.Join(dir, store.Sum([]byte(text)))
		f.write(name, text)
		return name
	}
	const args = ".zig-cache/args"
	altered := put(args, text+` "altered"`)
	f.write(altered, text+` "--unknown-altered"`)
	link := put("elsewhere", text+" ")
	if err := os.Symlink(filepath.Join(f.root, link), filepath.Join(f.root, args, filepath.Base(link))); err != nil {
		t.Fatal(err)
	}
	broken := strings.Replace(text, `"--listen=-"`, `"--unknown-option"`, 1)
	for _, tc := range []struct{ label, file, reason, diagnostic string }{
		{"altered", altered, "does not match its contents", "--unknown-altered"},
		{"missing", args + "/missing", "no such file", "missing"},
		{"foreign", put("elsewhere", broken), "outside the build's args directory", "--unknown-option"},
		{"symbolic link", args + "/" + filepath.Base(link), "symbolic link", ""},
		{"quoting", put(args, strings.ReplaceAll(broken, `"`, `'`)), "quoting Zig does not write", "--unknown-option"},
		{"single quote", put(args, strings.Replace(text, `"--listen=-"`, `"--it's"`, 1)), "reads differently", "--its"},
		{"valid file with an unknown option", put(args, broken), "not a one-shot compile", "--unknown-option"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			result := func(tool string) (string, []event) {
				events := f.build(tool, "probe", "-Dfile=@"+tc.file, "-Dtool="+filepath.Base(tool))
				return fmt.Sprintf("exit %s%s%s", f.read("probe.code"), f.read("probe.out"), f.read("probe.err")), events
			}
			want, _ := result(f.compiler)
			got, events := result(gust)
			if got != want || !strings.Contains(want, tc.diagnostic) {
				t.Fatalf("got %q, plain Zig %q", got, want)
			}
			if len(events) != 1 || events[0].Event != "pass" || !strings.Contains(events[0].Reason, tc.reason) {
				t.Fatalf("expected one pass with %q: %+v", tc.reason, events)
			}
		})
	}
}
