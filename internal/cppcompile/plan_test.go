package cppcompile

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"gust/internal/store"
)

func fixture(t *testing.T, files map[string]string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-time.Hour)
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func makeExecutable(t *testing.T, path string) {
	t.Helper()
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func gcc(t *testing.T) *Tool {
	t.Helper()
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("GCC workers need Linux x86-64")
	}
	exe, err := exec.LookPath("/usr/bin/gcc")
	if err != nil {
		t.Skip("GCC is not installed")
	}
	tool, err := Inspect(context.Background(), exe, "c")
	if err != nil {
		t.Skip("unsupported GCC installation:", err)
	}
	return tool
}

func TestPlan(t *testing.T) {
	tool := gcc(t)
	dir := fixture(t, map[string]string{
		"real/a.h": "", "real/tested.h": "#error only tested\n", "real/named.h": "", "gen/x.h": "", "out/keep": "",
		"src/a.c": `#include "a.h"
#if __has_include("tested.h") && 0
#endif
#if __has_include(NAMED)
#endif
#if __has_include(<absent.h>)
#error absent
#endif
int v;
`,
	})
	if err := os.Symlink("real", filepath.Join(dir, "inc")); err != nil {
		t.Fatal(err)
	}
	plan := func(args ...string) (Action, func() error, error) {
		p, err := Parse(dir, args)
		if err != nil {
			t.Fatal(err)
		}
		var pl Planner
		return pl.Plan(context.Background(), tool, dir, args, []string{"LC_ALL=C"}, p)
	}
	args := []string{"-Iinc", "-Imissing", "-DNAMED=<named.h>", "-c", "src/a.c", "-o", "out/a.o"}
	a, unchanged, err := plan(args...)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range a.Files {
		if name, err := filepath.Rel(dir, "/"+f.Path); err == nil && !strings.HasPrefix(name, "..") {
			names = append(names, name)
		}
	}
	if want := []string{"real/a.h", "real/named.h", "real/tested.h", "src/a.c"}; !slices.Equal(names, want) {
		t.Fatalf("inputs %q, want %q", names, want)
	}
	if !slices.Contains(a.Links, Link{filepath.Join(dir, "inc"), "real"}) || !slices.Contains(a.Dirs, filepath.Join(dir, "real")) {
		t.Fatalf("missing search path: %v %v", a.Links, a.Dirs)
	}
	if err := unchanged(); err != nil {
		t.Fatal(err)
	}

	// Every one of these changes a result that the old key must not name.
	before := a.Key()
	for _, change := range []func() error{
		func() error { return os.WriteFile(filepath.Join(dir, "real/tested.h"), []byte("//\n"), 0600) },
		func() error { return os.WriteFile(filepath.Join(dir, "real/absent.h"), nil, 0600) },
		func() error { return os.Mkdir(filepath.Join(dir, "missing"), 0700) },
	} {
		if err := change(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
		next, _, err := plan(args...)
		if err != nil && strings.Contains(err.Error(), "scan failed") {
			break // absent.h reaches the #error, which stays local.
		}
		if err != nil {
			t.Fatal(err)
		}
		if next.Key() == before {
			t.Fatal("a changed input kept its key")
		}
		before = next.Key()
	}
	if unchanged() == nil {
		t.Fatal("a changed header was not noticed")
	}
}

func TestPlanPrivateInput(t *testing.T) {
	tool := gcc(t)
	dir := fixture(t, map[string]string{
		"id_rsa": "secret\n",
		"leak.c": "#include \"id_rsa\"\nint x;\n",
		"ok.c":   "int x;\n",
	})
	plan := func(source string) error {
		args := []string{"-c", source, "-o", source + ".o"}
		p, err := Parse(dir, args)
		if err != nil {
			t.Fatal(err)
		}
		var pl Planner
		_, _, err = pl.Plan(context.Background(), tool, dir, args, []string{"LC_ALL=C"}, p)
		return err
	}
	if err := plan("ok.c"); err != nil {
		t.Fatal(err)
	}
	if err := plan("leak.c"); err == nil || !strings.Contains(err.Error(), "private compiler input") {
		t.Fatalf("private include: %v", err)
	}
}

func TestPlanLocal(t *testing.T) {
	tool := gcc(t)
	dir := fixture(t, map[string]string{
		"date.c": "const char *d = __DATE__;\n", "unused.c": "#define D __DATE__ __TIMESTAMP__\nint x;\n",
		"paste.c":      "#define JOIN(a,b) a##b\nconst char *t = JOIN(__TI,ME__);\n",
		"stamppaste.c": "#define JOIN(a,b) a##b\nconst char *s = JOIN(__TIME,STAMP__);\n",
		"sys/date.h":   "#define D __TIME__\n", "system.c": "#include <date.h>\nconst char *d = D;\n", "stamp.c": "const char *d = __TIMESTAMP__;\n",
		"query.c": "#define Q(x) __has_include(x)\n#ifdef NEVER\n#if Q(UNKNOWN)\n#endif\n#endif\n", "bad.c": "#include \"none.h\"\n",
		"a/once.h": "#pragma once\n", "b/once.h": "#pragma once\n", "once.c": "#include \"a/once.h\"\n#include \"b/once.h\"\n",
	})
	now := time.Now().Add(-time.Minute)
	if err := os.Chtimes(filepath.Join(dir, "b/once.h"), now, now); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		source, env, want string
	}{
		{"date.c", "LC_ALL=C", "clock"}, {"unused.c", "LC_ALL=C", ""}, {"system.c", "LC_ALL=C", "clock"}, {"date.c", "SOURCE_DATE_EPOCH=1", ""}, {"stamp.c", "SOURCE_DATE_EPOCH=1", "clock"},
		{"paste.c", "LC_ALL=C", "clock"}, {"paste.c", "SOURCE_DATE_EPOCH=1", ""}, {"stamppaste.c", "SOURCE_DATE_EPOCH=1", "clock"},
		{"query.c", "LC_ALL=C", "computed name"}, {"bad.c", "LC_ALL=C", "scan failed"}, {"once.c", "LC_ALL=C", "pragma once"},
	} {
		args := []string{"-isystem", "sys", "-c", c.source}
		p, err := Parse(dir, args)
		if err != nil {
			t.Fatal(err)
		}
		var pl Planner
		_, _, err = pl.Plan(context.Background(), tool, dir, args, []string{c.env}, p)
		if (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s with %s: %v, want %q", c.source, c.env, err, c.want)
		}
	}
}

