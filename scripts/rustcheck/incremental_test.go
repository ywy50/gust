package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"gust/internal/store"
	"gust/scripts/internal/zigcheck"
)

const incrementalManifest = `[workspace]
resolver='2'
members=['app','base','macros']
`

const incrementalBase = `
pub mod shapes {
    #[derive(Debug, Clone, PartialEq)]
    pub struct Shape { pub sides: u32, pub label: String }
    pub fn area(s: &Shape) -> u32 { s.sides * s.label.len() as u32 }
}
pub mod words {
    pub fn join<T: std::fmt::Display>(items: &[T]) -> String {
        items.iter().map(|i| i.to_string()).collect::<Vec<_>>().join(",")
    }
}
fn unused_helper() {}
pub fn answer() -> u32 { shapes::area(&shapes::Shape { sides: 6, label: "1234567".into() }) }
`

const incrementalTest = `
#[test]
fn program() {
    let out = std::process::Command::new(env!("CARGO_BIN_EXE_tool")).output().unwrap();
    assert!(String::from_utf8(out.stdout).unwrap().starts_with(&app::total().to_string()));
}
`

var incrementalFixture = map[string]string{
	"Cargo.toml":         incrementalManifest,
	"base/Cargo.toml":    "[package]\nname='base'\nversion='0.1.0'\nedition='2021'\n",
	"base/src/lib.rs":    incrementalBase,
	"macros/Cargo.toml":  "[package]\nname='macros'\nversion='0.1.0'\nedition='2021'\n[lib]\nproc-macro=true\n",
	"macros/src/lib.rs":  "#[proc_macro]\npub fn one(_: proc_macro::TokenStream) -> proc_macro::TokenStream { \"1u32\".parse().unwrap() }\n",
	"app/Cargo.toml":     "[package]\nname='app'\nversion='0.1.0'\nedition='2021'\n[dependencies]\nbase={path='../base'}\nmacros={path='../macros'}\n[[bin]]\nname='tool'\npath='src/main.rs'\n[[test]]\nname='plain'\nharness=false\n",
	"app/build.rs":       "fn main() {\n    println!(\"cargo:rerun-if-changed=build.rs\");\n    println!(\"cargo:rustc-env=APP_BONUS=0\");\n}\n",
	"app/src/lib.rs":     "pub fn total() -> u32 { base::answer() * macros::one!() + env!(\"APP_BONUS\").parse::<u32>().unwrap() }\n#[cfg(test)]\nmod tests { #[test] fn total() { assert!(super::total() > 0) } }\n",
	"app/src/main.rs":    "fn main() { println!(\"{} {}\", app::total(), base::words::join(&[1, 2])); }\n#[test]\nfn joins() { assert_eq!(base::words::join(&[1, 2]), \"1,2\") }\n",
	"app/tests/it.rs":    incrementalTest,
	"app/tests/plain.rs": "fn main() { assert!(app::total() > 0); println!(\"plain harness ran\") }\n",
}

// With incremental compilation rustc names the objects in a library after a
// random number, so even two plain Cargo builds differ in these seven letters.
var invocationID = regexp.MustCompile(`\.[0-9a-z]{7}\.rcgu\.o`)

// incrementalCheck compares Gust with plain Cargo in one target directory, so
// that paths inside the outputs are equal.
type incrementalCheck struct {
	*testing.T
	workerCheck
	target string
	env    []string
}

type cargoResult struct {
	code     int
	messages []string
	stderr   string
	events   []workspaceEvent
	files    map[string]string
}

