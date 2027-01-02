//go:build linux

package app

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"gust/internal/store"
	"gust/internal/zig"
)

var translationGust = flag.String("translate-gust", "", "Gust binary for the translation fixture")
var translationBaseline = flag.String("translate-baseline", "", "Earlier Gust binary for the translation benchmark")

const translationBuild = `const std = @import("std");
pub fn build(b: *std.Build) void {
    const tc = b.addTranslateC(.{
        .root_source_file = b.path("api.h"),
        .target = b.standardTargetOptions(.{}),
        .optimize = b.standardOptimizeOption(.{}),
    });
    tc.addIncludePath(b.path("first include"));
    tc.addIncludePath(b.path("second"));
    tc.defineCMacro("SCALE", b.option([]const u8, "scale", "Scale") orelse "9");
    if (b.option(bool, "unsupported", "Untracked option") orelse false) tc.addCFlags(&.{"-fno-builtin"});
    b.getInstallStep().dependOn(&b.addInstallFile(tc.getOutput(), "api.zig").step);
}
`

const translationSource = `#include <stdint.h>
#include "local.h"
#if 1 < 2 && __has_include("optional.h") && 3 > 2
#define OPTIONAL 42
#endif
int foo(uint8_t x);
`

type translationFixture struct {
	t              testing.TB
	root, compiler string
	env            []string
}

func newTranslationFixture(t testing.TB) *translationFixture {
	t.Helper()
	name := os.Getenv("GUST_TEST_ZIG")
	if name == "" {
		t.Skip("set GUST_TEST_ZIG to Zig 0.17.1")
	}
	z, err := exec.LookPath(name)
	if err != nil {
		t.Fatal(err)
	}
	v, err := exec.CommandContext(t.Context(), z, "version").Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(v)) != "0.17.1" {
		t.Skip("Zig 0.17.1 only")
	}
	root := t.TempDir()
	global, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	f := &translationFixture{t, root, z, []string{
		"HOME=" + root, "PATH=" + os.Getenv("PATH"), "ZIG_GLOBAL_CACHE_DIR=" + filepath.Join(global, "zig"),
		"GUST_ZIG=" + z, "GUST_WORKERS=off", "NO_COLOR=1", "LC_ALL=C",
	}}
	f.write("build.zig", translationBuild)
	f.write("api.h", translationSource)
	f.write("first include/unused", "")
	f.write("second/local.h", "#define LOCAL 10\n")
	return f
}

func (f *translationFixture) write(name, data string) {
	f.t.Helper()
	p := filepath.Join(f.root, name)
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(data), 0600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *translationFixture) clean(dir string) {
	f.t.Helper()
	for _, path := range []string{dir, "zig-out"} {
		if err := os.RemoveAll(filepath.Join(f.root, path)); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *translationFixture) build(tool, dir string, opts ...string) (*exec.Cmd, []byte) {
	f.t.Helper()
	args := []string{"build", "--cache-dir", dir}
	if tool == "" {
		tool = f.compiler
	} else {
		args = append([]string{"--local", "--trace=json", "zig"}, args...)
	}
	cmd := exec.CommandContext(f.t.Context(), tool, append(args, opts...)...)
	cmd.Dir = f.root
	cmd.Env = append(f.env, "GUST_CACHE_DIR="+filepath.Join(f.root, dir+"-gust"))
	log, err := cmd.CombinedOutput()
	if err != nil && (cmd.ProcessState == nil || cmd.ProcessState.ExitCode() <= 0) {
		f.t.Fatalf("%v: %s", err, log)
	}
	return cmd, log
}

func (f *translationFixture) output() []byte {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join(f.root, "zig-out/api.zig"))
	if err != nil {
		f.t.Fatal(err)
	}
	return data
}

