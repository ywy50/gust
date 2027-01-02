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

func cTool(t *testing.T) Tool {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("Linux C objects")
	}
	lib := scratch(t)
	put(t, lib, "zig", "compiler")
	put(t, lib, "libc/include/types.h", "bundle")
	return Tool{Exe: filepath.Join(lib, "zig"), Lib: lib, Global: scratch(t), Version: "0.17.1", CPU: "native-host"}
}

func TestCObjectInputContract(t *testing.T) {
	tool := cTool(t)
	dir := scratch(t)
	put(t, dir, "src/main.c", "#include \"one.h\"\n#include <stdint.h>\nint f(void) { return VALUE + SCALE; }\n")
	put(t, dir, "src/one.h", "#pragma once\n#include \"part/two.h\"\n#include \"part/two.h\"\n")
	put(t, dir, "src/part/two.h", "#define VALUE 23\n")
	put(t, dir, "main.zig", "export fn value() u32 { return 5; }\n")
	put(t, dir, "ignored.h", "unused")
	base := []string{"build-obj", "-cflags", "-std=c11", "-DSCALE=2", "--", filepath.Join(dir, "src/main.c"), "-fstrip", "-Osmall", "-target", "aarch64-linux-musl", "-mcpu", "baseline", "-Mroot=main.zig", "-lc", "--name", "unit"}
	cache := t.TempDir()
	plan := func(args []string) Plan {
		t.Helper()
		p, err := (&Sources{Cache: cache}).Plan(tool, "simple", dir, args, false)
		if err != nil || p.Local() || p.Foreign != nil || !store.ValidHash(p.CLibrary) || p.ToolID != "simple" {
			t.Fatalf("not portable: %+v %v", p, err)
		}
		return p
	}
	initial := plan(base)
	t.Run("custom include search", func(t *testing.T) {
		t.Setenv("CPATH", dir)
		if _, err := (&Sources{Cache: cache}).Plan(tool, "simple", dir, base, false); err == nil || !strings.Contains(err.Error(), "CPATH") {
			t.Fatal("expected native compiler for CPATH", err)
		}
	})
	t.Run("homebrew prefix", func(t *testing.T) {
		t.Setenv("HOMEBREW_PREFIX", "/opt/homebrew")
		if _, err := (&Sources{Cache: cache}).Plan(tool, "simple", dir, base, false); err == nil || !strings.Contains(err.Error(), "HOMEBREW_PREFIX") {
			t.Fatal("expected native compiler for HOMEBREW_PREFIX", err)
		}
	})
	var names []string
	for _, f := range initial.Files {
		names = append(names, f.Path)
	}
	if !slices.Equal(names, []string{"main.zig", "src/main.c", "src/one.h", "src/part/two.h"}) || initial.Args[5] != "src/main.c" {
		t.Fatalf("unexpected portable manifest %+v", initial)
	}
	s := &Sources{Cache: cache}
	if err := s.CheckCLibrary(tool, initial.Action); err != nil {
		t.Fatal(err)
	}
	if err := s.CheckCLibrary(tool, Action{}); err != nil {
		t.Fatal(err)
	}
	if err := s.CheckCLibrary(tool, Action{Args: base}); err == nil {
		t.Fatal("accepted a C action without its library")
	}
	replay, err := s.PlanCObject(tool, initial.Action, dir)
	if err != nil || replay.Key() != initial.Key() {
		t.Fatalf("worker replan: %v %+v", err, replay)
	}
	for _, bad := range []Action{
		{Args: initial.Args},
		{CLibrary: initial.CLibrary},
		{CLibrary: initial.CLibrary, Args: []string{"build-obj", "main.zig"}},
		{CLibrary: initial.CLibrary, Args: []string{"translate-c", "main.c"}},
		{CLibrary: initial.CLibrary, Args: initial.Args, SourceDateEpoch: "wrong"},
	} {
		if _, err := s.PlanCObject(tool, bad, dir); err == nil {
			t.Fatal("accepted invalid C request")
		}
	}
	if err := initial.CheckInputs(Report{Inputs: []string{"\x01src/main.c", "\x02libc/include/types.h"}}, dir, initial.Cache); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"\x02libc/include/../secret", "\x02libc/src/a.c", "\x01ignored.h", "\x01" + filepath.Join(dir, "ignored.h")} {
		if initial.CheckInputs(Report{Inputs: []string{path}}, dir, initial.Cache) == nil {
			t.Errorf("accepted %q", path)
		}
	}
	pure := initial.Action
	pure.CLibrary = ""
	if pure.Key() == initial.Key() || pure.CheckInputs(Report{Inputs: []string{"\x02libc/include/types.h"}}, dir, initial.Cache) == nil {
		t.Fatal("pure Zig accepted a libc input")
	}
	for index, replacement := range map[int]string{2: "-std=c17", 3: "-DSCALE=4", 9: "x86_64-linux-musl"} {
		args := slices.Clone(base)
		args[index] = replacement
		if plan(args).Key() == initial.Key() {
			t.Errorf("missed %s", replacement)
		}
	}
	put(t, dir, "ignored.h", "still unused")
	if plan(base).Key() != initial.Key() {
		t.Fatal("unrelated edit changed the action")
	}
	for _, name := range []string{"src/part/two.h", "src/main.c", "main.zig"} {
		file := filepath.Join(dir, name)
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		put(t, dir, name, string(data)+"\n")
		if plan(base).Key() == initial.Key() || initial.VerifySources(dir) == nil {
			t.Fatalf("missed edit of %s", name)
		}
		put(t, dir, name, string(data))
	}
	put(t, tool.Lib, "libc/include/types.h", "changed bundle")
	if plan(base).Key() == initial.Key() || (&Sources{Cache: cache}).CheckCLibrary(tool, initial.Action) == nil {
		t.Fatal("missed new Zig C distribution")
	}
	if (&Sources{Cache: cache}).CheckCLibrary(Tool{}, initial.Action) == nil {
		t.Fatal("accepted unavailable compiler")
	}
}

