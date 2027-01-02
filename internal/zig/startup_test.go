package zig

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"gust/internal/store"
)

const fakeRoot = "GUST_TEST_FAKE_ROOT"

// The test binary also plays the compiler, because Gust only remembers the
// answers of a native executable named zig.
func TestMain(m *testing.M) {
	root := os.Getenv(fakeRoot)
	// Compiler actions clear the fixture environment. Never let an
	// unexpected bootstrap recursively run the suite in the fake compiler.
	if filepath.Base(os.Args[0]) == "zig" && len(os.Args) > 1 && os.Args[1] == "build-exe" {
		os.Exit(3)
	}
	if root == "" || filepath.Base(os.Args[0]) != "zig" {
		os.Exit(m.Run())
	}
	log, err := os.OpenFile(filepath.Join(root, "calls"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		os.Exit(2)
	}
	fmt.Fprintln(log, os.Args[1])
	exe, lib, global := filepath.Join(root, "zig"), filepath.Join(root, "lib"), os.Getenv("ZIG_GLOBAL_CACHE_DIR")
	switch os.Args[1] {
	case "env":
		fmt.Printf("    .zig_exe = %q,\n    .lib_dir = %q,\n    .global_cache_dir = %q,\n    .version = \"0.17.1\",\n    .target = \"x86_64-linux-musl\",\n", exe, lib, global)
	case "run":
		fmt.Println("x86_64-linux-musl\nbaseline+aes")
	case "build":
		fmt.Printf("info: %s/o/0123456789abcdef0123456789abcdef/maker build --zig-lib=%s --zig=%s --global-cache=%s --seed=0x1234 --gust-find-maker\n", global, lib, exe, global)
	default:
		os.Exit(3)
	}
	os.Exit(0)
}

func TestStartupIsRemembered(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only Linux describes the processor in readable files")
	}
	root, cache := scratch(t), scratch(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(root, "zig")
	install := func() {
		t.Helper()
		in, err := os.Open(self)
		if err != nil {
			t.Fatal(err)
		}
		defer in.Close()
		out, err := os.OpenFile(exe+".new", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0700)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(out, in); err != nil {
			t.Fatal(err)
		}
		if err := out.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(exe+".new", exe); err != nil {
			t.Fatal(err)
		}
	}
	install()
	if startupKey(exe) != "" {
		t.Error("a compiler installed a moment ago must be asked again")
	}
	put(t, root, "lib/std/std.zig", "source")
	const maker = "global/o/0123456789abcdef0123456789abcdef/maker"
	put(t, root, maker, "maker")
	t.Setenv(fakeRoot, root)
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	t.Setenv("ZIG_GLOBAL_CACHE_DIR", filepath.Join(root, "global"))

	// calls runs one build start and reports what it asked Zig.
	var prefix *compilerPrefix
	calls := func() string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, "calls"), nil, 0600); err != nil {
			t.Fatal(err)
		}
		tool, id, runner, err := Preflight(t.Context(), exe, cache, "/shim", []string{"test"})
		prefix = tool.prefix
		if err != nil || id == "" || tool.CPU != "baseline+aes" || tool.Exe != exe || runner == nil ||
			runner.Path != filepath.Join(root, maker) || !slices.Contains(runner.Args, "--zig=/shim") || runner.Args[len(runner.Args)-1] != "test" {
			t.Fatalf("%+v %q %v %v", tool, id, runner, err)
		}
		data, err := os.ReadFile(filepath.Join(root, "calls"))
		if err != nil {
			t.Fatal(err)
		}
		asked := strings.Fields(string(data))
		slices.Sort(asked)
		return strings.Join(asked, " ")
	}
	expect := func(when, want string) {
		t.Helper()
		if got := calls(); got != want {
			t.Errorf("%s: asked Zig for %q, expected %q", when, got, want)
		}
	}
	const all = "build env run"

	time.Sleep(store.Settled + 100*time.Millisecond)
	expect("a settled compiler", all)
	if cloneHash(sha256.New()) != nil && (prefix == nil || prefix.path != exe) {
		t.Fatal("fresh preflight discarded compiler state")
	}
	expect("nothing changed", "")
	if prefix != nil {
		t.Fatal("compiler state survived across builds")
	}

	t.Setenv("ZIG_VERBOSE_CC", "1")
	expect("a Zig setting changed", all)
	t.Setenv("ZIG_VERBOSE_CC", "")
	t.Setenv("HOME", scratch(t))
	expect("another home directory", all)
	expect("the same home directory", "")

	put(t, root, "lib/std/std.zig", "edited")
	expect("an edited standard library", "build")
	expect("the same edited library", "")

	// Zig may delete the runner when its cache is cleaned.
	if err := os.Remove(filepath.Join(root, maker)); err != nil {
		t.Fatal(err)
	}
	expect("a deleted runner", "build")
	put(t, root, maker, "maker")

	// A second library that Zig would prefer.
	put(t, root, "lib/zig/std/std.zig", "source")
	if got := calls(); !strings.Contains(got, "env") {
		t.Errorf("ignored a library that Zig finds first: %q", got)
	}
	if err := os.RemoveAll(filepath.Join(root, "lib/zig")); err != nil {
		t.Fatal(err)
	}

	install()
	expect("a replaced compiler", all)
}