func TestTranslationGraph(t *testing.T) {
	f := newTranslationFixture(t)
	gust := *translationGust
	if gust == "" {
		gust = gustBinary(t)
	}
	check := func(label, want string, opts ...string) {
		t.Helper()
		f.clean("plain")
		plain, reference := f.build("", "plain", opts...)
		var expected []byte
		if plain.ProcessState.Success() {
			expected = f.output()
		} else if want != "error" {
			t.Fatalf("%s: plain failed: %s", label, reference)
		}
		if err := os.RemoveAll(filepath.Join(f.root, "zig-out")); err != nil {
			t.Fatal(err)
		}
		run, log := f.build(gust, ".zig-cache", opts...)
		if run.ProcessState.ExitCode() != plain.ProcessState.ExitCode() {
			t.Fatalf("%s: exit mismatch: %s", label, log)
		}
		if want == "error" {
			if run.ProcessState.Success() {
				t.Fatalf("%s: accepted a broken header", label)
			}
			for _, output := range [][]byte{reference, log} {
				if !bytes.Contains(output, []byte("translation-failure")) {
					t.Fatalf("%s: missing error: %s", label, output)
				}
			}
			want = "pass"
		} else if !bytes.Equal(expected, f.output()) {
			t.Fatalf("%s: output differs from plain Zig", label)
		}
		assertTranslationTrace(t, label, want, log)
	}
	check("cold", "local")
	f.clean(".zig-cache")
	check("clean", "hit")
	f.write("second/local.h", "#define LOCAL 12\n")
	check("header edit", "local")
	check("replay edit", "hit")
	f.write("first include/local.h", "#define LOCAL 13\n")
	check("new shadow", "local")
	check("shadow replay", "hit")
	f.write("optional.h", "")
	check("optional include", "local")
	check("optional replay", "hit")
	if err := os.Remove(filepath.Join(f.root, "optional.h")); err != nil {
		t.Fatal(err)
	}
	check("optional removal", "hit")
	f.write("optional.h", "")
	check("option", "local", "-Dscale=3")
	check("target", "local", "-Dtarget=aarch64-linux-musl")
	check("target restore", "hit", "-Dtarget=aarch64-linux-musl")
	check("unsupported", "pass", "-Dunsupported=true")
	f.write("api.h", "#if SCALE\n#define OPTIONAL 42\n#endif\n")
	check("macro probe", "pass", `-Dscale=__has_include("optional.h")`)
	if err := os.Remove(filepath.Join(f.root, "optional.h")); err != nil {
		t.Fatal(err)
	}
	f.clean(".zig-cache")
	check("macro probe removed", "pass", `-Dscale=__has_include("optional.h")`)
	f.write("optional.h", "")
	f.write("api.h", "#error translation-failure\n")
	check("error", "error")
	f.write("api.h", translationSource)
	check("recovery", "hit")
}