func TestCObjectModuleScope(t *testing.T) {
	tool := cTool(t)
	dir := scratch(t)
	put(t, dir, "unit.c", "int add(int x) { return x+1; }\n")
	put(t, dir, "extra.zig", "export fn extra() u32 { return 9; }\n")
	shared := &Sources{Cache: t.TempDir()}
	for _, module := range []string{"-Mroot", "-Mroot=extra.zig"} {
		for _, tc := range []struct {
			flags    []string
			eligible bool
		}{
			{[]string{"-fstrip", "-Osmall", "-target", "aarch64-linux-musl", module, "-lc", "--name", "unit"}, true},
			{[]string{"-target", "aarch64-linux-musl", "-OReleaseFast", "-fstrip", module}, true},
			{[]string{"-target", "aarch64-linux-musl", "-Osmall", module, "-fstrip"}, false},
			{[]string{"-target", "aarch64-linux-musl", "-fstrip", module, "-Osmall"}, false},
			{[]string{"-target", "aarch64-linux-musl", "-fstrip", module}, false},
			{[]string{"-Osmall", "-fstrip", module, "-target", "aarch64-linux-musl"}, false},
			{[]string{"-target", "aarch64-linux-musl", "-fstrip", "-fno-strip", "-Osmall", module}, false},
			{[]string{"-target", "aarch64-linux-musl", "-fstrip", "-Osmall", "-Odebug", module}, false},
			{[]string{"-target", "aarch64-linux-musl", "-fstrip", "-Osmall", "-Ofast", module}, false},
			{[]string{"-target", "aarch64-linux-musl", "-fstrip", "-Osmall", module, "-fno-strip"}, false},
			{[]string{"-target", "aarch64-linux-musl", "-fstrip", "-Osmall", module, "-Msecond"}, false},
		} {
			args := append([]string{"build-obj", filepath.Join(dir, "unit.c")}, tc.flags...)
			p, err := shared.Plan(tool, "zig", dir, append(args, "--listen=-"), true)
			if err != nil || p.Local() == tc.eligible {
				t.Fatalf("args %v: want portable=%v got %+v %v", args, tc.eligible, p, err)
			}
		}
	}
}