func (c *incrementalCheck) cargo(plain bool, settings []string, args ...string) cargoResult {
	c.Helper()
	exe, env := c.workerCheck.cargo, append(slices.Clone(c.env), settings...)
	args = append([]string{args[0], "--workspace", "--offline", "--message-format=json", "-j", "4"}, args[1:]...)
	if !plain {
		exe, args = c.gust, append([]string{"--trace=json", "cargo"}, args...)
	}
	cmd := exec.CommandContext(c.Context(), exe, args...)
	cmd.Dir, cmd.Env = filepath.Join(c.root, "project"), env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if cmd.ProcessState == nil {
		c.Fatal(err)
	}
	r := cargoResult{code: cmd.ProcessState.ExitCode(), stderr: stderr.String(), files: map[string]string{}}
	for line := range strings.Lines(stdout.String()) {
		r.messages = append(r.messages, line)
	}
	slices.Sort(r.messages)
	for line := range bytes.Lines(stderr.Bytes()) {
		var e workspaceEvent
		if json.Unmarshal(line, &e) == nil && e.Command == "rustc" {
			r.events = append(r.events, e)
		}
	}
	err = filepath.WalkDir(c.target, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			if err == nil && (d.Name() == "incremental" || d.Name() == ".fingerprint") {
				return filepath.SkipDir
			}
			return err
		}
		name, err := filepath.Rel(c.target, path)
		if err != nil {
			return err
		}
		// Cargo records the selected compiler wrapper here.
		if name == ".rustc_info.json" {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if strings.HasSuffix(name, ".rlib") {
			data = invocationID.ReplaceAll(data, []byte(".INVOKED.rcgu.o"))
		}
		r.files[name] = fmt.Sprint(store.Sum(data), info.Mode())
		return nil
	})
	if err != nil {
		c.Fatalf("read outputs: %v\n%s", err, r.stderr)
	}
	return r
}

func (c *incrementalCheck) clean() {
	c.Helper()
	if err := os.RemoveAll(c.target); err != nil {
		c.Fatal(err)
	}
}

func (c *incrementalCheck) edit(name, text string) {
	c.Helper()
	if err := c.write(name, text); err != nil {
		c.Fatal(err)
	}
}

func (c *incrementalCheck) equal(phase string, got, want cargoResult) {
	c.Helper()
	if got.code != want.code {
		c.Fatalf("%s: exit status %d, plain Cargo %d\n%s", phase, got.code, want.code, got.stderr)
	}
	if !slices.Equal(got.messages, want.messages) {
		c.Fatalf("%s: Cargo messages differ\n%q\nplain Cargo\n%q", phase, got.messages, want.messages)
	}
	var differ []string
	for name := range maps.Keys(want.files) {
		if got.files[name] != want.files[name] {
			differ = append(differ, name)
		}
	}
	for name := range maps.Keys(got.files) {
		if _, ok := want.files[name]; !ok {
			differ = append(differ, name+" (only with Gust)")
		}
	}
	slices.Sort(differ)
	if len(differ) != 0 || len(want.files) == 0 {
		c.Fatalf("%s: %d of %d outputs differ from plain Cargo\n  %s\n%s", phase, len(differ), len(want.files), strings.Join(differ, "\n  "), got.stderr)
	}
}

// newIncrementalCheck prepares the fixture, with simulated workers unless the
// run is live.
func newIncrementalCheck(t *testing.T, workers int) *incrementalCheck {
	t.Helper()
	if *workspaceGust == "" {
		t.Skip("pass -rust-gust to compare development builds with plain Cargo")
	}
	if *workspaceLTO {
		t.Skip("-rust-lto measures two release links")
	}
	rustc := os.Getenv("GUST_TEST_RUSTC")
	if rustc == "" {
		rustc = "/usr/bin/rustc"
	}
	gust, err := filepath.Abs(*workspaceGust)
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.MkdirTemp("", "gust-rust-") // A test name in the path would exceed the limit for sockets.
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	if err := zigcheck.Setup(root, "/usr/bin/false"); err != nil {
		t.Fatal(err)
	}
	cfg, err := zigcheck.Configuration(*workspaceLive, "")
	if err != nil {
		t.Fatal(err)
	}
	if !*workspaceLive {
		cfg.Workers = cfg.Workers[:workers]
	}
	env, err := zigcheck.Environment(root, "/usr/bin/false", "", "cache", cfg, *workspaceLive, false)
	if err != nil {
		t.Fatal(err)
	}
	c := &incrementalCheck{T: t, target: filepath.Join(root, "target"), workerCheck: workerCheck{
		ctx: t.Context(), root: root, rustc: rustc, cargo: filepath.Join(filepath.Dir(rustc), "cargo"), gust: gust}}
	c.env = append(env, "RUSTC="+rustc, "CARGO_HOME="+filepath.Join(root, "cargo"), "CARGO_TARGET_DIR="+c.target,
		"GUST_RUST_LOCAL_JOBS=2", "TMPDIR="+root, "GUST_RUST_HERMETIC_PACKAGES=app")
	for name, text := range incrementalFixture {
		c.edit(name, text)
	}
	return c
}

