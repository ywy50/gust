// Command ccodecheck verifies Zig C-code cache invalidation against all input changes.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"gust/internal/zig"
)

const usage = `USAGE
  go run ./scripts/ccodecheck [options]

OPTIONS
  --gust PATH      Gust executable (default bin/gust)
  --zig NAME       Zig executable (default zig)
  --optimize MODE  Debug, ReleaseSafe, ReleaseFast or ReleaseSmall (default Debug)
  --target TRIPLE  Compile for this target instead of the native system
  --keep           Keep the project after a failure

EXAMPLES
  go run ./scripts/ccodecheck
  go run ./scripts/ccodecheck --zig zig16 --optimize ReleaseFast
  go run ./scripts/ccodecheck --target x86_64-linux-musl
`

var project = map[string]string{
	"build.zig": `const std = @import("std");
pub fn build(b: *std.Build) void {
    const target = b.standardTargetOptions(.{});
    const optimize = b.standardOptimizeOption(.{});
    const scale = b.option([]const u8, "scale", "A C macro") orelse "3";
    const mod = b.createModule(.{ .root_source_file = b.path("src/main.zig"), .target = target, .optimize = optimize, .link_libc = true });
    mod.addIncludePath(b.path("include"));
    mod.addIncludePath(b.path("second"));
    mod.addCSourceFiles(.{ .files = &.{ "src/add.c", "src/mul.c", "src/half.S" }, .flags = &.{b.fmt("-DSCALE={s}", .{scale})} });
    // Zig writes these headers into its cache on every clean build, one in
    // a subdirectory and one in a tree of several files.
    const level = b.option(i64, "level", "A generated value") orelse 0;
    mod.addConfigHeader(b.addConfigHeader(.{ .include_path = "generated/level.h" }, .{ .LEVEL = level }));
    const dep = b.addLibrary(.{ .name = "dep", .root_module = b.createModule(.{ .target = target, .optimize = optimize, .link_libc = true }) });
    dep.root_module.addCSourceFiles(.{ .files = &.{"dep/dep.c"} });
    dep.installHeader(b.path("dep/dep.h"), "dep/dep.h");
    dep.installHeader(b.path("dep/more.h"), "dep/more.h");
    mod.linkLibrary(dep);
    mod.addLibraryPath(b.path("libs"));
    mod.linkSystemLibrary("ext", .{ .use_pkg_config = .no });
    const exe = b.addExecutable(.{ .name = "capp", .root_module = mod });
    b.installArtifact(exe);
}
`,
	"src/main.zig": `const std = @import("std");
extern fn add(c_int, c_int) c_int;
extern fn mul(c_int, c_int) c_int;
extern fn ext() c_int;
extern var half: c_int;
pub fn main() void {
    std.debug.print("add={d} mul={d} ext={d} half={d}\n", .{ add(1, 2), mul(3, 4), ext(), half });
}
`,
	"src/add.c": `#include <config.h>
#include ADD_HEADER
#include ANGLE_HEADER
#ifdef NEVER_DEFINED
#include NEVER_DEFINED
#endif
#include <generated/level.h>
#include <dep/dep.h>
#include <stdio.h>
#define OPTIONAL "optional.h"
#ifdef __has_include
#define HAS_HEADER __has_include
#else
#define HAS_HEADER(x) 0
#endif
#define FEATURE(n) FEATURE_##n
#define FEATURE_1 1
#if FEATURE(1) && HAS_HEADER("optional.h")
#include OPTIONAL
#endif
#ifndef EXTRA
#define EXTRA 0
#endif
int add(int a, int b) { if (a == 12345) puts("never"); return (a + b) * SCALE + ADD_MORE + ANGLE + EXTRA + LEVEL + DEP + dep(); }
`,
	"src/mul.c":            "#include \"local.h\"\n#include <math.h>\nint mul(int a, int b) { return a * b + LOCAL; }\n",
	"src/half.S":           "#include \"half.h\"\n.data\n.globl half\nhalf: .long HALF\n",
	"src/half.h":           "#define HALF 7\n",
	"src/local.h":          "#define LOCAL 1\n",
	"second/add.h":         "#define ADD_MORE 0\n",
	"include/config.h":     "#define ADD_HEADER \"add.h\"\n#define ORDINARY_LOG \"status.log\"\n#ifdef OTHER_SYSTEM\n#define ANGLE_HEADER \"other.h\"\n#else\n#define ANGLE_ALIAS <parts/angle.h>\n#define ANGLE_HEADER ANGLE_ALIAS\n#endif\n",
	"second/parts/angle.h": "#define ANGLE 0\n",
	"include/status.log":   "unrelated\n",
	"dep/dep.c":            "int dep(void) { return 0; }\n",
	"dep/dep.h":            "#include \"more.h\"\nint dep(void);\n",
	"dep/more.h":           "#define DEP 0\n",
}