// Verify staging on a local miss, including a malformed manifest.
func TestTranslationRestore(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b := build{store: s}
	p := zig.Plan{Action: zig.Action{Version: "0.17.1", Args: []string{"translate-c", "api.h"}}, Name: "api", Listen: true, Cache: t.TempDir()}
	if _, _, err := b.restore(p, store.Result{}, false, false); err == nil {
		t.Fatal("accepted missing translation")
	}
	data := []byte("pub const V = 42;\n")
	file := store.File{Path: "api.zig", Hash: store.Sum(data), Size: int64(len(data))}
	if err := s.Put(file, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	var reply []byte
	for _, message := range []struct {
		tag  uint32
		body string
	}{{0, "0.17.1"}, {6, "\x01api.h"}, {2, strings.Repeat("\x00", 17)}} {
		reply = binary.LittleEndian.AppendUint32(reply, message.tag)
		reply = binary.LittleEndian.AppendUint32(reply, uint32(len(message.body)))
		reply = append(reply, message.body...)
	}
	result := store.Result{Files: []store.File{file}, Reply: reply}
	for _, hit := range []bool{false, true} {
		got, _, err := b.restore(p, result, hit, hit)
		if err != nil {
			t.Fatal(err)
		}
		resultCopy := result
		resultCopy.Reply = got
		r, err := p.ParseResult(resultCopy)
		if err != nil || r.Hit != hit {
			t.Fatal(r, err)
		}
		content, err := os.ReadFile(filepath.Join(p.Cache, "o", r.Digest, file.Path))
		if err != nil || !bytes.Equal(content, data) {
			t.Fatal("incorrectly staged translation", err)
		}
	}
}

func TestTranslateShimFallback(t *testing.T) {
	t.Setenv(realEnv, filepath.Join(t.TempDir(), "absent-compiler"))
	t.Setenv(socketEnv, filepath.Join(t.TempDir(), "absent-socket"))
	for _, args := range [][]string{nil, {"translate-c", "api.h"}, {"translate-c", "api.h", "--listen=-"}} {
		if status := Shim(args); status != 126 {
			t.Fatalf("%v: missing original compiler returned %d", args, status)
		}
	}
}

func BenchmarkTranslation(b *testing.B) {
	if *translationGust == "" || *translationBaseline == "" {
		b.Skip("provide -translate-gust and -translate-baseline")
	}
	for _, mode := range []string{"warm", "clean", "edit"} {
		for i, tool := range []string{*translationBaseline, *translationGust} {
			b.Run(mode+"/"+[]string{"baseline", "candidate"}[i], func(b *testing.B) {
				f := newTranslationFixture(b)
				var header strings.Builder
				header.WriteString(translationSource)
				for j := range 2048 {
					fmt.Fprintf(&header, "int operation_%d(uint8_t x);\n", j)
				}
				f.write("api.h", header.String())
				first, log := f.build(tool, ".zig-cache")
				if !first.ProcessState.Success() {
					b.Fatalf("initial build failed: %s", log)
				}
				expected := f.output()
				var cpu time.Duration
				var rss int64
				b.ResetTimer()
				for j := range b.N {
					b.StopTimer()
					switch mode {
					case "clean":
						f.clean(".zig-cache")
					case "edit":
						f.write("second/local.h", fmt.Sprintf("#define LOCAL %d\n", 100+j))
					}
					b.StartTimer()
					run, log := f.build(tool, ".zig-cache")
					b.StopTimer()
					if !run.ProcessState.Success() {
						b.Fatalf("build failed: %s", log)
					}
					cpu += run.ProcessState.UserTime() + run.ProcessState.SystemTime()
					rss += run.ProcessState.SysUsage().(*syscall.Rusage).Maxrss
					data := f.output()
					if mode == "edit" {
						if !bytes.Contains(data, fmt.Appendf(nil, "pub const LOCAL = @as(c_int, %d);", 100+j)) {
							b.Fatal("stale edit")
						}
					} else if !bytes.Equal(expected, data) {
						b.Fatal("changed bytes")
					}
					if i == 1 {
						want := "hit"
						if mode == "edit" {
							want = "local"
						}
						assertTranslationTrace(b, mode, want, log)
					}
				}
				b.ReportMetric(float64(cpu.Microseconds())/float64(b.N), "cpu-us/op")
				b.ReportMetric(float64(rss)/float64(b.N), "peak-KiB/op")
			})
		}
	}
}

func assertTranslationTrace(t testing.TB, label, want string, log []byte) {
	t.Helper()
	assertSingleZigAction(t, label, want, "api", "translate-c", log)
}

func assertSingleZigAction(t testing.TB, label, want, name, command string, log []byte) {
	t.Helper()
	var action, summary event
	count := 0
	for line := range bytes.SplitSeq(log, []byte{'\n'}) {
		if !bytes.HasPrefix(line, []byte("{")) {
			continue
		}
		e := event{rustRemoteMetrics: &rustRemoteMetrics{}, zigSpans: &zigSpans{}}
		if err := json.Unmarshal(line, &e); err != nil {
			t.Fatal(err)
		}
		switch e.Event {
		case "summary":
			summary = e
		case "script":
		default:
			action = e
			count++
		}
	}
	if count != 1 || action.Event != want || summary.Local+summary.Hits+summary.Pass != 1 || summary.Remote != 0 ||
		(want != "pass" && (action.Name != name || action.Command != command || action.Reason != "")) ||
		(want == "hit") != (summary.Hits == 1) || (want == "local") != (summary.Local == 1) || (want == "pass") != (summary.Pass == 1) {
		t.Fatalf("%s: expected one %s action: %s", label, want, log)
	}
}