func TestChangedDuringDiscovery(t *testing.T) {
	started := time.Unix(1_700_000_000, 500_000_000)
	nsec := store.Stamp{Change: started.UnixNano() - int64(20*time.Millisecond)}
	if changedDuringDiscovery(nsec, started) {
		t.Fatal("nanosecond stamp 20ms before start counted as a discovery change")
	}
	if !changedDuringDiscovery(store.Stamp{Change: started.UnixNano()}, started) {
		t.Fatal("stamp at start was treated as unchanged")
	}
	sameSecond := store.Stamp{Change: started.Truncate(time.Second).UnixNano()}
	if !changedDuringDiscovery(sameSecond, started) {
		t.Fatal("whole-second stamp in the start second hid a possible write")
	}
	settled := store.Stamp{Change: started.Add(-store.Settled - time.Second).Truncate(time.Second).UnixNano()}
	if changedDuringDiscovery(settled, started) {
		t.Fatal("settled whole-second stamp counted as a discovery change")
	}
}

func TestDependencies(t *testing.T) {
	got, err := dependencies(" a\\ b.h \\\n c\\#.h $$d.h\n")
	if err != nil || !slices.Equal(got, []string{"a b.h", "c#.h", "$d.h"}) {
		t.Fatalf("%q, %v", got, err)
	}
}

func TestNative(t *testing.T) {
	tool := gcc(t)
	n, err := tool.native()
	if err != nil {
		t.Fatal(err)
	}
	if !n.valid() || len(n.Arch) == 0 || !strings.HasPrefix(n.Arch[0], "-march=") {
		t.Fatalf("%+v", n)
	}
	if (Native{Arch: []string{"-mx %{!foo:bar}"}}).valid() {
		t.Fatal("spec syntax was accepted")
	}
}

func TestImagePaths(t *testing.T) {
	m := image{links: map[string]string{"/a": "/etc", "/b/c": "../d", "/loop": "loop"}}
	for path, want := range map[string]string{"/a/x": "/etc/x", "/b/c/y": "/d/y", "/b/x": "/b/x", "/a": "/a"} {
		if got, err := m.physical(path); err != nil || got != want {
			t.Errorf("%s: %s, %v", path, got, err)
		}
	}
	if _, err := m.physical("/loop/x"); err == nil {
		t.Error("a link loop was accepted")
	}
}

func TestQueries(t *testing.T) {
	for source, want := range map[string]string{
		"#define __has_include(x) 0\n": "",
		"// __has_include(<c.h>)\n/* __has_include(<c.h>)\n * __has_include(<c.h>) */\n":                "",
		"#define HAVE __has_include(<x.h>)\n":                                                           "x.h",
		"#define Q(f) \\\n  __has_include(f)\n#if Q(<x.h>) || Q(\"y.h\")\n":                             "x.h y.h",
		"#define Q(f) __has_include(f)\n#define R(f) (1 && Q(f))\n#define S R\n#if S(<z.h>)\n":          "z.h",
		"#define Q __has_include_next\n#if Q(<x.h>)\n":                                                  "x.h",
		"#define Q(f) __has_include(f)\n#define V Q(<x.h>)\n":                                           "x.h",
		"#define NAME <x.h>\n#if __has_include(NAME) /* a */ && __has_include(<y.h>)\n":                 "x.h y.h",
		"#ifdef __has_include\n#if defined(__has_include) && __has_embed(\"data.bin\")\n#endif\n#endif": "data.bin",
	} {
		dir := fixture(t, map[string]string{"s.c": source})
		var pl Planner
		f, err := pl.fact(filepath.Join(dir, "s.c"))
		if err != nil {
			t.Fatal(err)
		}
		asked := map[string]bool{}
		err = pl.queries(nil, []string{"/i"}, []origin{{dir, f}}, func(path string) (fact, error) {
			asked[filepath.Base(path)] = true
			return fact{}, errMissing
		})
		var names []string
		for name := range asked {
			names = append(names, name)
		}
		slices.Sort(names)
		if err != nil || strings.Join(names, " ") != want {
			t.Errorf("%q asks for %q, want %q (%v)", source, names, want, err)
		}
	}
}