func TestCObjectLocalBoundaries(t *testing.T) {
	tool := cTool(t)
	dir := scratch(t)
	put(t, dir, "unit.c", "int f(void) {return 3;}\n")
	put(t, dir, "unit.h", "#pragma once\n")
	put(t, dir, "unit.cpp", "int value;")
	put(t, dir, ".git/input.h", "secret")
	put(t, dir, "@unit.c", "int value;")
	if err := os.Symlink("unit.h", filepath.Join(dir, "link.h")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(dir, "unit.h"), filepath.Join(dir, "alias.h")); err != nil {
		t.Fatal(err)
	}
	shared := &Sources{Cache: t.TempDir()}
	plan := func(args []string) Plan {
		t.Helper()
		p, err := shared.Plan(tool, "simple", dir, args, false)
		if err != nil {
			t.Fatalf("planning %v: %v", args, err)
		}
		return p
	}
	base := []string{"build-obj", "unit.c", "-target", "aarch64-linux-musl", "-fstrip", "-Osmall"}
	if plan(base).Local() {
		t.Fatal("rejected simple object")
	}
	for _, args := range [][]string{
		{"build-obj", "unit.c", "-fstrip"},
		{"build-obj", "-fstrip", "unit.c", "-target", "native"},
		{"build-obj", "unit.c", "-target", "aarch64-linux-musl"},
		{"build-obj", "unit.cpp", "-target", "aarch64-linux-musl", "-fstrip"},
		{"build-obj", filepath.Join(dir, "@unit.c"), "-target", "aarch64-linux-musl", "-fstrip"},
		{"build-obj", filepath.Join(scratch(t), "unit.c"), "-target", "aarch64-linux-musl", "-fstrip"},
		{"build-obj", "unit.c", "-target", "aarch64-linux-musl", "--name", "-fstrip"},
		{"build-obj", "unit.c", "-target", "aarch64-linux-gnu", "-fstrip"},
		{"build-lib", "unit.c", "-target", "aarch64-linux-musl", "-fstrip"},
		append(slices.Clone(base), "-mcpu", "native"), append(slices.Clone(base), "-mcpu", "cortex_a57"),
		append(slices.Clone(base), "-I", "src"), append(slices.Clone(base), "-lm"), append(slices.Clone(base), "-L", "lib"),
		append(slices.Clone(base), "-cflags", "-march=native", "--"), append(slices.Clone(base), "-target", "x86_64-linux-musl"),
		append(slices.Clone(base), "-cflags", "-DNAME=hello", "--"), append(slices.Clone(base), "-fno-strip"),
	} {
		if p := plan(args); !p.Local() || p.CLibrary != "" || len(p.Files) > 0 {
			t.Fatalf("unexpected worker %v: %+v", args, p)
		}
	}
	for _, args := range [][]string{
		append(slices.Clone(base), "--name"), append(slices.Clone(base), "-target"),
		append(slices.Clone(base), "-mcpu"), append(slices.Clone(base), "-I"),
	} {
		if _, err := shared.Plan(tool, "simple", dir, args, false); err == nil {
			t.Fatalf("accepted truncated flags %v", args)
		}
	}
	for _, source := range []string{
		"#include \"alias.h\"",
		"#include \"missing.h\"", "#include \"link.h\"", "#include \".git/input.h\"", "#include \"sub/../unit.h\"", "#include <stdio.h>", "#include OPTION",
		"#if __has_include(\"x\")", "#embed \"secret\"", "__DATE__", "__TIME__", "__TIMESTAMP__", "__FILE__", "__BASE_FILE__", "__builtin_FILE()",
		"asm(\".incbin secret\");", "/*\n#include \"unit.h\"\n*/", "??=include \"unit.h\"", "%:include \"unit.h\"", "_Pragma(\"once\")", "\x00", "\\\n", "#define FILE_NAME __FILE__",
	} {
		put(t, dir, "unit.c", source)
		if p := plan(base); !p.Local() || len(p.Files) != 0 {
			t.Fatalf("disclosed unsupported source %q", source)
		}
	}
}

func TestRelativeCInputs(t *testing.T) {
	dir := scratch(t)
	inputs := strings.Join([]string{"\x01" + filepath.Join(dir, "sub/a.c"), "\x02include/stdint.h", "\x01sub/file.h"}, "\x00")
	data := bytes.Join([][]byte{msg(versionTag, []byte("0.17.1")), msg(inputsTag, []byte(inputs)), msg(digestTag, make([]byte, 17)), msg(errorsTag, make([]byte, 8))}, nil)
	original := bytes.Clone(data)
	reply, err := relativeCInputs(data, dir)
	if err != nil || !bytes.Equal(original, data) || bytes.Contains(reply, []byte(dir)) {
		t.Fatal("rewriting a C reply", err)
	}
	r, err := Parse(reply, "0.17.1")
	if err != nil || !slices.Equal(r.Inputs, []string{"\x01sub/a.c", "\x02include/stdint.h", "\x01sub/file.h"}) {
		t.Fatal(r, err)
	}
	if _, err := relativeCInputs(data, scratch(t)); err == nil {
		t.Fatal("accepted external path")
	}
}

