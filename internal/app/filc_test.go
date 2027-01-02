package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"gust/internal/fleet"
	"gust/internal/store"
)

func TestFilCSelection(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "build", "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"clang", "clang++", "filcc", "fil++"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("driver"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", root)
	if usesFilC("make") || usesFilC("filcc") {
		t.Fatal("absent Fil-C changed the wrapper selection")
	}
	t.Setenv("PATH", bin)
	if usesFilC("clang") {
		t.Fatal("misclassified an ordinary Clang build tree")
	}
	lib := filepath.Join(root, "pizfix", "lib")
	if err := os.MkdirAll(lib, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lib, "filc_crt.o"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"make", "ninja", "cmake", "filcc", "fil++", "clang", "clang++"} {
		if !usesFilC(name) {
			t.Error("missed Fil-C candidate", name)
		}
	}
	if usesFilC("gcc") {
		t.Fatal("Fil-C must not change direct GCC routing")
	}
	if cppCommand(filepath.Join(bin, "clang")) != "filc" || cppCommand("/usr/bin/clang") != "clang" || cppCommand("/usr/bin/gcc") != "gcc" {
		t.Fatal("incorrect compiler trace label")
	}
}

func TestFilCCoordinatorRoutes(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("Linux x86-64 worker route")
	}
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	t.Setenv("GUST_CACHE_DIR", t.TempDir())
	t.Setenv("GUST_CONFIG", filepath.Join(bin, "missing"))
	t.Setenv("GUST_LOCAL_JOBS", "2")
	for _, key := range []string{"GUST_VIA", "GUST_PROVIDER", "GUST_SORTIE", "GUST_DISTCC", "CCACHE_PREFIX", "CCACHE_PREFIX_CPP", "DISTCC_HOSTS", "GUST_INTERNAL_TRAD_DIR", "GUST_CPP_SCAN_JOBS", "GUST_INTERNAL_CPP_SOCKET"} {
		t.Setenv(key, "")
	}
	const inspect = `#!/bin/sh
set -eu
case "$EXPECTED" in
    bypass) test -z "${GUST_INTERNAL_CPP_SOCKET:-}" ;;
    local) test -S "$GUST_INTERNAL_CPP_SOCKET" && test -x "$GUST_INTERNAL_TRAD_FILC" && test -z "${CCACHE_PREFIX:-}" ;;
    workers) test -S "$GUST_INTERNAL_CPP_SOCKET" && test -x "$CCACHE_PREFIX" ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "make"), []byte(inspect), 0700); err != nil {
		t.Fatal(err)
	}
	run := func(opts options, expected string) {
		t.Helper()
		t.Setenv("EXPECTED", expected)
		if code, ok := runTool(t.Context(), opts, "make", []string{"-j1"}); !ok || code != 0 {
			t.Fatalf("%+v: expected %s, got %d", opts, expected, code)
		}
	}
	t.Setenv("GUST_ROUTE", "auto")
	run(options{names: "off"}, "bypass")
	run(options{names: "gust-fixture"}, "bypass")
	run(options{local: true}, "bypass")
	if err := os.WriteFile(filepath.Join(bin, "filcc"), []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	run(options{bypass: true}, "bypass")
	run(options{names: "off"}, "local")
	run(options{local: true}, "local")
	run(options{names: "gust-fixture"}, "local")
	t.Setenv("GUST_ROUTE", "remote")
	run(options{names: "gust-fixture"}, "workers")
	if code := runCPP(t.Context(), options{names: "-invalid"}, "make", nil); code != 2 {
		t.Fatal("Fil-C route bypassed invalid worker settings", code)
	}
}

func TestFilCRejectsDriverOverrides(t *testing.T) {
	b := cppBuild{ctx: t.Context(), local: fleet.NewLocalSlots(1)}
	req := rustRequest{Dir: "/project", Compiler: "/tools/build/bin/filcc", Args: []string{"-c", "main.c"},
		Env: []string{"CCC_OVERRIDE_OPTIONS=custom"}}
	ran := false
	b.compile(req, func(context.Context) (store.Result, error) {
		ran = true
		return store.Result{}, nil
	}, nil)
	if !ran {
		t.Fatal("compiler override did not take local fallback")
	}
}