type check struct {
	root, gust, zig, optimize, target string
	env                               []string
	native                            bool
}

type event struct{ Event, Name, Reason string }

func main() {
	fs := flag.NewFlagSet("ccodecheck", flag.ExitOnError)
	fs.Usage = func() { fmt.Fprint(fs.Output(), usage) }
	gust := fs.String("gust", "bin/gust", "")
	zigName := fs.String("zig", "zig", "")
	optimize := fs.String("optimize", "Debug", "")
	target := fs.String("target", "", "")
	keep := fs.Bool("keep", false, "")
	_ = fs.Parse(os.Args[1:])
	dir, err := os.MkdirTemp("", "gust-ccode-")
	if err == nil {
		dir, err = filepath.EvalSymlinks(dir)
	}
	if err == nil {
		c := check{root: dir, optimize: *optimize, target: *target, native: *target == ""}
		if c.gust, err = filepath.Abs(*gust); err == nil {
			c.zig, err = exec.LookPath(*zigName)
		}
		if err == nil {
			err = c.run()
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "ccodecheck:", err)
		if *keep {
			fmt.Fprintln(os.Stderr, "kept", dir)
			os.Exit(1)
		}
	}
	_ = os.RemoveAll(dir)
	if err != nil {
		os.Exit(1)
	}
}

func (c *check) write(name, text string) error {
	path := filepath.Join(c.root, "project", name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(text), 0o644)
}

func (c *check) command(program string, args ...string) *exec.Cmd {
	cmd := exec.Command(program, args...)
	cmd.Dir = filepath.Join(c.root, "project")
	cmd.Env = append(slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "GUST_") || strings.HasPrefix(kv, "CC=")
	}), "GUST_ZIG="+c.zig, "GUST_WORKERS=off", "GUST_CACHE_DIR="+filepath.Join(c.root, "cache"))
	cmd.Env = append(cmd.Env, c.env...)
	return cmd
}

func (c *check) args(more ...string) []string {
	args := append([]string{"build", "-Doptimize=" + c.optimize}, more...)
	if c.target != "" {
		args = append(args, "-Dtarget="+c.target)
	}
	return args
}

// clean removes what a new checkout would not have.
func (c *check) clean() error {
	return errors.Join(os.RemoveAll(filepath.Join(c.root, "project", ".zig-cache")), os.RemoveAll(filepath.Join(c.root, "project", "zig-out")))
}

func (c *check) program() ([]byte, string, error) {
	path := filepath.Join(c.root, "project", "zig-out", "bin", "capp")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, "", err
	}
	out, err := exec.Command(path).CombinedOutput()
	return data, strings.TrimSpace(string(out)), err
}