func TestCInputChangesAndLimits(t *testing.T) {
	dir := scratch(t)
	src := newSources(dir, new(Sources))
	budget := int64(1000)
	p := Plan{Action: Action{Args: []string{"build-obj", "unit.c", "-target", "aarch64-linux-musl", "-fstrip", "-Osmall"}}, Dir: dir, Foreign: &Foreign{whole: true, Inputs: []string{filepath.Join(dir, "unit.c")}}}
	p.Dir = filepath.Join(dir, "missing")
	_ = p.tryCObject("zig", src)
	if !p.Local() {
		t.Fatal("accepted missing project root")
	}
	p.Dir = dir
	put(t, dir, "unit.c", "int value;")
	for _, args := range [][]string{
		{"build-obj", "unit.c", "-target", "aarch64-linux-musl", "-fstrip", "-Osmall", "--name"},
		{"build-obj", "unit.c", "-fstrip", "-Osmall", "-target"},
		{"build-obj", "unit.c", "-target", "aarch64-linux-musl", "-fstrip", "-Osmall", "-mcpu"},
		{"build-obj", "unit.c", "-target", "aarch64-linux-musl", "-fstrip", "-Osmall", "-I"},
	} {
		truncated := Plan{Action: Action{Args: args}, Dir: dir, Foreign: &Foreign{whole: true, Inputs: []string{filepath.Join(dir, "unit.c")}}}
		_ = truncated.tryCObject("zig", src)
		if !truncated.Local() || truncated.CLibrary != "" {
			t.Fatalf("accepted truncated flags %v: %+v", args, truncated)
		}
	}
	src.files["bad"] = store.File{Path: ".."}
	_ = p.tryCObject("zig", src)
	if !p.Local() {
		t.Fatal("accepted incomplete manifest")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	name := "unit.c"
	info, err := root.Lstat(name)
	if err != nil {
		t.Fatal(err)
	}
	if src.addC(root, name, map[string]bool{}, &budget, 128, &cSearch{}) == nil {
		t.Fatal("accepted deep header chain")
	}
	if err := os.Remove(filepath.Join(dir, name)); err != nil {
		t.Fatal(err)
	}
	if _, ok := readC(root, name, info); ok {
		t.Fatal("accepted removed file")
	}
	put(t, dir, name, "int newer;")
	if _, ok := readC(root, name, info); ok {
		t.Fatal("accepted replacement")
	}
	if src.addC(root, name, map[string]bool{}, &budget, 0, &cSearch{}) == nil {
		t.Fatal("accepted a different version of a previous input")
	}
	if os.Geteuid() != 0 {
		if err := os.Chmod(filepath.Join(dir, name), 0); err != nil {
			t.Fatal(err)
		}
		if src.addC(root, name, map[string]bool{}, &budget, 0, &cSearch{}) == nil {
			t.Fatal("accepted unreadable source")
		}
	}
}

func TestCCompileNormalizesReport(t *testing.T) {
	tool := cTool(t)
	dir := scratch(t)
	put(t, dir, "obj.c", "int value;")
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p, err := (&Sources{Cache: s.Dir}).Plan(tool, "zig", dir, []string{"build-obj", "obj.c", "-target", "x86_64-linux-musl", "-fstrip", "-OReleaseSmall"}, false)
	if err != nil || p.Local() {
		t.Fatalf("expected portable object: %+v %v", p, err)
	}
	reply := bytes.Join([][]byte{msg(versionTag, []byte(tool.Version)), msg(inputsTag, []byte("\x01"+filepath.Join(dir, "obj.c"))), msg(digestTag, make([]byte, 17)), msg(errorsTag, make([]byte, 8))}, nil)
	put(t, dir, "reply", string(reply))
	put(t, dir, ".zig-cache/o/"+strings.Repeat("0", 32)+"/obj.o", "object")
	put(t, dir, "fake-zig", "#!/bin/sh\ncat >/dev/null\ncat reply\n")
	tool.Exe = filepath.Join(dir, "fake-zig")
	if err := os.Chmod(tool.Exe, 0700); err != nil {
		t.Fatal(err)
	}
	r, err := p.Compile(t.Context(), tool, dir, p.Cache, s)
	if err != nil || bytes.Contains(r.Reply, []byte(dir)) || !bytes.Contains(r.Reply, []byte("\x01obj.c")) {
		t.Fatalf("unexpected C reply %q: %v", r.Reply, err)
	}
}

func TestOptionHidesPaths(t *testing.T) {
	for arg, want := range map[string]string{
		"-I/home/me": "-I", "-Lsecret": "-L", "-DNAME=\"x\"": "-D", "-isystem/home/me": "-isystem",
		"-Wl,-rpath,/home/me": "-Wl", "-ffile-prefix-map=/home/me=.": "-ffile-prefix-map",
		"/home/me/x.cpp": "input .cpp", "-lc": "-lc", "-fPIC": "-fPIC",
	} {
		if got := option(arg); got != want {
			t.Errorf("%s: got %q, want %q", arg, got, want)
		}
	}
}
