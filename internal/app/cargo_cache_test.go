package app

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"gust/internal/fleet"
	"gust/internal/store"
)

func TestRustScanAndCompileLimits(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	b := rustBuild{Context: ctx, localSlots: fleet.NewLocalSlots(1), scanSlots: make(chan struct{}, 2)}
	if !b.acquire() {
		t.Fatal("initial scan did not start")
	}
	_, err := b.localSlots.Run(ctx, func(context.Context) (store.Result, error) {
		if !b.acquire() {
			t.Fatal("a local compilation consumed a scan slot")
		}
		if len(b.scanSlots) != 2 {
			t.Fatal("expected both scan slots occupied")
		}
		return store.Result{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if b.acquire() {
		t.Fatal("cancelled scan entered a full queue")
	}
}

func TestCargoCacheSelection(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("native Rust cache")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("TMPDIR", "/tmp")
	t.Setenv("GUST_CONFIG", filepath.Join(dir, "workers.json"))
	t.Setenv("GUST_CACHE_DIR", filepath.Join(dir, "cache"))
	t.Setenv("GUST_WORKERS", "off")
	t.Setenv("GUST_ROUTE", "auto")
	t.Setenv("GUST_RUST_LOCAL_JOBS", "2")
	t.Setenv("CARGO_HOME", dir)
	t.Setenv("PATH", dir)
	for _, name := range []string{"CARGO_INCREMENTAL", "RUSTC_WRAPPER", "RUSTC_WORKSPACE_WRAPPER", "CARGO_BUILD_RUSTC_WRAPPER", "CARGO_BUILD_RUSTC_WORKSPACE_WRAPPER"} {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
	for tool, body := range map[string]string{
		"rustc": "exit 0",
		"cargo": `test -S "${GUST_INTERNAL_RUST_SOCKET-}" && echo direct > route || echo native > route`,
	} {
		if err := os.WriteFile(tool, []byte("#!/bin/sh\n"+body+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	check := func(opts options, jobs, want string) {
		t.Helper()
		if status := runCargo(t.Context(), opts, []string{"build", "--jobs", jobs}); status != 0 {
			t.Fatalf("Cargo exited %d", status)
		}
		if got, err := os.ReadFile("route"); err != nil || string(got) != want+"\n" {
			t.Fatalf("route %q, want %q: %v", got, want, err)
		}
	}
	check(options{}, "1", "direct")
	check(options{}, "16", "direct")
	check(options{bypass: true}, "16", "native")
	check(options{local: true}, "16", "native")
	check(options{names: "gust-fixture"}, "1", "direct")
	if err := os.Symlink("rustc", "sccache"); err != nil {
		t.Fatal(err)
	}
	check(options{}, "16", "native")
	check(options{names: "gust-fixture"}, "2", "native")
	check(options{names: "gust-fixture"}, "16", "direct")
	t.Setenv("RUSTC_WRAPPER", "")
	check(options{names: "gust-fixture"}, "16", "native")
}

func TestCargoLocalReasons(t *testing.T) {
	for _, tc := range []struct {
		cfg  fleet.Config
		want string
	}{
		{fleet.Config{Route: "local"}, "local Rust cache miss"},
		{fleet.Config{Route: "local", Workers: []string{"gust-test"}}, "GUST_ROUTE=local"},
		{fleet.Config{Route: "auto"}, "automatic route selected the client"},
		{fleet.Config{Route: "remote"}, "remote worker unavailable"},
	} {
		if got := rustLocalReason(tc.cfg); got != tc.want {
			t.Fatalf("route %q reported %q, want %q", tc.cfg.Route, got, tc.want)
		}
	}
}

func TestCargoLocalReplay(t *testing.T) {
	rustc := os.Getenv("GUST_TEST_RUSTC")
	if rustc == "" || runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("set GUST_TEST_RUSTC to the native Linux x86-64 rustc")
	}
	cargo, err := exec.LookPath(filepath.Join(filepath.Dir(rustc), "cargo"))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.Symlink(cargo, filepath.Join(root, "cargo")); err != nil {
		t.Fatal(err)
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("Cargo.toml", "[package]\nname='leaf'\nversion='0.1.0'\nedition='2021'\n[lib]\npath='lib.rs'\n")
	write("lib.rs", "pub const VALUE: u64 = 1;")
	build := func(jobs, workers, want string) []byte {
		t.Helper()
		if err := os.RemoveAll(filepath.Join(root, "target")); err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), gustBinary(t), "--trace=json", "cargo", "build", "--release", "--offline", "-j", jobs)
		cmd.Dir = root
		cmd.Env = []string{"PATH=" + root, "HOME=" + root, "RUSTC=" + rustc,
			"GUST_WORKERS=" + workers, "GUST_RUST_LOCAL_JOBS=2", "GUST_RUST_SCAN_JOBS=1"}
		log, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("Cargo failed: %v\n%s", err, log)
		}
		var found bool
		for line := range bytes.Lines(log) {
			var e event
			if json.Unmarshal(line, &e) == nil && e.Command == "rustc" {
				if found || e.Name != "leaf" || e.Event != want || want == "local" && e.Reason != "local Rust cache miss" {
					t.Fatalf("expected only %s for leaf\n%s", want, log)
				}
				found = true
			}
		}
		data, err := os.ReadFile(filepath.Join(root, "target/release/libleaf.rlib"))
		if !found || err != nil || len(data) == 0 {
			t.Fatalf("missing trace or library: %v\n%s", err, log)
		}
		return data
	}
	first := build("1", "off", "local")
	if !bytes.Equal(first, build("16", "off", "hit")) || !bytes.Equal(first, build("2", "gust-unused", "hit")) {
		t.Fatal("cached library changed across job limits")
	}
	write("lib.rs", "pub const VALUE: u64 = 2;")
	if bytes.Equal(first, build("16", "off", "local")) {
		t.Fatal("source edit did not invalidate the library")
	}
}

func TestLocalCargoSkipsPrivateScans(t *testing.T) {
	b := rustBuild{Context: t.Context(), localSlots: fleet.NewLocalSlots(1), incremental: func(string) bool { return false }}
	for _, extra := range [][]string{{"-C", "incremental=/target/debug/incremental"}, {"--extern", "derive=/target/libderive.so"}} {
		args := []string{"--crate-name", "leaf", "src/lib.rs", "--crate-type", "lib", "--error-format=json",
			"--json=artifacts", "--emit=dep-info,link", "-C", "extra-filename=-abc", "--out-dir", "/target/debug/deps"}
		called := false
		b.compile(rustRequest{Args: append(args, extra...)}, func(context.Context) (store.Result, error) {
			called = true
			return store.Result{}, nil
		}, nil)
		if _, inspected := b.tools.Load(""); !called || inspected {
			t.Fatalf("wanted unmodified local execution for %v", extra)
		}
	}
}

func TestCargoReportsSccacheOverride(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"cargo":   `test "${CARGO_INCREMENTAL-}" = "$WANT"`,
		"sccache": `test "$1" = --version && echo "sccache $VERSION"`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for version, want := range map[string]string{"0.19.0": "0", "0.20.0": ""} {
		cmd := exec.CommandContext(t.Context(), gustBinary(t), "--trace=json", "cargo", "build")
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + dir, "HOME=" + dir, "GUST_WORKERS=off", "VERSION=" + version, "WANT=" + want}
		log, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("sccache %s: %v\n%s", version, err, log)
		}
		var e event
		if want == "" {
			if len(log) != 0 {
				t.Errorf("sccache %s: unexpected trace %s", version, log)
			}
		} else if json.Unmarshal(log, &e) != nil || e.Event != "wrapper" || e.Command != "cargo" || e.Name != "sccache" ||
			!e.IncrementalDisabled || e.Reason == "" {
			t.Errorf("sccache %s: the override is missing from the JSON trace: %s", version, log)
		}
	}
}
