package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"gust/internal/store"
	"gust/internal/zig"
)

// settle waits until Gust trusts the times of files that were just written.
func settle() { time.Sleep(store.Settled + 100*time.Millisecond) }

func TestNearestRank(t *testing.T) {
	values := []int64{3_000_000, 4_000_000, 2_000_000, 1_000_000}
	original := slices.Clone(values)
	if pct(values, 50) != 2 || pct(values, 95) != 4 || !slices.Equal(values, original) {
		t.Fatal("wrong percentile or raw sample order changed")
	}
}

// This deliberately returns the right digest under the wrong metadata key.
// A benchmark must fail before it reports timings for an unverified walk.
func TestRejectDifferentWalk(t *testing.T) {
	dir := t.TempDir()
	tool := zig.Tool{Exe: filepath.Join(dir, "compiler"), Lib: filepath.Join(dir, "lib")}
	if err := os.Mkdir(tool.Lib, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tool.Exe, []byte("compiler"), 0700); err != nil {
		t.Fatal(err)
	}
	settle()
	id, err := tool.Fingerprint(dir)
	if err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(dir, "wrong-key")
	if err := os.WriteFile(bad, []byte("#!/bin/sh\nprintf '1 "+id+"\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	_, err = measure(t.Context(), tool, dir, []variant{{Name: "omitted inputs", bin: bad}}, 1, 1)
	if err == nil || !strings.Contains(err.Error(), "metadata coverage differs") {
		t.Fatalf("unexpected result %v", err)
	}
}

func TestParity(t *testing.T) {
	compiler := os.Getenv("GUST_TEST_ZIG")
	if compiler == "" || runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("requires GUST_TEST_ZIG and Linux x86-64")
	}
	ver, err := exec.CommandContext(t.Context(), compiler, "version").Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(ver)) != "0.17.1" {
		t.Skip("benchmark uses Zig 0.17.1")
	}
	dir := t.TempDir()
	probe := filepath.Join(dir, "probe")
	cmd := exec.CommandContext(t.Context(), compiler, "build-exe", "fingerprint.zig", "-femit-bin="+probe)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	write := func(rel, data string) {
		t.Helper()
		path := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("compiler", "fake executable")
	write("lib/std.zig", "module")
	write("lib/std/file with spaces.zig", "body")
	write("lib/std/libc/x", "nested")
	write("lib/libc/x", "excluded")
	write("lib/empty", "")
	tool := zig.Tool{Exe: filepath.Join(dir, "compiler"), Lib: filepath.Join(dir, "lib")}
	check := func() string {
		t.Helper()
		settle()
		id, err := measure(t.Context(), tool, t.TempDir(), []variant{{Name: "Zig", bin: probe}}, 1, 1)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	before := check()
	write("lib/libc/x", "ignored")
	if id := check(); id != before {
		t.Fatal("excluded top-level tree changed fingerprint")
	}
	write("lib/std/libc/x", "edited")
	if id := check(); id == before {
		t.Fatal("nested tree omitted")
	}
}
