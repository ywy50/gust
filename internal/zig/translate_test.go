package zig

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"gust/internal/store"
)

func translationTool(t *testing.T) (Tool, string, *store.Store) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("Linux translation cache")
	}
	for _, key := range []string{"CC", "ZIG_LIBC", "C_INCLUDE_PATH", "CPLUS_INCLUDE_PATH", "LIBRARY_PATH", "HOMEBREW_PREFIX", "NIX_CFLAGS_COMPILE", "NIX_CFLAGS_LINK", "NIX_LDFLAGS"} {
		t.Setenv(key, "")
	}
	dir := scratch(t)
	put(t, dir, "test.h", "#define V 12\n")
	lib := scratch(t)
	put(t, lib, "include/stdint.h", "")
	s, err := store.Open(scratch(t))
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(scratch(t), "zig")
	return Tool{Exe: exe, Version: "0.17.1", Lib: lib, Global: scratch(t), Target: "x86_64-linux-gnu", CPU: "baseline"}, dir, s
}

func TestTranslationEligibility(t *testing.T) {
	tool, dir, s := translationTool(t)
	put(t, filepath.Dir(tool.Exe), "zig", "")
	sources := Sources{Cache: s.Dir}
	plan := func(tool Tool, args ...string) (Plan, error) {
		return sources.Plan(tool, "fingerprint", dir, append(append([]string{"translate-c"}, args...), "--listen=-"), true)
	}
	for _, args := range [][]string{
		nil, {"missing.h"}, {"test.zig"}, {"-test.h"}, {"@file.h"}, {"../other.h"}, {"bad\nflag", "test.h"},
		{"-I", "test.h"}, {"--cache-dir", "test.h"}, {"--global-cache-dir", "elsewhere", "test.h"},
		{"-D", "X=__TIME__", "test.h"}, {"-D", "@file", "test.h"}, {"-D", "M(a,b)=a##b", "test.h"},
		{"-D", "X=__has_include(\"file.h\")", "test.h"}, {"-DX=__has_embed(<file>)", "test.h"},
		{"-DX=F(foo)", "test.h"}, {"-D", "X=foo", "test.h"}, {"-D", "CONCAT(a,b)=a%:%:b", "test.h"},
		{"-include", "other.h", "test.h"}, {"test.h", "test.h"}, {"-fplugin", "test.h"},
	} {
		if _, err := plan(tool, args...); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
	if _, err := sources.Plan(tool, "fingerprint", dir, []string{"translate-c", "test.h"}, false); err == nil {
		t.Fatal("direct translation intercepted")
	}
	for _, version := range []string{"0.16.0", "0.17.0", "0.17.2"} {
		other := tool
		other.Version = version
		if _, err := plan(other, "test.h"); err == nil {
			t.Errorf("accepted %s", version)
		}
	}
	root := filepath.Join(dir, "test.h")
	args := []string{"-lc", "--cache-dir", "zig cache", "--global-cache-dir", tool.Global, "-I", "some dir", "-isystem", "sys", "-idirafter", "more", "-D", "VALUE=3", "-std=c99", "-Osmall", root}
	p, err := plan(tool, args...)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Local() || p.Name != "test" || p.Cache != filepath.Join(dir, "zig cache") || !slices.Equal(p.Args, append([]string{"translate-c", "-lc"}, args[5:]...)) {
		t.Fatalf("changed command %+v", p)
	}
	if _, err := PlanWorker(tool, p.Action, dir); err == nil || IsCompile(p.Args) {
		t.Fatal("permitted worker translation")
	}
	for _, change := range [][]string{{"-target", "aarch64-linux-musl"}, {"-D", "X=1"}, {"-Ibefore"}} {
		changed, err := plan(tool, append(change, args...)...)
		if err != nil || changed.Key() == p.Key() {
			t.Fatalf("missed %q: %v", change, err)
		}
		if change[0] == "-target" && (!changed.Local() || changed.ToolID == p.ToolID) {
			t.Fatal("target missing local policy or complete library identity")
		}
	}
	put(t, dir, "test.h", "#define V 13\n")
	if changed, err := plan(tool, args...); err != nil || changed.Key() == p.Key() || p.VerifySources(dir) == nil {
		t.Fatal("missed root edit", err)
	}
}

func TestTranslationManifest(t *testing.T) {
	p := Plan{Action: Action{Args: []string{"translate-c"}, Version: "0.17.1"}, Name: "test"}
	for _, files := range [][]store.File{nil, {{Path: "other.zig"}}, {{Path: "test.zig", Exec: true}}, {{Path: "test.zig"}, {Path: "other"}}} {
		if _, err := p.ParseResult(store.Result{Files: files}); err == nil || !strings.Contains(err.Error(), "unexpected translation output") {
			t.Fatalf("accepted %v: %v", files, err)
		}
	}
}

func TestCompileTranslation(t *testing.T) {
	tool, dir, s := translationTool(t)
	t.Setenv("CC", "cc")
	put(t, filepath.Dir(tool.Exe), "zig", `#!/bin/sh
set -eu
test "$CC" = cc
test -n "$ZIG_GLOBAL_CACHE_DIR"
while [ "$1" != --cache-dir ]; do shift; done
out="$2/o/00000000000000000000000000000000"
mkdir -p "$out"
printf 'pub const V = 12;\n' > "$out/test.zig"
if [ -f warning ]; then echo 'warning' >&2; fi
cat reply
`)
	if err := os.Chmod(tool.Exe, 0700); err != nil {
		t.Fatal(err)
	}
	p, err := PlanCompile(tool, "fingerprint", dir, []string{"translate-c", "test.h", "--listen=-"}, true)
	if err != nil {
		t.Fatal(err)
	}
	compile := func(input string, hit byte) (store.Result, []Fact, error, error) {
		reply := bytes.Join([][]byte{msg(versionTag, []byte(tool.Version)), msg(inputsTag, append([]byte{1}, input...)), msg(digestTag, append([]byte{hit}, make([]byte, 16)...))}, nil)
		put(t, dir, "reply", string(reply))
		return p.CompileForeign(t.Context(), tool, s)
	}
	res, facts, doubt, err := compile("test.h", 0)
	if err != nil || doubt != nil || len(facts) != 1 || facts[0].Path != filepath.Join(dir, "test.h") {
		t.Fatal(res.Files, facts, doubt, err)
	}
	if _, err := p.ParseResult(res); err != nil {
		t.Fatal(err)
	}
	if files, err := os.ReadDir(filepath.Join(s.Dir, "tmp")); err != nil || len(files) != 0 {
		t.Fatal("compiler scratch left behind", files, err)
	}
	if _, _, _, err := compile("wrong.h", 0); err == nil {
		t.Fatal("accepted unrelated input")
	}
	if _, _, _, err := compile("test.h", 1); err == nil {
		t.Fatal("accepted stale compiler cache")
	}
	put(t, dir, "warning", "")
	if _, _, _, err := compile("test.h", 0); err == nil {
		t.Fatal("ignored warning")
	}
	tool.Exe = filepath.Join(dir, "missing")
	if _, _, _, err := compile("test.h", 0); err == nil {
		t.Fatal("ignored missing compiler")
	}
	if _, _, _, err := p.CompileForeign(t.Context(), tool, &store.Store{Dir: tool.Exe}); err == nil {
		t.Fatal("missing temporary directory")
	}
}

func TestComputedTranslationInput(t *testing.T) {
	tool, dir, _ := translationTool(t)
	for _, header := range []string{"#define NOW __DATE__", "#define COMBINE(a,b) a##b", "# embed \"filename\"", "#if __has_include /*...*/ (\"file.h\")", "#include NAME", "#include \"" + strings.Repeat("s/", 129) + "x.h\""} {
		put(t, dir, "test.h", header)
		p, err := PlanCompile(tool, "fingerprint", dir, []string{"translate-c", "test.h", "--listen=-"}, true)
		if err != nil {
			t.Fatal(err)
		}
		o := observer{p: p, t: tool, scanned: map[string]bool{}}
		if err := o.headers(filepath.Join(dir, "test.h")); err == nil {
			t.Errorf("trusted %s", header)
		}
	}
	if !literalTranslationInputs([]byte("#include <header.h>\n# include \"other.h\"\n#if __has_include(\"optional.h\")")) {
		t.Fatal("rejected literal headers")
	}
}