func TestCargoIncremental(t *testing.T) {
	c := newIncrementalCheck(t, 1)
	root := c.root
	all := []string{"base", "macros", "build_script_build", "app", "tool"}
	tests := append(slices.Clone(all), "it", "plain")
	auto := []string{"GUST_ROUTE=auto"}
	base := func(answer int) string {
		return strings.Replace(incrementalBase, "sides: 6", fmt.Sprintf("sides: %d", answer/7), 1)
	}

	// Two clean plain builds show what rustc itself reproduces.
	plain := c.reference(nil, "build", "--all-targets")
	c.equal("plain Cargo repeated", c.reference(nil, "build", "--all-targets"), plain)
	first := c.cargo(false, nil, "build", "--all-targets")
	c.equal("distributed development build", first, plain)
	c.placed("distributed development build", first, "remote", "", tests...)
	c.fresh("second build", c.cargo(false, nil, "build", "--all-targets"), first)
	c.clean()
	replay := c.cargo(false, nil, "build", "--all-targets")
	c.equal("clean build from the cache", replay, plain)
	c.placed("clean build from the cache", replay, "hit", "", tests...)
	c.tests(tests)
	if *workspaceLive {
		return // The other phases need a worker this test can stop and inspect.
	}

	// An editor's cargo check leaves state that a build cannot use.
	c.clean()
	if check := c.cargo(true, nil, "check"); check.code != 0 {
		t.Fatal(check.stderr)
	}
	c.placed("build after cargo check", c.cargo(false, nil, "build"), "hit", "", "base", "macros", "app", "tool")
	c.clean()
	c.cargo(false, nil, "build")

	// No crate has state yet. An idle client compiles the edited crate and its
	// dependants in full, and keeps their state.
	c.edit("base/src/lib.rs", base(14))
	edited := c.cargo(false, auto, "build")
	// The reference build is clean, so only it compiles the dependencies.
	rebuilt := edited
	rebuilt.messages = nil
	for _, m := range edited.messages {
		rebuilt.messages = append(rebuilt.messages, strings.Replace(m, `"fresh":true`, `"fresh":false`, 1))
	}
	slices.Sort(rebuilt.messages)
	c.equal("first edit", rebuilt, c.reference(nil, "build"))
	c.placed("first edit", edited, "local", "automatic route selected the client", "base", "app", "tool")
	c.runs("14 1,2")
	c.fresh("build after the first edit", c.cargo(false, auto, "build"), edited)

	// State keeps a crate on the client even when workers are preferred.
	for _, answer := range []int{21, 14} {
		c.edit("base/src/lib.rs", base(answer))
		c.placed("edit with state", c.cargo(false, nil, "build"), "local", "local incremental state", "base", "app", "tool")
		c.runs(fmt.Sprint(answer, " 1,2"))
	}
	c.edit("base/src/lib.rs", "pub fn answer() -> u32 { missing() }\n")
	for _, phase := range []string{"error with state", "error on a worker"} {
		broken := c.cargo(false, nil, "build")
		want := c.reference(nil, "build")
		if broken.code != 101 || want.code != 101 || !slices.Equal(c.problems(broken), c.problems(want)) {
			t.Fatalf("%s: status %d and %q, plain Cargo %d and %q", phase, broken.code, c.problems(broken), want.code, c.problems(want))
		}
		c.clean()
	}

	c.edit("base/src/lib.rs", base(28))
	down := []string{"GUST_WORKERS=gust-outage", "GUST_SORTIE=" + filepath.Join(root, "bin", "sortie-down")}
	want := c.reference(nil, "build")
	lost := c.cargo(false, down, "build")
	c.equal("lost worker", lost, want)
	c.placed("lost worker", lost, "hit", "", "macros", "build_script_build")
	c.placed("lost worker", lost, "local", "*", "base", "app", "tool")
	c.clean()
	recorded := c.cargo(false, down, "build")
	c.equal("library recorded on the client", recorded, want)
	c.placed("library recorded on the client", recorded, "hit", "", "base")

	profile := func(name, value string) string {
		return incrementalManifest + "[profile." + name + "]\nincremental=" + value + "\n"
	}
	const explicit = "explicit incremental setting"
	for _, tc := range []struct {
		name            string
		env, args       []string
		manifest        string
		config          string
		place, reason   string
		state, untraced bool
	}{
		{name: "CARGO_INCREMENTAL=1", env: []string{"CARGO_INCREMENTAL=1"}, place: "local", reason: explicit, state: true},
		{name: "CARGO_INCREMENTAL=0", env: []string{"CARGO_INCREMENTAL=0"}},
		{name: "CARGO_BUILD_INCREMENTAL=true", env: []string{"CARGO_BUILD_INCREMENTAL=true"}, place: "local", reason: explicit, state: true},
		{name: "CARGO_BUILD_INCREMENTAL=false", env: []string{"CARGO_BUILD_INCREMENTAL=false"}},
		{name: "CARGO_PROFILE_DEV_INCREMENTAL=true", env: []string{"CARGO_PROFILE_DEV_INCREMENTAL=true"}, place: "local", reason: explicit, state: true},
		{name: "CARGO_PROFILE_DEV_INCREMENTAL=false", env: []string{"CARGO_PROFILE_DEV_INCREMENTAL=false"}},
		{name: "build.incremental=true", config: "[build]\nincremental=true\n", place: "local", reason: explicit, state: true},
		{name: "build.incremental=false", config: "[build]\nincremental=false\n"},
		{name: "profile.dev.incremental=true", manifest: profile("dev", "true"), place: "local", reason: explicit, state: true},
		{name: "profile.dev.incremental=false", manifest: profile("dev", "false")},
		{name: "--config true", args: []string{"--config", "profile.dev.incremental=true"}, state: true, untraced: true},
		{name: "--config false", args: []string{"--config", "profile.dev.incremental=false"}, untraced: true},
		{name: "release with profile.dev true", args: []string{"--release"}, manifest: profile("dev", "true")},
		{name: "release with profile.release true", args: []string{"--release"}, manifest: profile("release", "true"), place: "local", reason: explicit, state: true},
		{name: "dev with profile.release true", manifest: profile("release", "true"), place: "distributed"},
	} {
		c.edit("Cargo.toml", cmp.Or(tc.manifest, incrementalManifest))
		c.edit(".cargo/config.toml", tc.config)
		args := append([]string{"build"}, tc.args...)
		want := c.reference(tc.env, args...)
		c.clean()
		got := c.cargo(false, tc.env, args...)
		c.equal(tc.name, got, want)
		switch {
		case tc.untraced:
			c.placed(tc.name, got, "", "")
		case tc.place == "local":
			c.placed(tc.name, got, "local", tc.reason, all...)
		default:
			c.placed(tc.name, got, "distributed", "", all...)
		}
		sessions, err := filepath.Glob(filepath.Join(c.target, "*", "incremental", "base-*", "s-*"))
		if err != nil || (len(sessions) != 0) != tc.state {
			t.Fatalf("%s: incremental state %v, want %t", tc.name, sessions, tc.state)
		}
		c.runs("28 1,2")
	}
	c.edit("Cargo.toml", incrementalManifest)
	c.edit(".cargo/config.toml", "")

	c.interrupted()
	c.noState()
}