func TestRecheckNoticesAnotherToolchain(t *testing.T) {
	root, cache := scratch(t), scratch(t)
	self, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(root, "zig")
	if err := os.WriteFile(exe, self, 0700); err != nil {
		t.Fatal(err)
	}
	put(t, root, "lib/std/std.zig", "source")
	put(t, root, "lib/libc/a.h", "header")
	t.Setenv(fakeRoot, root)
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	t.Setenv("ZIG_GLOBAL_CACHE_DIR", filepath.Join(root, "global"))
	tool, id, _, err := Preflight(t.Context(), exe, cache, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	memos := filepath.Join(cache, "support/fingerprints")
	if left, _ := os.ReadDir(memos); len(left) != 0 {
		t.Error("remembered a library that another quick edit could change unnoticed")
	}
	s := &Sources{Cache: cache}
	check := func(what string, want error) {
		t.Helper()
		if err := s.Recheck(t.Context(), exe, tool, id); err != want {
			t.Errorf("%s: %v, want %v", what, err, want)
		}
	}
	check("nothing changed", nil)
	put(t, root, "lib/std/std.zig", "edited")
	check("an edited library", errZigChanged)
	put(t, root, "lib/std/std.zig", "source")
	check("an undone edit", nil)
	put(t, root, "lib/libc/a.h", "edited")
	check("a C header that no program used", nil)
	put(t, root, "lib/libc/a.h", "header")
	if _, err := s.library(tool); err != nil {
		t.Fatal(err)
	}
	put(t, root, "lib/libc/a.h", "edited")
	check("a C header", errZigChanged)
	put(t, root, "lib/libc/a.h", "header")
	check("an undone C header", nil)
	other := tool
	other.Target = "x86_64-linux-gnu"
	if err := s.Recheck(t.Context(), exe, other, id); err != errZigChanged {
		t.Errorf("another C library on this machine: %v", err)
	}
	time.Sleep(store.Settled + 100*time.Millisecond)
	check("a settled library", nil)
	if left, _ := os.ReadDir(memos); len(left) != 2 {
		t.Errorf("%d fingerprints remembered, want 2", len(left))
	}
}

func TestStartupRecordsAreChecked(t *testing.T) {
	cache, root := scratch(t), scratch(t)
	put(t, root, "lib/std/std.zig", "source")
	exe := filepath.Join(root, "zig")
	good := Tool{Exe: exe, Lib: filepath.Join(root, "lib"), Global: "/global", Version: "0.17.1", Target: "x86_64-linux-musl", CPU: "baseline"}
	rememberTool(cache, "key", good)
	if got, ok := recallTool(cache, "key", exe); !ok || got != good {
		t.Fatalf("%+v %t", got, ok)
	}
	for name, damage := range map[string]func(*Tool){
		"compiler": func(v *Tool) { v.Exe = "/other/zig" },
		"library":  func(v *Tool) { v.Lib = "/other/lib" },
		"cache":    func(v *Tool) { v.Global = "relative" },
		"version":  func(v *Tool) { v.Version = "0.99.0" },
		"target":   func(v *Tool) { v.Target = "" },
		"CPU":      func(v *Tool) { v.CPU = "" },
	} {
		bad := good
		damage(&bad)
		data := fmt.Sprintf(`{"Exe":%q,"Lib":%q,"Global":%q,"Version":%q,"Target":%q,"CPU":%q}`, bad.Exe, bad.Lib, bad.Global, bad.Version, bad.Target, bad.CPU)
		put(t, cache, "support/startup/key", data)
		if _, ok := recallTool(cache, "key", exe); ok {
			t.Errorf("accepted a record with the wrong %s", name)
		}
	}
	for _, data := range []string{"", "{", "[]", `{"Exe":"a","Exe":"b"}`, `{"Extra":1}`} {
		put(t, cache, "support/startup/key", data)
		if _, ok := recallTool(cache, "key", exe); ok {
			t.Errorf("accepted damaged record %q", data)
		}
	}
	if _, ok := recallTool(cache, "", exe); ok {
		t.Error("used a record without a key")
	}
	for _, name := range []string{"HOME", "XDG_CACHE_HOME", "ZIG_GLOBAL_CACHE_DIR"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, "relative")
			if startupKey(exe) != "" {
				t.Error("remembered a path that depends on the working directory")
			}
		})
	}
	t.Setenv("ZIG_LIB_DIR", "/lib")
	if startupKey(exe) != "" {
		t.Error("remembered a separately selected library")
	}
}
