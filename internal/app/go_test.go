package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"gust/internal/fleet"
	"gust/internal/gocompile"
	"gust/internal/store"
)

func TestRecursiveToolLaunchers(t *testing.T) {
	t.Setenv("GUST_INTERNAL_DEPTH", "40")
	for _, name := range []string{"go", "hare", "c3c", "nix", "emerge", "dotnet", "msbuild", "turbo", "swift", "xcodebuild", "gradle", "mvn", "sbt", "bazel", "buck2"} {
		if code, handled := runTool(t.Context(), options{}, name, []string{"version"}); !handled || code != 126 {
			t.Fatalf("recursive %s launcher: %d %v", name, code, handled)
		}
	}
}

func TestGoOptions(t *testing.T) {
	for flags, want := range map[string]bool{
		"build trimpath": false, "build -trimpath ./...": true, "-trimpath --trimpath=false": false, "-trimpath -x": false,
		"-n -trimpath": false, "-trimpath -C=/other": false, "-toolexec=custom -trimpath": false, "-trimpath -gcflags=-N": false,
		"-asmflags -x -trimpath": false, "'-trimpath=true'": true, "-overlay=map -trimpath": false,
	} {
		if goFlags(strings.Fields(flags)) != want {
			t.Errorf("flags %q want %v", flags, want)
		}
	}
}

func TestGoDriverFallback(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("GUST_CONFIG", dir+"/workers")
	t.Setenv("GUST_ROUTE", "remote")
	t.Setenv("GUST_CACHE_DIR", dir+"/cache")
	t.Setenv("GUST_VIA", "")
	t.Setenv("GUST_PROVIDER", "sortie")
	t.Setenv("BUILD_PATH_PREFIX_MAP", "")
	t.Setenv("SOURCE_DATE_EPOCH", "1")
	t.Setenv("GUST_WORKERS", "gust-unit")
	driver := filepath.Join(dir, "go")
	run := func(want int, args ...string) {
		t.Helper()
		if got := runGo(t.Context(), options{}, args); got != want {
			t.Fatalf("go %v: got %d want %d", args, got, want)
		}
	}
	run(127, "help")
	if err := os.WriteFile(driver, []byte("#!/bin/sh\nif [ \"$1\" = env ]; then echo '{}'; exit 0; fi\ncase \"$2\" in -toolexec=*) exit 66;; esac\nexit 7\n"), 0700); err != nil {
		t.Fatal(err)
	}
	run(7, "version")
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("Go cache and workers need Linux x86-64")
	}
	t.Setenv("GUST_WORKERS", "-wrong")
	run(2, "build")
	t.Setenv("GUST_WORKERS", "off")
	run(7, "build")
	t.Setenv("GUST_WORKERS", "gust-unit")
	run(7, "build")
	for _, name := range []string{"GOCOMPILEDEBUG", "GOCLOBBERDEADHASH", "GOSSAFUNC", "GOSSADIR", "GSHS_LOGFILE", "DEBUG_TRACE_INLHEUR", "GODEBUG"} {
		t.Setenv(name, "1")
		run(7, "build", "-trimpath")
		t.Setenv(name, "")
	}
	t.Setenv("SOURCE_DATE_EPOCH", "-1")
	run(7, "build", "-trimpath")
	t.Setenv("SOURCE_DATE_EPOCH", "1")
	t.Setenv("GUST_CACHE_DIR", "")
	t.Setenv("XDG_CACHE_HOME", "relative")
	t.Setenv("HOME", "")
	run(7, "build", "-trimpath")
	t.Setenv("GUST_CACHE_DIR", driver)
	run(7, "build", "-trimpath")
	t.Setenv("GUST_CACHE_DIR", dir+"/cache")
	t.Setenv("TMPDIR", driver)
	run(7, "build", "-trimpath")
	long := filepath.Join(dir, strings.Repeat("x", 108))
	if err := os.Mkdir(long, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", long)
	run(7, "build", "-trimpath")
}

func TestGoLocalCallback(t *testing.T) {
	b := goBuild{ctx: t.Context(), slots: fleet.NewLocalSlots(1), client: &build{}}
	calls := 0
	local := func(context.Context) (store.Result, error) { calls++; return store.Result{}, nil }
	b.start = func() (*gocompile.Tools, error) { return nil, errors.New("tool unavailable") }
	if b.compile(rustRequest{Compiler: "compile"}, local, nil) != nil {
		t.Fatal("unavailable tools reported a remote compile")
	}
	b.start = func() (*gocompile.Tools, error) { return &gocompile.Tools{}, nil }
	if b.compile(rustRequest{Compiler: "asm"}, local, nil) != nil {
		t.Fatal("unplanned asm reported a remote compile")
	}
	if calls != 2 {
		t.Fatalf("fallback count %d", calls)
	}
}

type goReply struct {
	respond func() fleet.Done
}

func (p goReply) Close() {}
func (p goReply) DoGo(_ *gocompile.Tools, _ *gocompile.Plan, _ func(context.Context) (store.Result, error), _ func(string, error)) (fleet.Done, error) {
	return p.respond(), nil
}

func TestGoRechecksBeforePublication(t *testing.T) {
	dir := t.TempDir()
	work := t.TempDir()
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(dir+"/source.go", "package value")
	write(work+"/importcfg", "")
	conf := gocompile.Settings{GOOS: "linux", GOARCH: "amd64", GOAMD64: "v1", GOTOOLDIR: "/tools", GOVERSION: "go1.27.5"}
	req := rustRequest{Compiler: "/tools/compile", Args: []string{"-trimpath", dir + "=>value;" + work + "=>", "-o", work + "/out.a", "-p", "value", "-goversion", conf.GOVERSION, "-complete", "-nolocalimports", "-pack", "-importcfg", work + "/importcfg", dir + "/source.go"}}
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b := goBuild{ctx: t.Context(), client: &build{}, slots: fleet.NewLocalSlots(1), settings: conf, store: s, start: func() (*gocompile.Tools, error) { return &gocompile.Tools{}, nil }}
	var calls int
	local := func(context.Context) (store.Result, error) { calls++; return store.Result{}, nil }
	for _, mutate := range []bool{true, false} {
		b.pool = goReply{func() fleet.Done {
			if mutate {
				write(dir+"/source.go", "package changed")
			}
			reply := fleet.Done{Worker: "gust-test"}
			reply.Result.Files = []store.File{{Path: "artifact", Hash: store.Sum([]byte("missing")), Size: 7}}
			return reply
		}}
		if b.compile(req, local, nil) != nil {
			t.Fatal("accepted changed input or missing result")
		}
	}
	if calls != 2 {
		t.Fatalf("expected both local retries, got %d", calls)
	}
}