// gustBuild returns the event and the output of the program.
func (c *check) gustBuild(more ...string) (event, string, error) {
	cmd := c.command(c.gust, append([]string{"--trace=json", "zig"}, c.args(more...)...)...)
	log, err := cmd.CombinedOutput()
	if err != nil {
		return event{}, "", fmt.Errorf("gust build: %w\n%s", err, log)
	}
	var found event
	for line := range strings.Lines(string(log)) {
		var e event
		if json.Unmarshal([]byte(line), &e) == nil && e.Name == "capp" {
			found = e
		}
	}
	_, out, err := c.program()
	return found, out, err
}

func (c *check) library(value string) error {
	source := filepath.Join(c.root, "ext.c")
	if err := os.WriteFile(source, []byte("int ext(void) { return "+value+"; }\n"), 0o644); err != nil {
		return err
	}
	libs := filepath.Join(c.root, "project", "libs")
	if err := os.MkdirAll(libs, 0o755); err != nil {
		return err
	}
	args := []string{"build-lib", source, "--name", "ext", "-OReleaseSmall", "--cache-dir", filepath.Join(c.root, "libcache"), "-femit-bin=" + filepath.Join(libs, "libext.a")}
	if c.target != "" {
		args = append(args, "-target", c.target)
	}
	if out, err := c.command(c.zig, args...).CombinedOutput(); err != nil {
		return fmt.Errorf("build library: %w\n%s", err, out)
	}
	return nil
}