// reference runs a clean plain build at the same path and then puts Gust's
// target directory back.
func (c *incrementalCheck) reference(settings []string, args ...string) cargoResult {
	c.Helper()
	aside := c.target + "-aside"
	if err := os.Rename(c.target, aside); err != nil && !os.IsNotExist(err) {
		c.Fatal(err)
	}
	r := c.cargo(true, settings, args...)
	c.clean()
	if err := os.Rename(aside, c.target); err != nil && !os.IsNotExist(err) {
		c.Fatal(err)
	}
	return r
}

// tests builds every kind of test program with the linker options of a hardened
// project, then runs them. Gust may compile a test on a worker but never runs
// one there or remembers its outcome.
func (c *incrementalCheck) tests(names []string) {
	c.Helper()
	flags := []string{"RUSTFLAGS=-C link-arg=-Wl,-z,relro,-z,now -C link-arg=-Wl,-z,noexecstack"}
	want := c.reference(flags, "test", "--no-run")
	c.clean()
	built := c.cargo(false, flags, "test", "--no-run")
	c.equal("hardened tests", built, want)
	c.placed("hardened tests", built, "remote", "", names...)
	// base, macros, app and tool each compile a second time for their unit tests.
	if len(built.events) != len(names)+4 {
		c.Fatalf("expected a compilation for each test program\n%s", built.stderr)
	}
	for range 2 {
		ran := c.cargo(false, flags, "test")
		output := strings.Join(ran.messages, "")
		for _, line := range []string{"test tests::total ... ok\n", "test joins ... ok\n", "test program ... ok\n", "plain harness ran\n"} {
			if ran.code != 0 || len(ran.events) != 0 || strings.Count(output, line) != 1 {
				c.Fatalf("running the tests: status %d, missing %q or compiled again\n%s\n%s", ran.code, line, output, ran.stderr)
			}
		}
	}
	c.edit("app/tests/it.rs", "#[test]\nfn program() { panic!(\"expected failure\") }\n")
	if failed := c.cargo(false, flags, "test"); failed.code != 101 || !strings.Contains(strings.Join(failed.messages, ""), "expected failure") {
		c.Fatalf("a failing test ended with status %d\n%s", failed.code, failed.stderr)
	}
	c.edit("app/tests/it.rs", incrementalTest)
	want = c.reference(nil, "check", "--tests")
	c.clean()
	checked := c.cargo(false, nil, "check", "--tests")
	c.equal("checked tests", checked, want)
	for _, e := range checked.events {
		if e.Event != "remote" && e.Event != "hit" && e.Reason != dynamicTest {
			c.Fatalf("checking %s: %s (%s)", e.Name, e.Event, e.Reason)
		}
	}
}

