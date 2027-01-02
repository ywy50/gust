package app

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func setupCObject(t *testing.T) string {
	t.Helper()
	if runtime.GOOS != "linux" || os.Getenv("GUST_TEST_ZIG") == "" {
		t.Skip("set GUST_TEST_ZIG to test real C object hits")
	}
	zig, err := exec.LookPath(os.Getenv("GUST_TEST_ZIG"))
	if err != nil {
		t.Fatal(err)
	}
	zig, err = filepath.Abs(zig)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GUST_CACHE_DIR", t.TempDir())
	for _, key := range []string{"ZIG_LIBC", "CPATH", "C_INCLUDE_PATH", "CPLUS_INCLUDE_PATH", "LIBRARY_PATH", "HOMEBREW_PREFIX", "NIX_CFLAGS_COMPILE", "NIX_CFLAGS_LINK", "NIX_LDFLAGS"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(t.TempDir())
	return zig
}

func TestRetainedCManifestShadow(t *testing.T) {
	zig := setupCObject(t)
	write := func(name, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("src/unit.c", "#include <config.h>\n#include HEADER\nint answer(void) { return VALUE; }\n")
	write("first/config.h", "#define HEADER \"value.h\"\n")
	write("second/value.h", "#define VALUE 1\n")
	args := []string{"build-obj", "src/unit.c", "-Ifirst", "-Isecond", "-OReleaseSmall", "-fstrip"}
	object := func() []byte {
		t.Helper()
		out, err := os.ReadFile("unit.o")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove("unit.o"); err != nil {
			t.Fatal(err)
		}
		return out
	}
	plain := func(cache string) []byte {
		t.Helper()
		if out, err := exec.CommandContext(t.Context(), zig, append(args, "--cache-dir", cache, "-femit-bin=unit.o")...).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
		return object()
	}
	buildWithGust := func(want []byte, hit int64) {
		t.Helper()
		b := &build{ctx: t.Context(), opts: options{local: true, trace: true}}
		if code, err := b.start(zig, append(args, "--cache-dir", "retained", "-femit-bin=unit.o")); code != 0 || err != nil {
			t.Fatal(code, err)
		}
		if int64(b.local.Load()) != 1-hit || int64(b.hits.Load()) != hit || b.fallbacks.Load() != 0 {
			t.Fatalf("wanted %d hits, got %d local, %d hits and %d fallbacks", hit, b.local.Load(), b.hits.Load(), b.fallbacks.Load())
		}
		if !bytes.Equal(object(), want) {
			t.Fatal("object differs from fresh plain Zig")
		}
	}
	// Keep Zig's old local manifest in place as the new sibling appears.
	before := plain("retained")
	time.Sleep(200 * time.Millisecond)
	buildWithGust(before, 0)
	buildWithGust(before, 1)
	write("src/value.h", "#define VALUE 2\n")
	after := plain("fresh")
	if bytes.Equal(before, after) {
		t.Fatal("shadow did not change the plain object")
	}
	time.Sleep(200 * time.Millisecond)
	buildWithGust(after, 0)
	buildWithGust(after, 1)
}

func TestCHeaderIdentity(t *testing.T) {
	const header = "#pragma once\n#ifdef VALUE\n#undef VALUE\n#define VALUE 2\n#else\n#define VALUE 1\n#endif\n"
	const answer = "int answer(void) {return VALUE;}\n"
	for _, mode := range []string{"hardlink", "symlink", "copy", "parent", "leading-parent"} {
		t.Run(mode, func(t *testing.T) {
			zig := setupCObject(t)
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			write := func(name, data string) { must(os.WriteFile(name, []byte(data), 0600)) }
			change := func() {
				must(os.Remove("b.h"))
				write("b.h", header)
			}
			args := []string{"build-obj", "-OReleaseSmall", "-fstrip", "-femit-bin=main.o"}
			source := "main.c"
			switch mode {
			case "parent":
				write("optional.h", "")
				write(source, "#if __has_include(\"sub/../optional.h\")\n#define VALUE 2\n#else\n#define VALUE 1\n#endif\n"+answer)
				change = func() { must(os.Mkdir("sub", 0700)) }
			case "leading-parent":
				must(os.Mkdir("src", 0700))
				must(os.Mkdir("inc", 0700))
				source = "src/main.c"
				args = append(args, "-Iinc/sub")
				write("inc/optional.h", "")
				write(source, "#if __has_include(\"../optional.h\")\n#define VALUE 2\n#else\n#define VALUE 1\n#endif\n"+answer)
				change = func() { must(os.Mkdir("inc/sub", 0700)) }
			default:
				write(source, "#include \"a.h\"\n#include \"b.h\"\n"+answer)
				write("a.h", header)
				switch mode {
				case "hardlink":
					must(os.Link("a.h", "b.h"))
				case "symlink":
					must(os.Symlink("a.h", "b.h"))
				case "copy":
					write("b.h", header)
					change = func() {
						must(os.Remove("b.h"))
						must(os.Link("a.h", "b.h"))
					}
				}
			}
			args = append(args, source)
			object := func() []byte {
				data, err := os.ReadFile("main.o")
				must(err)
				must(os.Remove("main.o"))
				return data
			}
			var before []byte
			for phase := range 2 {
				if phase == 1 {
					change()
				}
				if log, err := exec.CommandContext(t.Context(), zig, append(args, "--cache-dir", t.TempDir())...).CombinedOutput(); err != nil {
					t.Fatal(err, string(log))
				}
				want := object()
				if bytes.Equal(before, want) {
					t.Fatal("changing the path did not change the plain object")
				}
				before = want
				time.Sleep(200 * time.Millisecond)
				for attempt := range 2 {
					b := &build{ctx: t.Context(), opts: options{local: true, trace: true}}
					code, err := b.start(zig, append(args, "--cache-dir", t.TempDir()))
					must(err)
					if code != 0 || !bytes.Equal(object(), want) {
						t.Fatalf("phase %d attempt %d differs from fresh plain Zig", phase, attempt)
					}
					wantHit := int64(attempt)
					if mode == "parent" {
						wantHit = 0
					}
					if int64(b.hits.Load()) != wantHit || int64(b.local.Load()) != 1-wantHit || b.fallbacks.Load() != 0 {
						t.Errorf("phase %d attempt %d: expected %d hits, got %d hits, %d local and %d fallbacks", phase, attempt, wantHit, b.hits.Load(), b.local.Load(), b.fallbacks.Load())
					}
				}
			}
		})
	}
}

func TestCObjectShadowAndSearchPaths(t *testing.T) {
	zig := setupCObject(t)
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	args := []string{"build-obj", "-target", "x86_64-linux-musl", "-OReleaseSmall", "-fstrip", "-lc", "main.c"}
	plain := func(cache string) []byte {
		t.Helper()
		if out, err := exec.CommandContext(t.Context(), zig, append(args, "--cache-dir", cache, "-femit-bin=plain.o")...).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
		return read("plain.o")
	}
	buildObject := func(cache string, wantHits int64) []byte {
		t.Helper()
		b := &build{ctx: t.Context(), opts: options{local: true}}
		if code, err := b.start(zig, append(args, "--cache-dir", cache, "-femit-bin=unit.o")); code != 0 || err != nil || int64(b.hits.Load()) != wantHits {
			t.Fatal(code, err, b.hits.Load())
		}
		data := read("unit.o")
		if err := os.Remove("unit.o"); err != nil {
			t.Fatal(err)
		}
		return data
	}
	write("main.c", "#include \"limits.h\"\nint foo(void) {return CHAR_BIT;}\n")
	before := buildObject("client", 0)
	write("limits.h", "#define CHAR_BIT 25\n")
	want := plain("fresh")
	if bytes.Equal(before, want) || !bytes.Equal(buildObject("client", 0), want) || !bytes.Equal(buildObject("new", 1), want) {
		t.Fatal("new project header must shadow the bundled header on a miss and on replay")
	}
	if err := os.Mkdir("extra", 0700); err != nil {
		t.Fatal(err)
	}
	write("main.c", "#include <limits.h>\nint foo(void) {return CHAR_BIT;}\n")
	write("extra/limits.h", "#define CHAR_BIT 13\n")
	t.Setenv("CPATH", "extra")
	want = plain("search")
	if bytes.Equal(before, want) || runZig(t.Context(), options{local: true}, zig, append(args, "--cache-dir", "extra-cache", "-femit-bin=path.o")) != 0 || !bytes.Equal(read("path.o"), want) {
		t.Fatal("CPATH lookup differed from plain Zig")
	}
}

func TestCObjectRejectsStaleHit(t *testing.T) {
	zig := setupCObject(t)
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("a.c", "#include \"value.h\"\nint value(void) { return VALUE; }\n")
	write("value.h", "#define VALUE 4\n")
	args := []string{"build-obj", "a.c", "-target", "aarch64-linux-musl", "-fstrip", "-OReleaseSmall", "-femit-bin=unit.o"}
	b := &build{ctx: t.Context(), opts: options{local: true}}
	if code, err := b.start(zig, args); code != 0 || err != nil {
		t.Fatal(code, err)
	}
	p, err := b.sources.Plan(b.tool, b.id, b.dir, args, false)
	if err != nil || p.Local() {
		t.Fatal(p, err)
	}
	if _, _, err := b.compile(p); err != nil || b.hits.Load() != 1 {
		t.Fatal("missing client hit", err)
	}
	if err := os.Remove("unit.o"); err != nil {
		t.Fatal(err)
	}
	write("value.h", "#define VALUE 5\n")
	if _, _, err := b.compile(p); err == nil || !strings.Contains(err.Error(), "input changed") {
		t.Fatalf("accepted stale header: %v", err)
	}
	if _, err := os.Stat("unit.o"); !os.IsNotExist(err) {
		t.Fatal("stale object was installed")
	}
	write("value.h", "#define VALUE 6\n")
	p, err = b.sources.Plan(b.tool, b.id, b.dir, args, false)
	if err != nil || p.Local() {
		t.Fatal(p, err)
	}
	if err := os.RemoveAll(filepath.Join(b.store.Dir, "tmp")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.compile(p); !os.IsNotExist(err) {
		t.Fatal("expected private cache failure", err)
	}
}

// Built directly, Zig names the object of its own code after a random
// directory, such as .zig-cache/tmp/0123abcd/demo_zcu.o. List the members of
// a static library with the plain name for that one. Offsets depend on the
// lengths of names, so leave them out.
func libraryMembers(t *testing.T, data []byte) []string {
	t.Helper()
	rest, ok := bytes.CutPrefix(data, []byte("!<arch>\n"))
	if !ok {
		t.Fatalf("not a static library: %.20q", data)
	}
	var out []string
	var names []byte
	for len(rest) > 60 {
		name := strings.TrimRight(string(rest[:16]), " ")
		size, err := strconv.Atoi(strings.TrimRight(string(rest[48:58]), " "))
		if err != nil || size > len(rest)-60 {
			t.Fatal("damaged static library", err)
		}
		body := rest[60 : 60+size]
		rest = rest[min(60+size+size%2, len(rest)):]
		switch {
		case name == "//":
			names = body
			continue
		case name == "/" && len(out) == 0:
			body = body[4+4*binary.BigEndian.Uint32(body):] // the symbol names
		case name == "/":
			continue // a second index for Windows
		case strings.HasPrefix(name, "/"):
			at, err := strconv.Atoi(name[1:])
			if err != nil || at >= len(names) {
				t.Fatal("damaged member name", name)
			}
			end := bytes.IndexAny(names[at:], "\n\x00")
			name = string(names[at : at+end])
		}
		if base := filepath.Base(strings.TrimSuffix(name, "/")); strings.Contains(base, "_zcu.") {
			name = base
		}
		out = append(out, name+"\x00"+string(body))
	}
	return out
}

// A miss compiles C code in a private cache. Its path must not reach any
// output, and every output must be the one that Zig builds alone.
func TestPrivateCacheStaysPrivate(t *testing.T) {
	zig := setupCObject(t)
	for name, data := range map[string]string{
		"one.c": "#include \"one.h\"\nint one(void) {return ONE;}\n", "one.h": "#define ONE 1\n", "main.c": "int one(void);\nint main(void) {return one() - 1;}\n",
		"second.cpp": "#include \"one.h\"\nextern \"C\" int second(void) {return ONE + 1;}\n",
		"mixed.zig":  "extern fn one() c_int;\nexport fn three() c_int { return one() + 2; }\n",
	} {
		if err := os.WriteFile(name, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(200 * time.Millisecond)
	here, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	store := os.Getenv("GUST_CACHE_DIR")
	type form struct {
		name string
		args []string
	}
	static := []form{
		{"libdemo.a", []string{"build-lib", "one.c"}},
		{"libdemo.a", []string{"build-lib", "one.c", "second.cpp"}},
		{"libdemo.a", []string{"build-lib", "one.c", "mixed.zig"}},
	}
	others := []form{
		{"demo.o", []string{"build-obj", "one.c"}},
		{"demo.o", []string{"build-obj", "second.cpp"}},
		{"libdemo.so", []string{"build-lib", "-dynamic", "one.c", "second.cpp"}},
		{"demo", []string{"build-exe", "one.c", "main.c"}},
	}
	check := func(f form, target, cache string, flags ...string) {
		t.Helper()
		// Debug information for Windows stores the path of the object, and
		// Gust does not publish Zig 0.16's libraries that mix Zig and C.
		// Zig has to build those itself.
		windowsDebug := strings.Contains(target, "windows") && slices.Contains(flags, "-fno-strip")
		mayDelegate := windowsDebug || slices.Contains(f.args, "mixed.zig")
		name := f.name
		if strings.Contains(target, "windows") {
			name = "demo.lib"
		}
		args := slices.Concat(f.args, flags, []string{"-target", target, "-OReleaseSmall", "-lc", "--name", "demo", "--cache-dir", cache, "-femit-bin=" + name})
		label := strings.Join(args, " ")
		output := func() []byte {
			t.Helper()
			out, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(label, err)
			}
			if err := errors.Join(os.Remove(name), os.RemoveAll(cache)); err != nil {
				t.Fatal(err)
			}
			return out
		}
		var plain [2][]byte
		for i := range plain {
			if out, err := exec.CommandContext(t.Context(), zig, args...).CombinedOutput(); err != nil {
				t.Fatal(label, err, string(out))
			}
			plain[i] = output()
		}
		varies := !bytes.Equal(plain[0], plain[1])
		if varies && !windowsDebug && !slices.Equal(libraryMembers(t, plain[0]), libraryMembers(t, plain[1])) {
			t.Fatalf("%s: plain Zig varies in more than its random directory", label)
		}
		for hits := range int64(2) {
			b := &build{ctx: t.Context(), opts: options{local: true}}
			code, err := b.start(zig, args)
			if err != nil && mayDelegate {
				if _, statErr := os.Stat(name); !errors.Is(statErr, os.ErrNotExist) {
					t.Errorf("%s: published an output before refusing it: %v", label, err)
				}
				t.Logf("%s stays with Zig: %v", label, err)
				return
			}
			if code != 0 || err != nil {
				t.Fatal(label, code, err)
			}
			if b.hits.Load() != hits || b.local.Load() != 1-hits {
				t.Errorf("%s: wanted %d hits, got %d", label, hits, b.hits.Load())
			}
			got := output()
			for _, private := range []string{store, "c-object-"} {
				if bytes.Contains(got, []byte(private)) {
					t.Errorf("%s: output contains %s", label, private)
				}
			}
			if !bytes.Equal(got, plain[0]) && !(varies && !windowsDebug && slices.Equal(libraryMembers(t, got), libraryMembers(t, plain[0]))) {
				t.Errorf("%s: output differs from plain Zig", label)
			}
		}
	}
	for _, target := range []string{"native", "aarch64-linux-musl", "aarch64-macos", "x86_64-macos", "x86_64-windows-gnu"} {
		for _, f := range static {
			check(f, target, ".zig-cache", "-fstrip")
			check(f, target, ".zig-cache", "-fno-strip")
		}
	}
	// The names contain the cache directory, so another one is another library.
	for _, cache := range []string{filepath.Join(here, "deep/er/cache"), filepath.Join(t.TempDir(), "outside")} {
		check(static[0], "native", cache)
	}
	for _, f := range others {
		check(f, "native", ".zig-cache", "-fstrip")
		check(f, "native", ".zig-cache", "-fno-strip")
	}
}
