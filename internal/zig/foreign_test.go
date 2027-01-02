package zig

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gust/internal/store"
)

func foreignPlan(t *testing.T, dir string, args ...string) (Plan, error) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("C code is cached on Linux only")
	}
	lib := t.TempDir()
	put(t, lib, "std/std.zig", "")
	exe := filepath.Join(lib, "zig")
	put(t, lib, "zig", "")
	shared := &Sources{Cache: t.TempDir()}
	return shared.Plan(Tool{Exe: exe, Lib: lib, Global: t.TempDir(), Target: "x86_64-linux-gnu", CPU: "znver4", Version: "0.17.1"}, "zig", dir, args, false)
}

func TestForeignArguments(t *testing.T) {
	dir := scratch(t)
	put(t, dir, "main.zig", "")
	base := []string{"build-exe", "main.zig", "-lc"}
	p, err := foreignPlan(t, dir, base...)
	if err != nil || p.Foreign == nil || !p.Local() {
		t.Fatalf("%+v %v", p, err)
	}
	if slices.Contains(p.Args, "-target") {
		t.Fatal("an explicit target would replace the system's C library")
	}
	for _, flags := range [][]string{
		{"-cflags", "-std=c11", "-D", "A=b/c", "-DX", "-Iinclude", "-isystem", "sys", "-Wall", "-O2", "-fno-strict-aliasing", "--", "a.c"},
		{"-I", "include", "-L", "libs", "-lz", "a.o", "libs/liba.a"},
		{"-DNAME=x", "-UOTHER", "-D", "THIRD", "a.c"},
		{"--dep", "other", "-Mroot", "-cflags", "-DX", "--", "b.c", "-Mother"},
	} {
		if _, err := foreignPlan(t, dir, append(slices.Clone(base), flags...)...); err != nil {
			t.Errorf("%v: %v", flags, err)
		}
	}
	for _, flags := range [][]string{
		{"sub/../test.c"}, {"-Ifoo/../include"}, {"-isystem", "../inc"}, {"-L", "sub/../lib"},
		{"-cflags", "-iquote", "sub/../dir", "--", "a.c"},
		{"-cflags", "-include", "x.h", "--", "a.c"}, {"-cflags", "-fplugin=x.so", "--", "a.c"}, {"-cflags", "-Wl,-T,x", "--", "a.c"},
		{"-cflags", "-Xclang", "-load", "--", "a.c"}, {"-cflags", "-fprofile-use=x", "--", "a.c"}, {"-cflags", "-DWHEN=__DATE__", "--", "a.c"},
		{"-cflags", "-std=c11", "a.c"}, {"-cflags", "@flags", "--", "a.c"}, {"-cflags", "-fsanitize-ignorelist=x", "--", "a.c"},
		{"-cflags", "-MD", "--", "a.c"}, {"-I"}, {"-L", "with space"}, {"-l"}, {"-T", "script.ld"}, {"@args"}, {"-framework", "Foo"}, {"-DWHEN=__TIME__", "a.c"},
		{"-cflags", "-ObjC", "--", "a.c"}, {"-cflags", "-ObjC++", "--", "a.c"},
		{"-cflags", "-gsplit-dwarf", "--", "a.c"}, {"-cflags", "-gsplit-dwarf=split", "--", "a.c"},
	} {
		if _, err := foreignPlan(t, dir, append(slices.Clone(base), flags...)...); err == nil {
			t.Errorf("accepted %v", flags)
		}
	}
}

