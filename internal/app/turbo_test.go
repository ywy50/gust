package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"gust/internal/cppcompile"
	"gust/internal/fleet"
	"gust/internal/store"
	"gust/internal/traditional"
)

func TestTurboRouting(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("native GCC coordinator requires Linux x86-64")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	for key, value := range map[string]string{
		"HOME": dir, "PATH": dir, "TMPDIR": "/tmp", "GUST_WORKERS": "off",
		"GUST_CACHE_DIR": filepath.Join(dir, "cache"), "GUST_CONFIG": filepath.Join(dir, "workers.json"),
		"GUST_INTERNAL_DEPTH": "", "GUST_CPP_SCAN_JOBS": "1", "GUST_INTERNAL_CPP_SOCKET": "",
		"CCACHE_PREFIX": "", "CCACHE_PREFIX_CPP": "", "DISTCC_HOSTS": "", "GUST_DISTCC": "",
	} {
		t.Setenv(key, value)
	}
	try := func(want int, o options, args ...string) {
		t.Helper()
		if got, ok := runTool(t.Context(), o, "turbo", args); !ok || got != want {
			t.Fatalf("turbo %v returned %d, want %d", args, got, want)
		}
	}
	try(127, options{}, "--version")
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nset -eu\n"+body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write("turbo", `test -z "${GUST_INTERNAL_CPP_SOCKET-}${GUST_INTERNAL_TRAD_DIR-}"
if [ "$PATH" = "$HOME" ]; then exit 14; fi
test "$2" = 'task name'
test "$3" = --concurrency=1
case "$(command -v gcc)" in */gust-cc-*/gcc) exit 17;; esac
exit 18`)
	args := []string{"run", "task name", "--concurrency=1"}
	try(14, options{}, args...) // no compiler
	write("gcc", "exit 88")
	write("make", `test "$PATH" = "$HOME"`)
	if got, ok := runTool(t.Context(), options{}, "make", nil); !ok || got != 0 {
		t.Fatal("a workerless Make build must keep the existing wrapper route")
	}
	try(17, options{}, args...)
	try(17, options{local: true}, "build", "task name", "--concurrency=1")
	try(14, options{bypass: true}, args...)
	t.Setenv("DISTCC_HOSTS", "configured")
	try(14, options{}, args...)
	t.Setenv("DISTCC_HOSTS", "")
	t.Setenv("GUST_WORKERS", "-invalid")
	try(2, options{}, args...)
	try(17, options{local: true}, args...)
	for _, action := range []string{"--version", "ls", "watch", "login", "prune"} {
		try(14, options{}, action)
	}
	t.Setenv("GUST_INTERNAL_DEPTH", "40")
	try(126, options{}, args...)
	t.Setenv("TMPDIR", filepath.Join(dir, "absent"))
	if code := turboCommand(t.Context(), options{}, args, traditional.Options{CPPLauncher: "/tool", CPPSocket: "/socket"}); code != 14 {
		t.Fatalf("failed alias setup changed status to %d", code)
	}
}

func TestTurboLocalDecision(t *testing.T) {
	cache, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		workers []string
		reason  string
	}{
		{nil, "local compiler cache"},
		{[]string{"gust-offline"}, "GUST_ROUTE=local"},
	} {
		b := cppBuild{ctx: t.Context(), config: fleet.Config{Route: "local", Workers: tc.workers}, cache: cache, local: fleet.NewLocalSlots(1)}
		tool := cppTool{Tool: &cppcompile.Tool{}}
		tool.pool = fleet.NewCPP(b.ctx, b.config, cache, tool.Bundle, b.local, &b.links)
		var got event
		_, err := b.produce(&tool, cppcompile.Invocation{}, cppcompile.Action{}, nil, time.Now(),
			func(e event) { got = e }, func(context.Context) (*compilerReply, error) { return nil, nil })
		tool.pool.Close()
		if err != nil || got.Event != "local" || got.Reason != tc.reason {
			t.Fatalf("incorrect local decision: %+v %v", got, err)
		}
	}
}