func (c *check) run() error {
	for name, text := range project {
		if err := c.write(name, text); err != nil {
			return err
		}
	}
	if err := c.library("40"); err != nil {
		return err
	}
	// Files written a moment ago cannot be trusted. Real ones are older.
	time.Sleep(200 * time.Millisecond)

	// Zig's Debug builds are not reproducible. Compare the bytes with Gust's
	// only if two plain builds are the same.
	var plain [2][]byte
	var first string
	for i := range plain {
		if err := c.clean(); err != nil {
			return err
		}
		if out, err := c.command(c.zig, c.args()...).CombinedOutput(); err != nil {
			return fmt.Errorf("plain build: %w\n%s", err, out)
		}
		var err error
		if plain[i], first, err = c.program(); err != nil {
			return err
		}
	}
	reproducible := bytes.Equal(plain[0], plain[1])
	const want = "add=9 mul=13 ext=40 half=7"
	if first != want {
		return fmt.Errorf("the plain program printed %q", first)
	}

	expect := func(step, kind, output string, more ...string) error {
		if err := c.clean(); err != nil {
			return err
		}
		e, out, err := c.gustBuild(more...)
		if err != nil {
			return fmt.Errorf("%s: %w", step, err)
		}
		if e.Event != kind || out != output {
			return fmt.Errorf("%s: got %s and %q, expected %s and %q. %s", step, e.Event, out, kind, output, e.Reason)
		}
		if kind == "local" && e.Reason != "" {
			return fmt.Errorf("%s: %s", step, e.Reason)
		}
		fmt.Printf("  %-34s %-5s %s\n", step, kind, output)
		return nil
	}
	if err := expect("first build", "local", want); err != nil {
		return err
	}
	reference, _, err := c.program()
	if err != nil || reproducible && !bytes.Equal(reference, plain[0]) {
		return errors.New("the program differs from the one Zig builds alone")
	}
	if err := expect("new checkout", "hit", want); err != nil {
		return err
	}
	if data, _, err := c.program(); err != nil || !bytes.Equal(data, reference) {
		return errors.New("the restored program differs from the stored one")
	}

	type change struct {
		step, file, text, output string
	}
	for _, x := range []change{
		{"edit a C file", "src/mul.c", strings.Replace(project["src/mul.c"], "a * b", "a + b", 1), "add=9 mul=8 ext=40 half=7"},
		{"edit a header", "src/local.h", "#define LOCAL 5\n", "add=9 mul=17 ext=40 half=7"},
		{"edit a header of the assembler file", "src/half.h", "#define HALF 9\n", "add=9 mul=13 ext=40 half=9"},
		{"edit a macro-included header", "second/add.h", "#define ADD_MORE 5\n", "add=14 mul=13 ext=40 half=7"},
		{"shadow it in an earlier directory", "include/add.h", "#define ADD_MORE 100\n", "add=109 mul=13 ext=40 half=7"},
		{"shadow it beside the include", "src/add.h", "#define ADD_MORE 200\n", "add=209 mul=13 ext=40 half=7"},
		{"edit a header named in angle brackets", "second/parts/angle.h", "#define ANGLE 3\n", "add=12 mul=13 ext=40 half=7"},
		{"shadow that header", "include/parts/angle.h", "#define ANGLE 30\n", "add=39 mul=13 ext=40 half=7"},
		{"edit an installed header", "dep/more.h", "#define DEP 6\n", "add=15 mul=13 ext=40 half=7"},
		{"edit a path used only as a string", "include/status.log", "changed\n", "hit"},
		{"add an optional header", "include/optional.h", "#define EXTRA 1000\n", "add=1009 mul=13 ext=40 half=7"},
		{"shadow a system header", "include/math.h", "#define LOCAL_MATH\n", want},
		{"shadow one that <stdio.h> includes", "include/features.h", "#include_next <features.h>\n", want},
		{"edit an unrelated file", "README", "text\n", "hit"},
	} {
		kind, output := "local", x.output
		if output == "hit" {
			kind, output = "hit", want
		}
		if err := c.write(x.file, x.text); err != nil {
			return err
		}
		time.Sleep(200 * time.Millisecond)
		if err := expect(x.step, kind, output); err != nil {
			return err
		}
		if old, ok := project[x.file]; ok {
			err = c.write(x.file, old)
		} else {
			err = os.Remove(filepath.Join(c.root, "project", x.file))
		}
		if err != nil {
			return err
		}
		if err := expect("  undo", "hit", want); err != nil {
			return err
		}
	}
	if err := expect("change a C macro", "local", "add=12 mul=13 ext=40 half=7", "-Dscale=4"); err != nil {
		return err
	}
	if err := expect("change a generated header", "local", "add=11 mul=13 ext=40 half=7", "-Dlevel=2"); err != nil {
		return err
	}
	if err := expect("  again", "hit", "add=11 mul=13 ext=40 half=7", "-Dlevel=2"); err != nil {
		return err
	}
	if err := c.library("41"); err != nil {
		return err
	}
	time.Sleep(200 * time.Millisecond)
	if err := expect("replace a library", "local", "add=9 mul=13 ext=41 half=7"); err != nil {
		return err
	}
	if c.native {
		// Another C compiler could name another C library.
		wrapper := filepath.Join(c.root, "other-cc")
		if err := os.WriteFile(wrapper, []byte("#!/bin/sh\nexec cc \"$@\"\n"), 0o755); err != nil {
			return err
		}
		c.env = []string{"CC=" + wrapper}
		if err := expect("select another C compiler", "local", "add=9 mul=13 ext=41 half=7"); err != nil {
			return err
		}
		if err := expect("  again", "hit", "add=9 mul=13 ext=41 half=7"); err != nil {
			return err
		}
		c.env = nil
	}
	if err := c.quickEdit(); err != nil {
		return err
	}
	if err := c.uncached(); err != nil {
		return err
	}
	if err := c.mistakes(); err != nil {
		return err
	}
	if err := c.traced(); err != nil {
		return err
	}
	if reproducible {
		fmt.Println("  bytes                              same as Zig alone")
	}
	fmt.Println("PASS  C sources, headers, assembler, libraries, options and complete notes")
	return nil
}

// quickEdit checks the usual loop: change a header and build at once.
func (c *check) quickEdit() error {
	for i, kind := range []string{"local", "hit"} {
		if err := c.write("src/local.h", "#define LOCAL 77\n"); err != nil {
			return err
		}
		if err := c.clean(); err != nil {
			return err
		}
		e, out, err := c.gustBuild()
		if err != nil || e.Event != kind || !strings.Contains(out, "mul=89") {
			return fmt.Errorf("quick edit %d: %s %q %s: %v", i, e.Event, out, e.Reason, err)
		}
	}
	fmt.Println("  edit a header and build at once    ok")
	return c.write("src/local.h", project["src/local.h"])
}

