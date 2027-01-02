package zig

import (
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gust/internal/store"
)

func TestGeneratedHeaders(t *testing.T) {
	dir := scratch(t)
	include := "project-cache/o/" + strings.Repeat("a", 32)
	path := filepath.Join(dir, include, "lib/config.h")
	put(t, dir, "a.c", "#include <lib/config.h>\nint answer = VALUE;\n")
	p, err := foreignPlan(t, dir, "build-obj", "--cache-dir", "project-cache", "-I"+include, "a.c")
	if err != nil {
		t.Fatal(err)
	}
	p.Cache = t.TempDir() // isolated compiler, original generated inputs
	p.Foreign.Search = p.Foreign.Search[:1]
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Make every timestamp too fresh for the ordinary clock check.
	start := time.Now().Add(-time.Hour)
	if _, found := p.Before(s)[path]; found {
		t.Fatal("observed a nonexistent cache directory")
	}
	put(t, dir, include+"/lib/config.h", "#define VALUE 1\n")
	put(t, dir, include+"/other.h", "#define OTHER 1\n")
	known := p.Before(s)
	report := Report{Inputs: []string{"\x01a.c", "\x01" + path}}
	observe := func() ([]Fact, error) {
		return p.Observe(Tool{Lib: "/zig/lib"}, report, nil, start, known)
	}
	facts, err := observe()
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Remember(s, facts, store.Result{Files: []store.File{{Path: "a.o", Hash: store.Sum(nil)}}}); err != nil {
		t.Fatal(err)
	}
	if _, hit := p.Recall(s); !hit {
		t.Fatal("missed unchanged config")
	}
	put(t, dir, include+"/other.h", "#define OTHER 2\n")
	if _, hit := p.Recall(s); !hit {
		t.Fatal("an unused header of the same directory caused a miss")
	}
	put(t, dir, include+"/lib/config.h", "#define VALUE 2\n")
	if _, err := observe(); err == nil {
		t.Fatal("accepted a concurrent edit")
	}
	if _, hit := p.Recall(s); hit {
		t.Fatal("missed a later edit")
	}
}

func TestUntrustedGeneratedHeaders(t *testing.T) {
	cache := scratch(t)
	generated := filepath.Join(cache, "o", strings.Repeat("b", 32))
	f := Foreign{projectCache: cache, Search: []string{cache, generated}}
	reject := func() {
		t.Helper()
		known := map[string]inputState{}
		f.generatedHeaders(known)
		if len(known) != 0 {
			t.Fatal("unexpected input", known)
		}
	}
	reject()
	put(t, cache, "config.h", "no digest")
	put(t, cache, "o/short/config.h", "no digest")
	f.Search = append(f.Search, filepath.Join(cache, "o/short"))
	put(t, generated, "real/config.h", "data")
	if err := os.Symlink("real/config.h", filepath.Join(generated, "linked.h")); err != nil {
		t.Fatal(err)
	}
	known := map[string]inputState{}
	f.generatedHeaders(known)
	if _, ok := known[filepath.Join(generated, "real/config.h")]; !ok || len(known) != 1 {
		t.Fatal("expected the regular file alone", known)
	}
	alias := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(cache, alias); err != nil {
		t.Fatal(err)
	}
	link := Foreign{projectCache: alias, Search: []string{strings.Replace(generated, cache, alias, 1)}}
	known = map[string]inputState{}
	link.generatedHeaders(known)
	if len(known) != 0 {
		t.Fatal("followed a symlinked generated path")
	}
	if err := os.Chmod(filepath.Join(generated, "real/config.h"), 0); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() != 0 {
		reject()
	}
}

func TestForeignNotesKeyMigration(t *testing.T) {
	p := Plan{Action: Action{Args: []string{"build-obj", "test.c"}}, Foreign: &Foreign{}}
	payload, err := json.Marshal(struct {
		Action
		Host, Dir string
	}{p.Action, "", ""})
	if err != nil {
		t.Fatal(err)
	}
	if old := store.Sum(append([]byte("gust-zig-foreign-v2\x00"), payload...)); p.Key() == old {
		t.Fatal("old notes could miss a shadow beside a macro use")
	}
	if old := store.Sum(append([]byte("gust-zig-foreign-v3\x00"), payload...)); p.Key() == old {
		t.Fatal("old notes could miss changes in header identity")
	}
	if old := store.Sum(append([]byte("gust-zig-foreign-v4\x00"), payload...)); p.Key() == old {
		t.Fatal("old results can name a private cache")
	}
	if old := store.Sum(append([]byte("gust-zig-foreign-v5\x00"), payload...)); p.Key() == old {
		t.Fatal("old notes knew one definition per include macro")
	}
	p.Foreign = nil
	if p.Key() != p.Action.Key() {
		t.Fatal("unrelated key changed")
	}
}