func TestForeignKey(t *testing.T) {
	dir, other := scratch(t), scratch(t)
	for _, d := range []string{dir, other} {
		put(t, d, "main.zig", "")
	}
	key := func(dir string, args ...string) string {
		t.Helper()
		p, err := foreignPlan(t, dir, append([]string{"build-exe", "main.zig", "-lc"}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		p.ToolID = "same" // Each plan of this test has its own library.
		return p.Key()
	}
	cc := scratch(t)
	put(t, cc, "cc", "")
	if err := os.Chmod(filepath.Join(cc, "cc"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", cc)
	first := key(dir)
	if key(dir) != first {
		t.Fatal("unstable key")
	}
	if key(other) == first {
		t.Error("debug information names the directory")
	}
	if key(dir, "-cflags", "-DA", "--", "a.c") == key(dir, "-cflags", "-DB", "--", "a.c") {
		t.Error("missed a C option")
	}
	target := []string{"-target", "x86_64-linux-musl"}
	if p, err := foreignPlan(t, dir, append([]string{"build-exe", "main.zig", "-lc"}, target...)...); err != nil || p.Foreign.Host != "znver4" {
		t.Errorf("an explicit target must keep the processor in its key: %+v %v", p.Foreign, err)
	}
	t.Setenv("CC", "cc -m32")
	if key(dir) == first {
		t.Error("missed CC")
	}
	t.Setenv("CC", "")
	if err := os.Remove(filepath.Join(cc, "cc")); err != nil {
		t.Fatal(err)
	}
	put(t, cc, "cc", "")
	if err := os.Chmod(filepath.Join(cc, "cc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if key(dir) != first {
		t.Error("the same compiler on a new machine must have the same key")
	}
	put(t, cc, "cc", "newer")
	if key(dir) == first {
		t.Error("missed a new C compiler")
	}
}

// observed returns the notes for a compilation that read these files.
func observed(t *testing.T, p Plan, log string, read ...string) ([]Fact, error) {
	t.Helper()
	r := Report{Digest: "d"}
	for _, path := range read {
		r.Inputs = append(r.Inputs, "\x01"+path)
	}
	return p.Observe(Tool{Lib: "/zig/lib", Global: "/zig/cache"}, r, []byte(log), time.Now().Add(time.Hour), nil)
}

func TestNotes(t *testing.T) {
	dir := scratch(t)
	put(t, dir, "main.zig", "")
	put(t, dir, "src/a.c", "#include \"a.h\"\n#if __has_include(<maybe.h>)\n#endif\n#define LATER \\\n \"later.h\"\n"+
		"#if 1 < 2 && __has_include(\"optional.h\") && 3 > 2\n#include LATER\n#endif\n")
	put(t, dir, "two/a.h", "#include \"nested/b.h\"\n")
	put(t, dir, "two/nested/b.h", "")
	put(t, dir, "libs/libx.so", "/* GNU ld script */ GROUP ( "+dir+"/real.so.1 AS_NEEDED ( liby.so.2 ) -lz )")
	put(t, dir, "real.so.1", "\x7fELF\n# \"\xff\xfe\"\n")
	p, err := foreignPlan(t, dir, "build-exe", "main.zig", "-I", "one", "-I", "two", "-L", "libs", "-lx", "-cflags", "--", "src/a.c")
	if err != nil {
		t.Fatal(err)
	}
	p.Foreign.Search = p.Foreign.Search[:2] // without the directories of this system
	p.Foreign.LibDir = p.Foreign.LibDir[:1]
	facts, err := observed(t, p, "zig ld "+dir+"/libs/libx.so -o app\n", "main.zig", "src/a.c", "two/a.h", "two/nested/b.h", "real.so.1")
	if err != nil {
		t.Fatal(err)
	}
	state := map[string]bool{}
	for _, f := range facts {
		state[strings.TrimPrefix(f.Path, dir+"/")] = f.Hash != ""
	}
	for path, exists := range map[string]bool{
		"src/a.c": true, "two/a.h": true, "two/nested/b.h": true, "libs/libx.so": true, "real.so.1": true,
		"src/a.h": false, "one/a.h": false, "one/nested/b.h": false, // searched earlier
		"one/maybe.h": false, "two/maybe.h": false, "src/later.h": false, "one/later.h": false,
		"libs/libx.a": false, "libs/liby.so.2": false, "libs/libz.so": false,
	} {
		if got, noted := state[path]; !noted || got != exists {
			t.Errorf("%s: noted %v, exists %v", path, noted, got)
		}
	}

	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	put(t, dir, "out/app", "program")
	files, err := s.Capture(filepath.Join(dir, "out"))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := p.Recall(s); ok {
		t.Fatal("recalled an unknown result")
	}
	if err := p.Remember(s, facts, store.Result{Files: files}); err != nil {
		t.Fatal(err)
	}
	first, ok := p.Recall(s)
	if !ok {
		t.Fatal("forgot a result")
	}
	if _, ok := s.Lookup(first); !ok {
		t.Fatal("the notes lead nowhere")
	}
	for _, path := range []string{"one/a.h", "one/maybe.h", "src/a.h", "src/optional.h", "one/optional.h", "libs/libx.a"} {
		put(t, dir, path, "new")
		if _, ok := p.Recall(s); ok {
			t.Errorf("missed the new file %s", path)
		}
		if err := os.Remove(filepath.Join(dir, path)); err != nil {
			t.Fatal(err)
		}
		if _, ok := p.Recall(s); !ok {
			t.Errorf("forgot the result after removing %s", path)
		}
	}
	// The same size, and the old modification time.
	path := filepath.Join(dir, "two/a.h")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	put(t, dir, "two/a.h", "#include \"nested/c.h\"\n")
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if _, ok := p.Recall(s); ok {
		t.Error("missed an edited header")
	}
	if damaged, err := s.Verify(); err != nil || damaged != 0 {
		t.Errorf("the cache cannot verify notes: %d %v", damaged, err)
	}
}

func TestNotesRefuse(t *testing.T) {
	dir := scratch(t)
	put(t, dir, "main.zig", "")
	put(t, dir, "ok.h", "int x;\n")
	for name, text := range map[string]string{
		"clock":      "const char *t = __TIME__;",
		"assembler":  "__asm__(\".incbin \\\"x\\\"\");",
		"macro":      "#define H \"x.h\"\n#if __has_include(H)\n#endif",
		"long probe": "#if 1 < 2 && __has_include(\"" + strings.Repeat("h", 256) + "\") && 3 > 2\n#endif",
	} {
		put(t, dir, "a.c", text)
		p, err := foreignPlan(t, dir, "build-obj", "main.zig", "-cflags", "--", "a.c")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := observed(t, p, "", "a.c"); err == nil {
			t.Errorf("noted a source with %s", name)
		}
	}
	put(t, dir, "a.c", "int y;\n")
	p, err := foreignPlan(t, dir, "build-exe", "main.zig", "-cflags", "--", "a.c")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Observe(Tool{Lib: "/zig/lib"}, Report{Inputs: []string{"\x01a.c"}, Hit: true}, nil, time.Now().Add(time.Hour), nil); err == nil {
		t.Error("noted a link that Zig did not repeat")
	}
	if _, err := p.Observe(Tool{Lib: "/zig/lib"}, Report{Inputs: []string{"\x01a.c", "\x01ok.h"}}, nil, time.Now(), nil); err == nil {
		t.Error("trusted files written during the build")
	}
}

func TestHeaderAliasNotes(t *testing.T) {
	dir := scratch(t)
	put(t, dir, "main.c", "#include \"b.h\"\n#include \"a.h\"\n")
	put(t, dir, "a.h", "#pragma once\n")
	a, b := filepath.Join(dir, "a.h"), filepath.Join(dir, "b.h")
	if err := os.Link(a, b); err != nil {
		t.Fatal(err)
	}
	p, err := foreignPlan(t, dir, "build-obj", "main.c")
	if err != nil {
		t.Fatal(err)
	}
	p.Foreign.Search = nil
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	remember := func() string {
		t.Helper()
		// A #pragma once skip may omit the other name from Zig's read list.
		facts, err := observed(t, p, "", "main.c", "b.h")
		if err != nil {
			t.Fatal(err)
		}
		key := resultKey(p.Key(), facts)
		if err := p.Remember(s, facts, store.Result{Files: []store.File{{Path: "main.o", Hash: store.Sum(nil)}}}); err != nil {
			t.Fatal(err)
		}
		if got, hit := p.Recall(s); !hit || got != key {
			t.Fatalf("replay got %q, wanted %q", got, key)
		}
		return key
	}
	linked := remember()
	before := p.Before(s)
	if err := os.Remove(b); err != nil {
		t.Fatal(err)
	}
	put(t, dir, "b.h", "#pragma once\n")
	report := Report{Inputs: []string{"\x01main.c", "\x01b.h"}}
	if _, err := p.Observe(Tool{Lib: "/zig/lib"}, report, nil, time.Now().Add(time.Hour), before); err == nil {
		t.Fatal("accepted a link replaced by an identical copy during compilation")
	}
	if _, hit := p.Recall(s); hit {
		t.Fatal("reused linked headers after copying")
	}
	if copies := remember(); copies == linked {
		t.Fatal("alias relationship missing from result key")
	}
	if err := os.Remove(b); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("a.h", b); err != nil {
		t.Fatal(err)
	}
	if got, hit := p.Recall(s); !hit || got != linked {
		t.Fatal("failed to recover the result for the original alias relationship")
	}
	// A stable content shortcut must retain the current identity too.
	info, err := os.Stat(a)
	if err != nil {
		t.Fatal(err)
	}
	f, err := look(b, &Fact{Hash: store.Sum([]byte("#pragma once\n")), Stamp: store.StampOf(info)})
	if err != nil || f.id != before[a].id {
		t.Fatal("cached metadata lost file identity", err)
	}
}

func TestConcurrentRememberKeepsBothNotes(t *testing.T) {
	dir := scratch(t)
	put(t, dir, "main.c", "")
	p, err := foreignPlan(t, dir, "build-obj", "main.c")
	if err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	facts := [][]Fact{
		{{Path: filepath.Join(dir, "main.c"), Hash: store.Sum(nil)}},
		{{Path: filepath.Join(dir, "other.c"), Hash: store.Sum([]byte("other"))}},
	}
	var wg sync.WaitGroup
	for _, fact := range facts {
		wg.Go(func() {
			if err := p.Remember(s, fact, store.Result{Files: []store.File{{Path: "main.o", Hash: store.Sum(nil)}}}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if got := len(p.notes(s)); got != 2 {
		t.Fatalf("kept %d notes after concurrent Remember, want 2", got)
	}
}