// uncached checks sources whose dependencies cannot be listed.
func (c *check) uncached() error {
	for _, x := range []struct{ name, text, reason string }{
		{"a macro in __has_include", "#define NAME \"maybe.h\"\n#if __has_include(NAME)\n#endif\n", "macro in __has_include"},
		{"a computed include", "#define READ(x) #x\n#include READ(local.h)\n", "computed include directive"},
		{"a token-pasted header query", "#define CAT(a,b) a ## b\n#if CAT(__has_,include)(\"probe.h\")\n#endif\n", "token pasting in a preprocessor condition"},
		{"a file read by the assembler", "__asm__(\".section .note.x\\n.incbin \\\"src/local.h\\\"\\n.text\");\n", "through the assembler"},
	} {
		if err := c.write("src/mul.c", x.text+project["src/mul.c"]); err != nil {
			return err
		}
		time.Sleep(200 * time.Millisecond)
		for range 2 {
			if err := c.clean(); err != nil {
				return err
			}
			e, _, err := c.gustBuild()
			if err != nil || e.Event != "local" || !strings.Contains(e.Reason, x.reason) {
				return fmt.Errorf("%s: %s %q: %v", x.name, e.Event, e.Reason, err)
			}
		}
		fmt.Printf("  %-34s not cached\n", x.name)
	}
	return c.write("src/mul.c", project["src/mul.c"])
}

// mistakes checks that errors and warnings look the same as without Gust.
func (c *check) mistakes() error {
	for _, x := range []struct{ name, text string }{
		{"error", "int mul(int a, int b) { return missing; }\n"},
		{"warning", "#warning careful\nint mul(int a, int b) { return a * b + 1; }\n"},
	} {
		if err := c.write("src/mul.c", x.text); err != nil {
			return err
		}
		var output [2]string
		var failed [2]bool
		for i, cmd := range []*exec.Cmd{c.command(c.zig, c.args()...), c.command(c.gust, append([]string{"zig"}, c.args()...)...)} {
			if err := c.clean(); err != nil {
				return err
			}
			log, err := cmd.CombinedOutput()
			output[i], failed[i] = strings.TrimSpace(hiddenLog.ReplaceAllString(string(log), "")), err != nil
		}
		if output[0] != output[1] || failed[0] != failed[1] || failed[0] != (x.name == "error") {
			return fmt.Errorf("a C %s looks different with Gust\n--- Zig\n%s\n--- Gust\n%s", x.name, output[0], output[1])
		}
		fmt.Printf("  a C %-30s same message\n", x.name)
	}
	return c.write("src/mul.c", project["src/mul.c"])
}

// With -y, strace prints the path behind each new descriptor, also for names
// relative to an open directory and for interrupted calls.
var opened = regexp.MustCompile(`^(\d+) (?:<\.\.\. )?open(?:at)?\b.* = \d+<(/[^>]*)>$`)
var cloned = regexp.MustCompile(`^(\d+) (?:<\.\.\. )?(?:clone3?|v?fork)\b.*= (\d+)$`)
var executed = regexp.MustCompile(`^(\d+) execve\("([^"]+)".*(?:= 0|<unfinished)`)
var usrLib = regexp.MustCompile(`^/usr/lib.*(\.so(\.[0-9.]+)?|\.a|\.o)$`)
var linkerLib = regexp.MustCompile(`/(libisl|libmpc|libmpfr|libgmp|libzstd|libz)\.so`)
var hiddenLog = regexp.MustCompile(`(?m)^(gust: .*|.*(--listen=-|failed command|--seed|build command failed).*|.*[0-9]+(ms|us|s|M|G|K)\b.*)$`)