func TestIsolateCMisses(t *testing.T) {
	for _, path := range []string{"a.c", "a.cc", "a.cpp", "a.cxx", "a.C", "a.s", "a.S"} {
		p := Plan{Foreign: &Foreign{Inputs: []string{"archive.a", path}}}
		if !p.IsolateC() {
			t.Errorf("reused compiler cache for %s", path)
		}
	}
	if !(Plan{Action: Action{CLibrary: "bundled"}}).IsolateC() {
		t.Fatal("portable object needs isolation")
	}
	for _, p := range []Plan{
		{},
		{Foreign: &Foreign{Inputs: []string{"library.so", "unit.o", "archive.a"}}},
		{Action: Action{Args: []string{"translate-c"}}, Foreign: &Foreign{Inputs: []string{"api.c"}}},
	} {
		if p.IsolateC() {
			t.Fatalf("unnecessary isolation for %+v", p)
		}
	}
}

func TestHeaderOperands(t *testing.T) {
	dir := scratch(t)
	log := filepath.Join(dir, "ordinary.log")
	put(t, dir, "ordinary.log", "unrelated")
	put(t, dir, "src/a.c", "#include <config.h>\n# include /* comment */ HEADER\n#include FLAG\n"+
		"#if 1 < 2 && __has_include(\"maybe.h\") && 3 > 2\n#endif\n")
	put(t, dir, "one/config.h", fmt.Sprintf("#define PATH_LOG %q\n", log)+
		"#define HEADER \\\n \"real.h\" /* continued */\n"+
		"/*\n#include \"comment.h\"\n*/\n"+
		"// #include \"line.h\"\n"+
		"const char *s = \"100%%\";\n"+
		"#define VERSION \"release.h\"\n"+
		"#define MARKER \"/*\"\n")
	put(t, dir, "two/real.h", "")
	put(t, dir, "two/flag.h", "")
	p, err := foreignPlan(t, dir, "build-obj", "-Ione", "-Itwo", "-cflags", "-D", "FLAG=\"flag.h\"", "--", "src/a.c")
	if err != nil {
		t.Fatal(err)
	}
	p.Foreign.Search = p.Foreign.Search[:2]
	facts, err := observed(t, p, "", "src/a.c", "two/real.h", "one/config.h", "two/flag.h")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range facts {
		if !slices.Contains([]string{"a.c", "config.h", "real.h", "flag.h", "maybe.h"}, filepath.Base(f.Path)) {
			t.Errorf("ordinary string reached the filesystem: %s", f.Path)
		}
	}
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	result := store.Result{Files: []store.File{{Path: "test.o", Hash: store.Sum(nil)}}}
	if err := p.Remember(s, facts, result); err != nil {
		t.Fatal(err)
	}
	put(t, dir, "ordinary.log", "changed")
	for _, name := range []string{"src/real.h", "one/real.h", "src/flag.h", "one/flag.h", "src/maybe.h", "two/maybe.h"} {
		if _, hit := p.Recall(s); !hit {
			t.Fatalf("unexpected miss before adding %s", name)
		}
		put(t, dir, name, "shadow")
		if _, hit := p.Recall(s); hit {
			t.Errorf("missed new header %s", name)
		}
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	put(t, dir, "two/real.h", "edited")
	if _, hit := p.Recall(s); hit {
		t.Error("reused an edited header")
	}
}

func TestHeaderDirectives(t *testing.T) {
	o := observer{names: map[string]map[string]bool{}, macros: map[string][]string{}}
	source := "\xef\xbb\xbf#/*x*/include_next <next.h>\r\n#import \"import.h\"\n#embed \"resource.bin\"\n" +
		"/* ignored */ # include /*multi\nline*/ \"real.h\"\n" +
		"#if 1 < 2 && 3 > 2\n#endif\n" +
		"int x = 10 / 5; char y = '\\''; char *m = \"\\\" //\";\n" +
		"#if defined(__has_include_next) && __has_include_next(<maybe.h>) && __has_embed(\"other.bin\")\n#endif\n" +
		"#include \"windows\\sample.h\"\n// #include \"absent\""
	if err := o.directives([]byte(source), "src", false); err != nil {
		t.Fatal(err)
	}
	want := []string{"next.h", "import.h", "resource.bin", "real.h", "maybe.h", "other.bin", "windows\\sample.h"}
	for _, name := range want {
		if !o.names[name]["src"] {
			t.Errorf("missed %s", name)
		}
	}
	if len(o.names) != len(want) {
		t.Fatalf("extra names: %v", o.names)
	}
}

func TestUncertainHeaderOperands(t *testing.T) {
	dir := scratch(t)
	p, err := foreignPlan(t, dir, "build-obj", "-cflags", "-DCMD=\"flag.h\"", "--", "a.c")
	if err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{
		"#include \"sub/../a.h\"",
		"#if __has_include(<sub/../a.h>)",
		"#define H \"sub/../a.h\"\n#include H",
		"#include __FILE__",
		"#define PATH <linux/file.h>\n#include PATH",
		"#define part other\n#define PATH <part/file.h>\n#include PATH",
		"#define PATH < file.h >\n#include PATH",
		"#define PATH <__x/file.h>\n#include PATH",
		"#define CMD 1\n#include CMD",
		"#define ALIAS FULL\n#define FULL(x) <x>\n#include ALIAS",
		"#define PATH \"a\\\"b.h\"\n#include PATH",
		"#define NAME(x) #x\n#include NAME(test.h)",
		"#define NAME \"a\" \"b\"\n#include NAME",
		"#define ALIAS __has_include\n#if ALIAS(CMD)",
		"#define ALIAS __has_include\n#if ALIAS(<a b.h>)",
		"#define ALIAS __has_include\n#define OTHER ALIAS\n#if OTHER(\"file.h\")",
		"#define HAS(x) __has_include(y)\n#if HAS(\"file.h\")",
		"#define HAS(x) (__has_include(x) && 1)\n#if HAS(\"file.h\")",
		"#define ALIAS __has_include\n#define CAT(a) ALI##a\n#if CAT(AS)(\"file.h\")",
		"#define CAT(a) __has_##a\n#if CAT(include)(\"file.h\")",
		"#define CAT(a) a##_include\n#if CAT(__has)(\"file.h\")",
		"#define CAT(a,b) a##_##b\n#if CAT(_,has_include)(\"file.h\")",
		"#define CAT(a) a##e\n#if CAT(__has_includ)(\"file.h\")",
		"#define CAT(a) _##a\n#if CAT(_has_include)(\"file.h\")",
		"#define CAT(a) + _##a\n#if CAT(_has_include)(\"file.h\")",
		"#define CAT(a,b) x##a##b\n#if CAT(y __has_,include)(\"file.h\")",
		"#define ONE(a) TW##a\n#define TWO(a,b) a##b\n#if ONE(O)(__has_,include)(\"file.h\")",
		"#define CALL(op) op\n#if CALL(__has_include)(\"maybe.h\")",
		"#define CAT(a,b) a ## b\n#if CAT(__has_,include)(\"probe.h\")\n#endif",
		"#define CAT(a,b) a%:%:b\n#define ALIAS CAT\n#elif ALIAS(__has_,embed)(\"probe.bin\")",
		"#if __has_include/*x*/(CMD)",
		"#if __has_embed(<not/*comment*/gone>)",
		"#include \"invalid\x00.h\"",
		"#define BEFORE 1\r#include \"missed.h\"",
		"#include \"\xff\"",
		"#include <a/*b*/c.h>",
		"#include \"" + strings.Repeat("h", 256) + "\"",
		"/* missing end",
		"??=include \"trigraph.h\"",
		"%:include \"digraph.h\"",
		"const char *raw = R\"(unparsed)\";",
		"const char *raw = u8R\"(unparsed)\";",
	} {
		put(t, dir, "a.c", source)
		if _, err := observed(t, p, "", "a.c"); err == nil {
			t.Errorf("trusted %q", source)
		}
	}
}

// Every definition of an include macro can become the active one, and an
// undefined macro can only be in a branch that the compiler skipped.
func TestIncludeMacroCandidates(t *testing.T) {
	dir := scratch(t)
	p, err := foreignPlan(t, dir, "build-obj", "-Ione", "-cflags", "-DCMD=\"flag.h\"", "--", "a.c")
	if err != nil {
		t.Fatal(err)
	}
	p.Foreign.Search = p.Foreign.Search[:1]
	put(t, dir, "a.c", "#ifdef ABSENT\n#include ABSENT\n#endif\n#ifdef X\n#define CMD \"other.h\"\n#define ALIAS <x/angle.h>\n#else\n#define ALIAS CMD\n#endif\n"+
		"#define LOOP LOOP2\n#define LOOP2 LOOP\n#ifdef LOOP3\n#include LOOP\n#endif\n#include ALIAS\n")
	facts, err := observed(t, p, "", "a.c")
	if err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Remember(s, facts, store.Result{Files: []store.File{{Path: "test.o", Hash: store.Sum(nil)}}}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"flag.h", "one/flag.h", "other.h", "one/other.h", "x/angle.h", "one/x/angle.h"} {
		if _, hit := p.Recall(s); !hit {
			t.Fatalf("unexpected miss before adding %s", name)
		}
		put(t, dir, name, "")
		if _, hit := p.Recall(s); hit {
			t.Errorf("missed new header %s", name)
		}
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
}

// Real packages wrap __has_include, and paste names in conditions that
// cannot turn into a header probe.
func TestRenamedHeaderProbes(t *testing.T) {
	dir := scratch(t)
	p, err := foreignPlan(t, dir, "build-obj", "a.c")
	if err != nil {
		t.Fatal(err)
	}
	p.Foreign.Search = nil
	put(t, dir, "a.c", "#include \"sub/b.h\"\n#if defined(HAS) && HAS(\"one.h\") || WRAP(<two.h>)\n#endif\n#if MASK(3) && NUMBER(4) == VERSION(1) && LONG(2)\n#endif\n"+
		"#define MASK(id) (1 << ID_##id)\n#define ID_3 3\n#define NUMBER(x) x##ULL\n#define VERSION(n) PROJECT_##n\n#define PROJECT_1 1\n#define LONG(x) x##L\n#define ALLOW(a,b) a##b\n#define SEPARATOR \"/\"\nconst char *s = \"a\"SEPARATOR\"b\";\n")
	put(t, dir, "sub/b.h", "#ifdef __has_include\n#define HAS __has_include\n#define WRAP(x) __has_include(x)\n#else\n#define HAS(x) 0\n#define WRAP(x) 0\n#endif\n#if HAS(\"three.h\")\n#endif\n")
	facts, err := observed(t, p, "", "a.c", "sub/b.h")
	if err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Remember(s, facts, store.Result{Files: []store.File{{Path: "test.o", Hash: store.Sum(nil)}}}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"one.h", "two.h", "sub/three.h"} {
		if _, hit := p.Recall(s); !hit {
			t.Fatalf("unexpected miss before adding %s", name)
		}
		put(t, dir, name, "")
		if _, hit := p.Recall(s); hit {
			t.Errorf("missed new header %s", name)
		}
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestHeaderParentResolution(t *testing.T) {
	dir := scratch(t)
	put(t, dir, "src/arch/a.c", "#include \"../../config.h\"\n")
	put(t, dir, "config.h", "#define CONFIG 1\n")
	put(t, dir, "other/config.h", "#define CONFIG 2\n")
	if err := os.MkdirAll(filepath.Join(dir, "other/base/child"), 0700); err != nil {
		t.Fatal(err)
	}
	p, err := foreignPlan(t, dir, "build-obj", "src/arch/a.c", "-Isub/child")
	if err != nil {
		t.Fatal(err)
	}
	p.Foreign.Search = p.Foreign.Search[:1]
	facts, err := observed(t, p, "", "src/arch/a.c", "config.h")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(facts, func(f Fact) bool {
		return f.Path == dir+"/sub/child/../../config.h" && f.Hash == ""
	}) {
		t.Fatal("missing search path was cleaned before lookup")
	}
	if err := os.Symlink("other/base", filepath.Join(dir, "sub")); err != nil {
		t.Fatal(err)
	}
	if _, err := observed(t, p, "", "src/arch/a.c", "config.h"); err == nil {
		t.Fatal("a parent crossed a directory symlink")
	}
}

func TestMacroBudget(t *testing.T) {
	o := observer{definitions: maxFacts - 1, macros: map[string][]string{}}
	if err := o.directives([]byte("#define SAME 1\n#define SAME 1\n"), "src", false); err == nil {
		t.Fatal("accepted too many macros")
	}
	o = observer{macroBytes: 64 << 20}
	if err := o.directives([]byte("#if FLAG"), "src", false); err == nil {
		t.Fatal("accepted oversized preprocessor input")
	}
}

func TestConditionExpansions(t *testing.T) {
	o := observer{macros: map[string][]string{}}
	if err := o.directives([]byte("#if A && B || C\n#endif"), "src", false); err != nil {
		t.Fatal(err)
	}
	if err := o.directives([]byte("#define A B\n#define B A\n#define C 1\n#define CAT(a,b) a##b\n#if CAT(A,B)\n#endif"), "system", true); err != nil {
		t.Fatal(err)
	}
	if o.pastedCondition() {
		t.Fatal("unrelated paste or expansion cycle disabled caching")
	}
	o.define("C", "CAT")
	if !o.pastedCondition() {
		t.Fatal("missed a condition using a helper from a later header")
	}
}
