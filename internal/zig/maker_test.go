package zig

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gust/internal/store"
)

func makerFixture(t *testing.T) Tool {
	t.Helper()
	if !compactNative {
		t.Skip("first Maker compilation requires Linux x86-64")
	}
	for _, name := range []string{"ZIG_BUILD_RUNNER", "ZIG_DEBUG_CMD", "ZIG_LIB_DIR"} {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	root := scratch(t)
	put(t, root, "lib/std/std.zig", "source")
	put(t, root, "lib/compiler/Maker.zig", "source")
	return Tool{Exe: filepath.Join(root, "zig"), Lib: filepath.Join(root, "lib"), Global: filepath.Join(root, "global"), Version: "0.17.1"}
}

func TestMakerSelection(t *testing.T) {
	tool := makerFixture(t)
	for _, flag := range []string{"--build-runner", "--zig-lib=lib", "--zig-lib-dir", "--help", "--time-report"} {
		if tool.canBootstrap([]string{flag}) {
			t.Fatal(flag)
		}
	}
	for _, name := range []string{"ZIG_BUILD_RUNNER", "ZIG_DEBUG_CMD", "ZIG_LIB_DIR"} {
		t.Setenv(name, "")
		if tool.canBootstrap(nil) {
			t.Fatal(name)
		}
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	for _, version := range []string{"0.16.0", "0.17.0", "0.17.2"} {
		other := tool
		other.Version = version
		if other.canBootstrap(nil) {
			t.Fatal(version)
		}
	}
	test := func(want bool) {
		t.Helper()
		if tool.canBootstrap([]string{"--", "--build-runner"}) != want {
			t.Fatalf("expected bootstrap=%v", want)
		}
	}
	test(true)
	dir := filepath.Join(tool.Global, "o")
	digest := strings.Repeat("ab", 16)
	for _, path := range []string{dir, filepath.Join(dir, digest)} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
		test(true)
	}
	for _, name := range []string{"native_zcu.o", "native", "maker"} {
		put(t, dir, digest+"/"+name, "object")
		test(name != "maker")
	}
	put(t, dir, "second/object", "object")
	test(false)
	tool.Global = scratch(t)
	if err := os.Symlink(dir, filepath.Join(tool.Global, "o")); err != nil {
		t.Fatal(err)
	}
	test(false)
	tool.Global = scratch(t)
	if err := os.Mkdir(filepath.Join(tool.Global, "o"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir, filepath.Join(tool.Global, "o", digest)); err != nil {
		t.Fatal(err)
	}
	test(false)
	tool.Global = scratch(t)
	if err := os.Remove(filepath.Join(tool.Lib, "compiler", "Maker.zig")); err != nil {
		t.Fatal(err)
	}
	test(false)
}

func TestMakerCompilation(t *testing.T) {
	tool := makerFixture(t)
	root, cache := filepath.Dir(tool.Exe), scratch(t)
	// A compiler stand-in writes a new object only if all private flags,
	// directories and the protocol match the selected installation.
	const digest = "abababababababababababababababab"
	path := filepath.Join(tool.Global, "o", digest, bootstrapName)
	put(t, root, "zig", `#!/bin/sh
set -eu
r=${0%/*}
if test "$1" = build; then
    test "$2" = --gust-find-maker
    printf 'info: %s/global/o/0123456789abcdef0123456789abcdef/maker build --zig-lib=%s/lib --zig=%s/zig --global-cache=%s/global --seed=0x1234 --gust-find-maker\n' "$r" "$r" "$r" "$r"
    exit 1
fi
test "$PWD" = "$r/lib"
test "$1 $2 $3 $4" = "build-exe -OReleaseSafe -fstrip -fno-llvm"
test "$6" = "-Mroot=$r/lib/compiler/Maker.zig"
test "$7 $8" = "--name gust-maker"
shift 8
test "$*" = "--cache-dir $r/global --global-cache-dir $r/global --zig-lib-dir $r/lib --build-root . --listen=-"
cat >/dev/null
if test -f "$r/change"; then echo changed > "$r/lib/std/std.zig"; fi
if test -f "$r/diagnostic"; then echo diagnostic >&2; fi
if test -f "$r/output"; then
    dir="$r/global/o/abababababababababababababababab"
    mkdir -p "$dir"
    cp "$r/output" "$dir/gust-maker"
fi
cat "$r/reply"
`)
	if err := os.Chmod(tool.Exe, 0700); err != nil {
		t.Fatal(err)
	}
	writeReply := func(hit byte, input string) {
		data := bytes.Join([][]byte{
			msg(versionTag, []byte(tool.Version)), msg(inputsTag, []byte(input)),
			msg(digestTag, append([]byte{hit}, bytes.Repeat([]byte{0xab}, 16)...)),
			msg(errorsTag, make([]byte, 8)),
		}, nil)
		put(t, root, "reply", string(data))
	}
	reject := func() {
		t.Helper()
		if got := tool.bootstrapMaker(t.Context()); got != "" {
			t.Fatalf("used an unverified bootstrap %q", got)
		}
	}
	const input = "\x02compiler/Maker.zig"
	writeReply(0, input)
	reject()
	put(t, root, "output", "#!/bin/sh\nexit 0\n")
	reject()
	if err := os.Chmod(filepath.Join(root, "output"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	reject()
	put(t, root, "output", `#!/bin/sh
test "$1" = build && test "$6" = --gust-find-maker || exit 2
echo "error: unrecognized argument: $6" >&2
exit 1
`)
	writeReply(1, input)
	reject()
	writeReply(0, "\x02std/std.zig")
	reject()
	writeReply(0, input+"\x00\x01project.zig")
	reject()
	writeReply(0, input)
	put(t, root, "diagnostic", "")
	reject()
	remove := func(file string) {
		t.Helper()
		if err := os.RemoveAll(filepath.Join(root, file)); err != nil {
			t.Fatal(err)
		}
	}
	remove("global")
	time.Sleep(store.Settled + 100*time.Millisecond)
	key := startupKey(tool.Exe)
	id, err := tool.Fingerprint(cache)
	if err != nil || key == "" {
		t.Fatal("missing tool identity", err)
	}
	args := []string{"-j1", "-Doptimize=ReleaseFast", "--seed", "123", "--", "user argument"}
	expect := func(wantPath string) {
		t.Helper()
		cmd, err := tool.findMaker(t.Context(), cache, key, id, "/custom shim", args)
		if err != nil || cmd.Path != wantPath || !slices.Equal(cmd.Args[6:], args) ||
			cmd.Args[2] != "--zig-lib="+tool.Lib || cmd.Args[3] != "--zig=/custom shim" || cmd.Args[4] != "--global-cache="+tool.Global {
			t.Fatalf("expected %q with preserved graph arguments, got %v, %v", wantPath, cmd, err)
		}
	}
	stock := filepath.Join(tool.Global, "o", "0123456789abcdef0123456789abcdef", "maker")
	expect(stock)
	remove("diagnostic")
	remove("global")
	expect(path)
	remove("output")
	expect(path)
	put(t, root, "lib/std/std.zig", "newer")
	other, err := tool.Fingerprint(cache)
	if err != nil || tool.recallRunner(cache, key, other) != "" || tool.recallRunner(cache, "other", id) != "" {
		t.Fatal("reused runner after library or startup change", err)
	}
	put(t, filepath.Dir(path), bootstrapName, "replacement")
	expect(stock)
	remove("global")
	put(t, root, "change", "")
	if _, err := tool.findMaker(t.Context(), cache, key, other, "/shim", nil); !errors.Is(err, errToolchainChanged) {
		t.Fatal("accepted a change during bootstrap", err)
	}
}

func TestRecentMakerVerification(t *testing.T) {
	cache := scratch(t)
	tool := Tool{Global: scratch(t)}
	path := filepath.Join(tool.Global, "o", strings.Repeat("ab", 16), bootstrapName)
	put(t, filepath.Dir(path), bootstrapName, "maker")
	rememberRunner(cache, "key", "id", path)
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	stamp := store.StampOf(info)
	saveRunner(cache, "key", "damaged", runnerRecord{Path: path, Stamp: stamp, Hash: store.Sum([]byte("wrong"))})
	saveRunner(cache, "key", "missing", runnerRecord{Path: path, Stamp: stamp})
	other := Tool{Global: scratch(t)}
	if tool.recallRunner(cache, "key", "id") != path || other.recallRunner(cache, "key", "id") != "" ||
		tool.recallRunner(cache, "key", "damaged") != "" || tool.recallRunner(cache, "key", "missing") != "" {
		t.Fatal("recent runner must match the selected cache, stamp and digest")
	}
	old := startupFile(cache, store.Sum([]byte("runner\x00key\x00id")))
	if _, err := os.Lstat(old); !os.IsNotExist(err) {
		t.Fatal("exposed recent record to a reader that ignores the digest")
	}
	time.Sleep(store.Settled + 100*time.Millisecond)
	if tool.recallRunner(cache, "key", "id") != path {
		t.Fatal("discarded settled runner")
	}
	if err := os.Truncate(path, store.MaxBytes+1); err != nil {
		t.Fatal(err)
	}
	rememberRunner(cache, "key", "oversize", path)
	if tool.recallRunner(cache, "key", "oversize") != "" {
		t.Fatal("remembered an unreadable bootstrap")
	}
}

func TestRealBuildRunner(t *testing.T) {
	name := os.Getenv("GUST_TEST_ZIG")
	if name == "" || !compactNative {
		t.Skip("set GUST_TEST_ZIG on Linux x86-64")
	}
	exe, err := exec.LookPath(name)
	if err != nil {
		t.Fatal(err)
	}
	root := scratch(t)
	t.Chdir(root)
	t.Setenv("ZIG_GLOBAL_CACHE_DIR", filepath.Join(root, "global cache"))
	tool, err := environment(t.Context(), exe)
	if err != nil {
		t.Fatal(err)
	}
	if tool.Version != "0.16.0" && (!tool.canBootstrap(nil) || directCompiler(exe) != tool.Exe || startupKey(tool.Exe) == "") {
		t.Skip("requires direct Zig 0.17.1 with its own library")
	}
	put(t, root, "build.zig", `const std = @import("std");
pub fn build(b: *std.Build) void {
    const exe = b.addExecutable(.{
        .name = "chosen",
        .root_module = b.createModule(.{
            .root_source_file = b.path("main.zig"),
            .target = b.standardTargetOptions(.{}),
            .optimize = b.standardOptimizeOption(.{}),
            .strip = true,
        }),
    });
    b.installArtifact(exe);
}
`)
	put(t, root, "main.zig", `pub fn main() void {
    if (@import("builtin").cpu.arch != .aarch64) @compileError("wrong target");
}
`)
	cache := filepath.Join(root, "store")
	args := []string{"-j1", "-Dtarget=aarch64-linux-musl", "--release=small", "--prefix", "custom"}
	var runner string
	var reference []byte
	for i := range 2 {
		got, _, cmd, err := Preflight(t.Context(), exe, cache, tool.Exe, args)
		if err != nil || got.Exe != tool.Exe || !slices.Equal(cmd.Args[len(cmd.Args)-len(args):], args) {
			t.Fatal(got, cmd, err)
		}
		if tool.Version == "0.16.0" {
			if cmd.Path != tool.Exe || cmd.Args[2] != "--build-runner" {
				t.Fatal(cmd)
			}
		} else if filepath.Base(cmd.Path) != bootstrapName {
			t.Fatal("stock fallback on eligible installation", cmd)
		}
		if i == 1 && runner != cmd.Path {
			t.Fatal("discovery changed runner on repeat", cmd)
		}
		runner = cmd.Path
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		out := filepath.Join("custom", "bin", "chosen")
		data, err := os.ReadFile(out)
		if err != nil || len(data) < 20 || string(data[:4]) != "\x7fELF" || data[18] != 183 || data[19] != 0 {
			t.Fatal("expected an AArch64 ELF executable", err)
		}
		if i == 0 {
			direct := exec.CommandContext(t.Context(), tool.Exe, "build-exe", "-target", "aarch64-linux-musl",
				"-mcpu", "baseline", "-OReleaseSmall", "-fstrip", "--name", "chosen", "-Mroot=main.zig", "-femit-bin=reference")
			if out, err := direct.CombinedOutput(); err != nil {
				t.Fatalf("reference compile: %v: %s", err, out)
			}
			reference, err = os.ReadFile("reference")
		}
		if err != nil || !bytes.Equal(data, reference) {
			t.Fatal("project output differs from explicit compilation", err)
		}
		if err := os.Remove(out); err != nil {
			t.Fatal(err)
		}
	}
}

// BenchmarkFirstMaker excludes the native helper, fingerprint and build.zig.
func BenchmarkFirstMaker(b *testing.B) {
	name := os.Getenv("GUST_TEST_ZIG")
	if name == "" || !compactNative {
		b.Skip("set GUST_TEST_ZIG on Linux x86-64")
	}
	for _, route := range []string{"stock", "bootstrap"} {
		b.Run(route, func(b *testing.B) {
			for b.Loop() {
				b.StopTimer()
				root := b.TempDir()
				b.Setenv("ZIG_GLOBAL_CACHE_DIR", filepath.Join(root, "global"))
				tool, err := environment(b.Context(), name)
				if err != nil || !tool.canBootstrap(nil) {
					b.Fatal("requires a direct Zig 0.17.1 installation", err)
				}
				var maker string
				b.StartTimer()
				if route == "stock" {
					runner, err := tool.Runner(b.Context(), tool.Exe, root, nil)
					if err != nil {
						b.Fatal(err)
					}
					maker = runner.Path
				} else {
					maker = tool.bootstrapMaker(b.Context())
				}
				b.StopTimer()
				info, err := os.Stat(maker)
				if err != nil || !info.Mode().IsRegular() {
					b.Fatal("missing Maker", err)
				}
				b.ReportMetric(float64(info.Size()), "executable-bytes")
				b.StartTimer()
			}
		})
	}
}
