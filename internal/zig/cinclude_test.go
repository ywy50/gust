package zig

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCObjectIncludeSearch(t *testing.T) {
	tool, dir := cTool(t), scratch(t)
	cache := &Sources{Cache: t.TempDir()}
	put(t, dir, "src/unit.c", "#include \"pkg/value.h\"\nint f(void) { return VALUE; }\n")
	put(t, dir, "early/unrelated.h", "#error ignored")
	put(t, dir, "late/pkg/value.h", "#include <detail.h>\n")
	put(t, dir, "late/pkg/detail.h", "#error angle headers do not search beside the includer")
	put(t, dir, "late/detail.h", "#define VALUE 1\n")
	plan := func(includes ...string) Plan {
		t.Helper()
		base := []string{"build-obj", "-target", "aarch64-linux-musl", "-fstrip", "-Osmall"}
		p, err := cache.Plan(tool, "simple", dir, append(append(base, includes...), "src/unit.c"), false)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := plan("-I", filepath.Join(dir, "early"), "-Ilate")
	if p.Local() || p.CLibrary == "" || len(p.Files) != 4 || p.VerifySources(dir) != nil {
		t.Fatalf("unexpected plan %+v", p)
	}
	if !slices.Contains(p.Args, "early") || !slices.Contains(p.Args, "-Ilate") ||
		p.Key() != plan("-I", "early", "-Ilate").Key() || p.Key() == plan("-I", "late", "-Iearly").Key() {
		t.Fatal("search arguments lost their order or retained client paths")
	}
	worker := scratch(t)
	for i, path := range []string{"late/detail.h", "late/pkg/detail.h", "late/pkg/value.h", "src/unit.c"} {
		if p.Files[i].Path != path {
			t.Fatalf("unexpected staging list %+v", p.Files)
		}
		data, err := os.ReadFile(filepath.Join(dir, path))
		if err != nil {
			t.Fatal(err)
		}
		put(t, worker, path, string(data))
	}
	if q, err := cache.PlanCObject(tool, p.Action, worker); err != nil || q.Local() || q.Key() != p.Key() {
		t.Fatal("worker did not reconstruct the client action", err)
	}
	put(t, dir, "early/unrelated.h", "different")
	if p.VerifySources(dir) != nil || plan("-I", "early", "-Ilate").Key() != p.Key() {
		t.Fatal("unrelated input affected selection")
	}
	for i, path := range []string{"late/detail.h", "early/detail.h", "early/pkg/value.h", "src/pkg/value.h"} {
		put(t, dir, path, "#define VALUE "+strings.Repeat("2", i+1))
		next := plan("-I", "early", "-Ilate")
		if next.Local() || next.Key() == p.Key() || p.VerifySources(dir) == nil {
			t.Fatalf("accepted stale choice after changing %s", path)
		}
		p = next
	}
	if err := os.Remove(filepath.Join(dir, "src/pkg/value.h")); err != nil {
		t.Fatal(err)
	}
	if p.VerifySources(dir) == nil || plan("-I", "early", "-Ilate").Key() == p.Key() {
		t.Fatal("removal did not expose the next candidate")
	}
}

func TestCObjectIncludeFallback(t *testing.T) {
	tool, dir := cTool(t), scratch(t)
	cache := &Sources{Cache: t.TempDir()}
	put(t, dir, "inc/header.h", "#define VALUE 1\n")
	put(t, dir, "inc/sub/value.h", "#define VALUE 2\n")
	put(t, dir, "unit.c", "#include <header.h>\n")
	for alias, target := range map[string]string{"alias": "inc", "first/header.h": "missing", "first/sub": "../inc/sub"} {
		name := filepath.Join(dir, alias)
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, name); err != nil {
			t.Fatal(err)
		}
	}
	local := func(options ...string) {
		t.Helper()
		base := []string{"build-obj", "-target", "x86_64-linux-musl", "-fstrip", "-Osmall"}
		p, err := cache.Plan(tool, "zig", dir, append(append(base, options...), "unit.c"), false)
		if err == nil && (!p.Local() || len(p.Files) != 0) {
			t.Fatalf("unsafe action %q: %+v", options, p)
		}
	}
	for _, path := range []string{"inc/../inc", ".git", "alias", "first", "=inc", scratch(t)} {
		local("-I", path, "-Iinc")
	}
	for _, text := range []string{"#include <sub/value.h>", "#include <header.h>\nconst char *f = __FILE__;"} {
		put(t, dir, "unit.c", text)
		local("-Ifirst", "-I", filepath.Join(dir, "inc"))
	}
}

