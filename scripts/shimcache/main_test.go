package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"gust/internal/store"
	"gust/internal/zig"
)

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
}

func TestDirectCompilerOnly(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("PATH", dir)
	write(t, "zig", "#!/bin/sh\n: > called\n")
	if err := build(t.Context(), nil); err == nil {
		t.Fatal("accepted a launcher")
	}
	if _, err := os.Stat("called"); !os.IsNotExist(err) {
		t.Fatal("ran a launcher")
	}
	t.Chdir(t.TempDir())
	write(t, ".zig-cache", "unavailable")
	if err := build(t.Context(), nil); err == nil {
		t.Fatal("accepted a blocked cache")
	}
}

func TestShimCache(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" || os.Getenv("GUST_TEST_ZIG") == "" {
		t.Skip("requires a native Zig 0.17.1 development build")
	}
	if out, err := exec.Command("zig", "version").Output(); err != nil || strings.TrimSpace(string(out)) != "0.17.1" {
		t.Skip("not running Zig 0.17.1")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	for _, key := range []string{"CPATH", "C_INCLUDE_PATH", "CPLUS_INCLUDE_PATH", "LIBRARY_PATH", "HOMEBREW_PREFIX", "ZIG_LIBC", "NIX_CFLAGS_COMPILE", "NIX_CFLAGS_LINK", "NIX_LDFLAGS"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	args := []string{"build-exe", "shim.zig", "-Osmall", "-fno-compiler-rt", "-fsingle-threaded", "-fstrip", "-target", "x86_64-linux-musl", "-mcpu", "baseline", "-femit-bin=shim-bin"}
	ctx := t.Context()
	run := func() []byte {
		t.Helper()
		if err := build(ctx, args); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile("shim-bin")
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	if err := build(ctx, args); err == nil {
		t.Fatal("missing source accepted")
	}
	write(t, "shim.zig", `pub export fn _start() u8 { return @import("value.zig").x; }`)
	write(t, "value.zig", "pub const x = 41;")
	if err := build(ctx, args[:len(args)-1]); err == nil {
		t.Fatal("missing destination accepted")
	}
	plain := append([]string(nil), args...)
	plain[len(plain)-1] = "-femit-bin=plain"
	if out, err := exec.Command("zig", plain...).CombinedOutput(); err != nil {
		t.Fatalf("plain Zig: %v %s", err, out)
	}
	want, err := os.ReadFile("plain")
	if err != nil || !bytes.Equal(want, run()) {
		t.Fatalf("first build differs from plain Zig: %v", err)
	}
	const root = ".zig-cache/gust-shim"
	s := &store.Store{Dir: root}
	if err := publish(zig.Plan{Dir: dir, Action: zig.Action{Files: []store.File{{Path: "missing"}}}}, s, store.Result{}); err == nil {
		t.Fatal("mid-compile input removal accepted")
	}
	records, err := filepath.Glob(root + "/actions/*/*")
	if err != nil || len(records) != 1 {
		t.Fatalf("expected one action: %v %v", records, err)
	}
	before, err := os.Stat(records[0])
	if err != nil {
		t.Fatal(err)
	}
	write(t, "shim-bin", "corrupt")
	if !bytes.Equal(run(), want) {
		t.Fatal("failed to restore modified output")
	}
	if after, err := os.Stat(records[0]); err != nil || !os.SameFile(before, after) {
		t.Fatal("cache hit republished the action")
	}
	write(t, records[0], "corrupt")
	if !bytes.Equal(run(), want) {
		t.Fatal("accepted a corrupt action")
	}
	write(t, "value.zig", "pub const x = 42;")
	if bytes.Equal(run(), want) {
		t.Fatal("ignored imported file change")
	}
	write(t, "value.zig", "pub const x = false;")
	if err := build(ctx, args); err == nil {
		t.Fatal("invalid Zig succeeded")
	}
	write(t, "value.zig", "pub const x = 43;")
	if err := os.Mkdir("blocked", 0700); err != nil {
		t.Fatal(err)
	}
	args[len(args)-1] = "-femit-bin=blocked"
	if err := build(ctx, args); err == nil {
		t.Fatal("replaced a directory")
	}
	if err := os.Remove(root + "/tmp"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/proc", root+"/tmp"); err != nil {
		t.Fatal(err)
	}
	if err := build(ctx, args); err == nil {
		t.Fatal("missing scratch space accepted")
	}
	if err := os.RemoveAll(root + "/support"); err != nil {
		t.Fatal(err)
	}
	write(t, root+"/support", "blocked")
	if err := build(ctx, args); err == nil {
		t.Fatal("missing toolchain verification accepted")
	}
}

func TestCacheDirectoryFailure(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux only")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := build(context.Background(), nil); err == nil {
		t.Fatal("removed directory accepted")
	}
}