// traced cross-checks strace-opened Zig files against stored notes.
func (c *check) traced() error {
	if _, err := exec.LookPath("strace"); err != nil {
		fmt.Println("  strace is missing                  skipped")
		return nil
	}
	if err := errors.Join(c.clean(), os.RemoveAll(filepath.Join(c.root, "cache"))); err != nil {
		return err
	}
	log := filepath.Join(c.root, "trace")
	cmd := c.command("strace", append([]string{"-f", "-y", "-qq", "-e", "trace=open,openat,execve,clone,clone3,fork,vfork", "-o", log, c.gust, "zig"}, c.args()...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("traced build: %w\n%s", err, out)
	}
	noted := map[string]bool{}
	blobs, err := filepath.Glob(filepath.Join(c.root, "cache", "blobs", "*", "*"))
	if err != nil {
		return err
	}
	for _, blob := range blobs {
		data, err := os.ReadFile(blob)
		var all []zig.Notes
		if err != nil || !bytes.HasPrefix(data, []byte(`[{"Result"`)) || json.Unmarshal(data, &all) != nil {
			continue
		}
		for _, n := range all {
			for _, f := range n.Facts {
				if real, err := filepath.EvalSymlinks(f.Path); err == nil && f.Hash != "" {
					noted[real] = true
				}
			}
		}
	}
	if len(noted) == 0 {
		return errors.New("the traced build left no notes")
	}
	trace, err := os.ReadFile(log)
	if err != nil {
		return err
	}
	zigExe, err := filepath.EvalSymlinks(c.zig)
	if err != nil {
		return err
	}
	compiler := map[string]bool{} // processes that run Zig
	parent := map[string]string{} // a thread runs the program of its process
	for line := range strings.Lines(string(trace)) {
		if m := cloned.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			parent[m[2]] = m[1]
		}
	}
	lib := filepath.Dir(zigExe) + "/"
	seen, missing := 0, []string{}
	for line := range strings.Lines(string(trace)) {
		if m := executed.FindStringSubmatch(line); m != nil {
			real, _ := filepath.EvalSymlinks(m[2])
			compiler[m[1]] = real == zigExe
			continue
		}
		m := opened.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		pid := m[1]
		for _, known := compiler[pid]; !known && parent[pid] != ""; _, known = compiler[pid] {
			pid = parent[pid]
		}
		if other, known := compiler[pid]; known && !other {
			continue // Gust, the build script or the C compiler
		}
		real, err := filepath.EvalSymlinks(m[2])
		if err != nil {
			continue
		}
		if st, err := os.Stat(real); err != nil || !st.Mode().IsRegular() {
			continue
		}
		if !strings.HasPrefix(real, "/usr/include/") && !strings.HasPrefix(real, "/usr/local/") && !usrLib.MatchString(real) && !strings.HasPrefix(real, filepath.Join(c.root, "project")+"/") {
			continue
		}
		if strings.HasPrefix(real, lib) || strings.Contains(real, "/.zig-cache/") && !strings.HasSuffix(real, ".h") || strings.HasSuffix(real, ".zig") || strings.HasSuffix(real, ".zon") {
			continue
		}
		seen++
		if !noted[real] && !slices.Contains(missing, real) {
			missing = append(missing, real)
		}
	}
	// Shared trace includes CC's dynamic-linker libs, which are not program inputs.
	missing = slices.DeleteFunc(missing, func(path string) bool {
		return linkerLib.MatchString(path)
	})
	if len(missing) > 0 {
		return fmt.Errorf("Zig opened files that the notes do not mention:\n  %s", strings.Join(missing, "\n  "))
	}
	if seen == 0 {
		return errors.New("the trace shows no input files")
	}
	fmt.Printf("  %-34s %d files, all in the notes\n", "trace of the compiler", seen)
	return nil
}