// A procedural macro's own tests link Rust's shared standard library.
const dynamicTest = "dynamic Rust program linking"

// placed checks where the named crates compiled, and that no other did.
func (c *incrementalCheck) placed(phase string, r cargoResult, place, reason string, names ...string) {
	c.Helper()
	if phase == "lost worker" || phase == "library recorded on the client" {
		r.events = slices.DeleteFunc(slices.Clone(r.events), func(e workspaceEvent) bool { return !slices.Contains(names, e.Name) })
	}
	var got []string
	for _, e := range r.events {
		if e.Event == "unavailable" || e.Reason == dynamicTest {
			continue
		}
		got = append(got, e.Name)
		if place == "distributed" && e.Event != "hit" && e.Event != "remote" || place != "distributed" && e.Event != place ||
			reason != "*" && e.Reason != reason || e.Event == "remote" && (e.Cached || e.WireReceived == 0) {
			c.Fatalf("%s: %s %s (%s), want %s (%s)\n%s", phase, e.Event, e.Name, e.Reason, place, reason, r.stderr)
		}
	}
	slices.Sort(got)
	got = slices.Compact(got) // Release builds compile a macro for two profiles.
	want := slices.Sorted(slices.Values(names))
	if !slices.Equal(got, want) {
		c.Fatalf("%s: compiled %v, want %v\n%s", phase, got, want, r.stderr)
	}
}