// Directories, Zig's own headers and every kind of search option lead to
// the files that the compiler could open, and to nothing else.
func TestPortableCInputs(t *testing.T) {
	tool, dir := cTool(t), scratch(t)
	cache := &Sources{Cache: t.TempDir()}
	put(t, tool.Lib, "include/stdint.h", "#include_next <stdint.h>\n#include <hook.h>\n")
	put(t, tool.Lib, "libc/include/generic-musl/stdint.h", "#include <bits/alltypes.h>\n")
	put(t, tool.Lib, "libc/include/x86_64-linux-musl/bits/alltypes.h", "typedef int t;\n")
	put(t, tool.Lib, "libc/include/generic-musl/assert.h", "#define assert(x) __FILE__\n")
	put(t, dir, "src/a.c", "/* text */\n#include <stdint.h>\n#ifdef CONFIG\n#include CONFIG\n#endif\n#include \"../shared.h\"\n#if __has_include(\"maybe.h\")\n#endif\n")
	put(t, dir, "src/b.S", "#include \"b.h\"\n")
	put(t, dir, "src/b.h", "#define B 1\n")
	put(t, dir, "src/local.h", "#include <other.h>\n")
	put(t, dir, "shared.h", "")
	put(t, dir, "sys/other.h", "")
	put(t, dir, "quote/unused.h", "")
	put(t, dir, "libz.a", "!<arch>\nmember")
	args := []string{"build-exe", "-cflags", "-DCONFIG=\"local.h\"", "-iquote", "quote", "-Wall", "-O2", "--", "src/a.c", "-cflags", "--", "src/b.S",
		"libz.a", "-Osmall", "-target", "x86_64-linux-musl", "-mcpu", "baseline", "-isystem", "sys", "-Mroot", "-lc", "--name", "tool"}
	plan := func(args ...string) Plan {
		t.Helper()
		p, err := cache.Plan(tool, "zig", dir, args, false)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := plan(args...)
	var names []string
	for _, f := range p.Files {
		names = append(names, f.Path)
	}
	if p.Local() || !slices.Equal(names, []string{"libz.a", "shared.h", "src/a.c", "src/b.S", "src/b.h", "src/local.h", "sys/other.h"}) {
		t.Fatalf("unexpected inputs %v: %s", names, p.ClientOnly)
	}
	worker := scratch(t)
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		put(t, worker, name, string(data))
	}
	if q, err := cache.PlanCObject(tool, p.Action, worker); err != nil || q.Key() != p.Key() {
		t.Fatal("worker did not reconstruct the client action", err, q.ClientOnly)
	}
	for _, dirs := range [][]string{{"../up"}, {"src/a.c"}} {
		bad := p.Action
		bad.Dirs = dirs
		if _, err := cache.PlanCObject(tool, bad, worker); err == nil {
			t.Fatal("accepted", dirs)
		}
	}
	// hook.h is named only by a header of Zig. quote/ gets its first file.
	// Nothing in quote/ is staged, but "../shared.h" passes through it.
	if !slices.Equal(p.Dirs, []string{"quote"}) {
		t.Fatal(p.Dirs)
	}
	for _, name := range []string{"sys/hook.h", "sys/bits/alltypes.h", "src/maybe.h", "quote/maybe.h", "sys/shared.h"} {
		put(t, dir, name, "")
		changed := name != "sys/shared.h"
		if (p.VerifySources(dir) != nil) != changed || (plan(args...).Key() != p.Key()) != changed {
			t.Errorf("wrong answer after adding %s", name)
		}
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
		if plan(args...).Key() != p.Key() {
			t.Fatalf("no return after removing %s", name)
		}
	}
	// assert() stores the path of its caller unless NDEBUG disables it.
	abs := filepath.Join(dir, "src/c.c")
	for source, local := range map[string]bool{"#include <assert.h>\n": false, "#undef NDEBUG\n#include <assert.h>\n": true} {
		put(t, dir, "src/c.c", source)
		if p := plan("build-obj", abs, "-Osmall", "-target", "x86_64-linux-musl"); p.Local() != local {
			t.Errorf("%q: local=%t %s", source, p.Local(), p.ClientOnly)
		}
	}
	for _, tc := range []struct {
		reason string
		args   []string
	}{
		{"static library", []string{"build-lib", "src/b.S", "-Osmall", "-target", "x86_64-linux-musl"}},
		{"test with", []string{"test", "main.zig", "src/b.S", "-Osmall", "-target", "x86_64-linux-musl"}},
		{"this computer", []string{"build-exe", "src/b.S", "-Osmall"}},
		{"target other", []string{"build-exe", "src/b.S", "-Osmall", "-target", "x86_64-linux-gnu"}},
		{"thin archive", []string{"build-exe", "src/b.S", "script.a", "-Osmall", "-target", "x86_64-linux-musl"}},
		{".cpp input", []string{"build-exe", "src/b.cpp", "-Osmall", "-target", "x86_64-linux-musl"}},
		{"search directory", []string{"build-exe", "src/b.S", "-L", "lib", "-Osmall", "-target", "x86_64-linux-musl"}},
	} {
		put(t, dir, "main.zig", "")
		put(t, dir, "script.a", "GROUP ( libother.a )")
		put(t, dir, "src/b.cpp", "")
		if p := plan(tc.args...); !p.Local() || !strings.Contains(p.ClientOnly, tc.reason) {
			t.Errorf("%v: %q", tc.args, p.ClientOnly)
		}
	}
}
