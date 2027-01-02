package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"gust/internal/cppcompile"
	"gust/internal/fleet"
	"gust/internal/store"
)

func TestGCCIgnoresOldPCHEntry(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("GCC workers require Linux amd64")
	}
	dir := t.TempDir()
	cache, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b := cppBuild{ctx: t.Context(), config: fleet.Config{Route: "local"}, cache: cache,
		local: fleet.NewLocalSlots(1), scans: make(chan struct{}, 1)}
	req := rustRequest{Dir: dir, Compiler: "/usr/bin/gcc", Args: []string{"-c", "read.c"}, Env: []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}}
	tool, err := b.tool(req.Compiler, "c")
	if err != nil {
		t.Skip("unsupported GCC installation:", err)
	}
	defer tool.pool.Close()
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("val.h", "int value;\n")
	write("read.c", "#include \"val.h\"\n")
	p, err := cppcompile.Parse(dir, req.Args)
	if err != nil {
		t.Fatal(err)
	}
	a, unchanged, err := b.planner.Plan(t.Context(), tool.Tool, dir, req.Args, []string{"LC_ALL=C"}, p)
	if err != nil {
		t.Fatal(err)
	}
	// v3 keyed the text and PCH identically. Seed an otherwise valid result.
	data, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	legacy := store.Sum(append([]byte("gust-cpp-gcc-v3\x00"), data...))
	write("read.o", "legacy")
	if err := b.remember(p, legacy, unchanged, compilerReply{}); err != nil {
		t.Fatal(err)
	}
	records, local := 0, 0
	compile := func() *compilerReply {
		return b.compile(req, func(context.Context) (store.Result, error) {
			local++
			return store.Result{}, nil
		}, func(context.Context) (*compilerReply, error) {
			records++
			write("read.o", "text")
			return &compilerReply{}, nil
		})
	}
	if compile() != nil || compile() == nil || records != 1 || local != 0 {
		t.Fatal("expected a fresh text compile followed by a cache hit")
	}
	write("val.h.gch", "invalid PCH")
	if compile() != nil || local != 1 || records != 1 {
		t.Fatal("PCH candidate must bypass both cache lookup and recording")
	}
}

func TestCPPDriverTrace(t *testing.T) {
	dir := t.TempDir()
	log, err := os.CreateTemp(dir, "trace")
	if err != nil {
		t.Fatal(err)
	}
	prev := os.Stderr
	os.Stderr = log
	defer func() { os.Stderr = prev; log.Close() }()
	b := cppBuild{ctx: t.Context(), local: fleet.NewLocalSlots(1), opts: options{json: true}}
	runs := 0
	local := func(context.Context) (store.Result, error) {
		runs++
		return store.Result{}, nil
	}
	req := rustRequest{Dir: dir, Compiler: "/usr/bin/clang++", Args: []string{"-c", "unit.cc"}, Env: []string{"CCC_OVERRIDE_OPTIONS=+-O3"}}
	b.compile(req, local, nil)
	req.Compiler = filepath.Join(dir, "custom")
	b.compile(req, local, nil)
	if runs != 2 {
		t.Fatal("unexpected local runs", runs)
	}
	tool, err := b.tool("/usr/bin/clang++", "c++")
	if err == nil {
		defer tool.pool.Close()
		tool.pool.Unavailable("gust-fixture", errors.New("offline"))
	}
	if _, err := log.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	events := json.NewDecoder(log)
	check := func(name, command, reason string) {
		t.Helper()
		var e event
		if err := events.Decode(&e); err != nil || e.Event != name || e.Command != command || !strings.Contains(e.Reason, reason) {
			t.Fatal("incorrect compiler event", e, err)
		}
	}
	check("local", "clang", "CCC_OVERRIDE_OPTIONS")
	check("local", "gcc", "system compiler")
	if tool != nil {
		check("unavailable", "clang", "offline")
	}
}