func (c *incrementalCheck) fresh(phase string, r, before cargoResult) {
	c.Helper()
	if r.code != 0 || len(r.events) != 0 || strings.Contains(r.stderr, "Compiling") || !maps.Equal(r.files, before.files) {
		c.Fatalf("%s compiled or changed something\n%s", phase, r.stderr)
	}
}

func (c *incrementalCheck) runs(want string) {
	c.Helper()
	programs, err := filepath.Glob(filepath.Join(c.target, "*", "tool"))
	if err != nil || len(programs) != 1 {
		c.Fatal("expected one program", programs, err)
	}
	if out, err := exec.CommandContext(c.Context(), programs[0]).Output(); err != nil || string(out) != want+"\n" {
		c.Fatalf("program printed %q, want %q: %v", out, want, err)
	}
}

// problems returns Cargo's diagnostics. Which independent crates finish before
// an error stops the build depends on timing.
func (c *incrementalCheck) problems(r cargoResult) []string {
	return slices.DeleteFunc(slices.Clone(r.messages), func(m string) bool { return !strings.Contains(m, `"reason":"compiler-message"`) })
}

// interrupted stops a build while a worker compiles a constant that never ends.
func (c *incrementalCheck) interrupted() {
	c.Helper()
	c.edit("base/src/lib.rs", "#![allow(long_running_const_eval)]\n"+incrementalBase+
		"pub const FOREVER: u64 = { let mut i = 0u64; while i != 1 { i = i.wrapping_add(2); } i };\n")
	c.clean()
	// Gust kills its connection on SIGTERM. As with SSH, the worker itself keeps
	// running and sees the end of its input.
	connection := filepath.Join(c.root, "bin", "sortie-connection")
	if err := os.WriteFile(connection, []byte("#!/bin/sh\ncat | sortie \"$@\"\n"), 0700); err != nil {
		c.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(c.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.gust, "cargo", "build", "--offline", "-p", "base")
	cmd.Dir, cmd.Env = filepath.Join(c.root, "project"), append(slices.Clone(c.env), "GUST_SORTIE="+connection)
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Start(); err != nil {
		c.Fatal(err)
	}
	worker := filepath.Join(c.root, "homes", "*", ".cache", "gust", "worker")
	jobs, states := filepath.Join(worker, "tmp", "rust-job-*"), filepath.Join(worker, "rust-state", "*", "busy-*")
	wait := func(what, pattern string, present bool) {
		c.Helper()
		for {
			found, err := filepath.Glob(pattern)
			if err != nil {
				c.Fatal(err)
			}
			if (len(found) != 0) == present {
				return
			}
			select {
			case <-ctx.Done():
				_ = cmd.Process.Kill()
				c.Fatalf("%s: found %v\n%s", what, found, &output)
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	wait("no compiler started on the worker", filepath.Join(states, "incremental", "base-*", "s-*-working"), true)
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		c.Fatal(err)
	}
	if err := cmd.Wait(); err == nil {
		c.Fatal("an interrupted build succeeded")
	}
	wait("the interrupted worker kept its job directory", jobs, false)
	wait("the interrupted worker kept unfinished state", states, false)
}

// noState looks for rustc's state files everywhere except in the directory where
// a worker keeps them.
func (c *incrementalCheck) noState() {
	c.Helper()
	for _, dir := range []string{"cache", "homes"} {
		files := 0
		err := filepath.WalkDir(filepath.Join(c.root, dir), func(path string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() && d.Name() == "rust-state" && dir == "homes" {
				return filepath.SkipDir
			}
			if err != nil || !d.Type().IsRegular() {
				return err
			}
			files++
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			defer f.Close()
			start := make([]byte, 4)
			if n, _ := f.Read(start); string(start[:n]) == "RSIC" {
				return fmt.Errorf("incremental state kept in %s", path)
			}
			return nil
		})
		if err != nil || files == 0 {
			c.Fatalf("%s: %d files, %v", dir, files, err)
		}
	}
}
