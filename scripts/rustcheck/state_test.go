package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// TestCargoWorkerState edits a workspace while workers keep its incremental
// state, and lets plain Cargo follow the same edits in its own target directory.
func TestCargoWorkerState(t *testing.T) {
	if *workspaceGust == "" {
		t.Skip("pass -rust-gust to check incremental compilation on workers")
	}
	if *workspaceLTO {
		t.Skip("-rust-lto measures two release links")
	}
	c := &stateCheck{incrementalCheck: newIncrementalCheck(t, 2)}
	c.edit("base/Cargo.toml", incrementalFixture["base/Cargo.toml"]+"[features]\nextra=[]\n")
	source := func(answer int, more string) string {
		return strings.Replace(incrementalBase, "sides: 6", fmt.Sprintf("sides: %d", answer/7), 1) + more
	}

	// The first build is clean, so its results are stored. Workers keep the state.
	c.edit("base/src/lib.rs", source(42, ""))
	first := c.step("first build", nil, true)
	holders := c.state("first build", first, false, "", "base", "macros", "build_script_build", "app", "tool")
	before := c.objects(holders["base"])
	c.fresh("unchanged build", c.cargo(false, nil, "build"), first)

	// One line changes. Each worker continues from its own state.
	c.edit("base/src/lib.rs", source(14, ""))
	edited := c.step("edit", nil, true)
	c.continued("edit", edited, holders, "base", "app", "tool")
	c.runs("14 1,2")
	kept, compiled := 0, 0
	for name, id := range c.objects(holders["base"]) {
		if before[name] == id {
			kept++ // rustc hard-links what it reuses.
		} else {
			compiled++
		}
	}
	if kept == 0 || compiled == 0 || kept < compiled {
		t.Fatalf("rustc reused %d objects of the edited crate and compiled %d", kept, compiled)
	}
	t.Logf("edit: rustc reused %d objects of base and compiled %d", kept, compiled)
	c.accepts(holders["base"])
	if *workspaceLive {
		return
	}

	// An output that came from state is not stored anywhere.
	c.clean()
	again := c.cargo(false, nil, "build")
	c.continued("same source again", dependants(again), holders, "base", "app", "tool")

	c.edit("base/src/lib.rs", source(42, ""))
	undone := c.step("undone edit", nil, false)
	c.placed("undone edit", undone, "hit", "", "base", "app", "tool")
	c.runs("42 1,2")

	c.edit("base/src/lib.rs", source(42, "pub fn broken() -> u32 { missing() }\n"))
	broken := c.cargo(false, nil, "build")
	c.swap()
	want := c.cargo(true, nil, "build")
	c.swap()
	if broken.code != 101 || want.code != 101 || !slices.Equal(c.problems(broken), c.problems(want)) {
		t.Fatalf("error: status %d and %q, plain Cargo %d and %q", broken.code, c.problems(broken), want.code, c.problems(want))
	}
	c.edit("base/src/lib.rs", source(21, "#[cfg(feature = \"extra\")]\npub fn extra() {}\n"))
	c.continued("fix", c.step("fix", nil, true), holders, "base", "app", "tool")
	c.runs("21 1,2")

	feature := c.step("changed feature", nil, true, "--features", "base/extra")
	c.state("changed feature", feature, false, "", "base", "app", "tool")
	target := c.step("explicit target", nil, true, "--target", "x86_64-unknown-linux-gnu")
	c.state("explicit target", target, false, "", "base", "app", "tool")
	c.step("first variant again", nil, true)

	// Losing the worker costs one full compilation elsewhere.
	c.script("bin/sortie-partial", "#!/bin/sh\ntest \"$2\" != \"$FIXTURE_LOST\" || exit 75\nexec sortie \"$@\"\n")
	partial := []string{"GUST_WORKERS=gust-1,gust-2", "GUST_SORTIE=" + filepath.Join(c.root, "bin", "sortie-partial")}
	lost := holders["base"]
	c.edit("base/src/lib.rs", source(28, ""))
	moved := c.step("lost worker", append(slices.Clone(partial), "FIXTURE_LOST="+lost), true)
	e := c.event(moved, "base")
	if e.Event != "remote" || e.Worker == lost || e.Reused || !strings.Contains(e.Reason, lost) {
		t.Fatalf("lost worker: %+v\n%s", e, moved.stderr)
	}
	c.edit("base/src/lib.rs", source(35, ""))
	next := c.step("edit after the lost worker", nil, true)
	c.continued("edit after the lost worker", only(next, "base"), map[string]string{"base": e.Worker}, "base")

	// So does a busy one.
	// The other one can still have older state, which is just as good.
	release := c.occupy(e.Worker)
	c.edit("base/src/lib.rs", source(49, ""))
	busy := c.step("busy worker", nil, true)
	release()
	if b := c.event(busy, "base"); b.Event != "remote" || b.Worker == e.Worker {
		t.Fatalf("busy worker: %+v\n%s", b, busy.stderr)
	}

	// Another client compiles in full and does not get the other's output.
	c.clean()
	other := []string{"GUST_CACHE_DIR=" + filepath.Join(c.root, "other-cache")}
	second := c.cargo(false, other, "build")
	if b := c.event(second, "base"); b.Event != "remote" || b.Cached || b.Reused {
		t.Fatalf("another client: %+v\n%s", b, second.stderr)
	}
	clients := c.clients()
	if len(clients) != 2 {
		t.Fatalf("workers keep state for clients %v", clients)
	}
	for _, id := range clients {
		if strings.Contains(id, "gust") || len(id) != 64 {
			t.Errorf("client number %q", id)
		}
	}

	clear := exec.CommandContext(t.Context(), c.gust, "workers", "clear")
	clear.Env, clear.Dir = c.env, c.root
	if out, err := clear.CombinedOutput(); err != nil || strings.Contains(string(out), "could not") {
		t.Fatalf("gust workers clear: %v\n%s", err, out)
	}
	if left := c.clients(); len(left) != 1 {
		t.Fatalf("after clearing one client, workers keep state for %v", left)
	}
	c.noState()
}

type stateCheck struct{ *incrementalCheck }

// swap exchanges Gust's target directory with the one plain Cargo uses. Both
// builds then see the same paths and their own earlier results.
func (c *stateCheck) swap() {
	c.Helper()
	plain, spare := c.target+"-plain", c.target+"-spare"
	for _, move := range [][2]string{{c.target, spare}, {plain, c.target}, {spare, plain}} {
		if err := os.Rename(move[0], move[1]); err != nil && !os.IsNotExist(err) {
			c.Fatal(err)
		}
	}
}

// step builds with Gust and with plain Cargo and compares them. same says
// whether both started from equal state, so that the outputs must be equal.
func (c *stateCheck) step(phase string, settings []string, same bool, args ...string) cargoResult {
	c.Helper()
	args = append([]string{"build"}, args...)
	got := c.cargo(false, settings, args...)
	c.swap()
	want := c.cargo(true, nil, args...)
	c.swap()
	if !same {
		got, want := got, want
		got.files, want.files = map[string]string{"": ""}, map[string]string{"": ""}
		c.equal(phase, got, want)
		return got
	}
	c.equal(phase, got, want)
	return got
}

func (c *stateCheck) event(r cargoResult, name string) workspaceEvent {
	c.Helper()
	i := slices.IndexFunc(r.events, func(e workspaceEvent) bool {
		return e.Name == name && (e.Event == "remote" || e.Event == "local" || e.Event == "hit")
	})
	if i < 0 {
		c.Fatalf("no event for %s\n%s", name, r.stderr)
	}
	return r.events[i]
}

// state checks that workers compiled the named crates and keep their state. It
// returns the worker of each crate.
func (c *stateCheck) state(phase string, r cargoResult, reused bool, reason string, names ...string) map[string]string {
	c.Helper()
	workers := map[string]string{}
	for _, e := range r.events {
		if e.Event != "remote" || e.Cached || e.Reused != reused || e.Bytes == 0 || e.Reason != reason {
			c.Fatalf("%s: %s %s, reused %t, %d bytes (%s)\n%s", phase, e.Event, e.Name, e.Reused, e.Bytes, e.Reason, r.stderr)
		}
		workers[e.Name] = e.Worker
	}
	got := slices.DeleteFunc(slices.Clone(names), func(name string) bool { return workers[name] != "" })
	if len(got) != 0 || len(workers) != len(names) {
		c.Fatalf("%s: compiled %v, want %v\n%s", phase, workers, names, r.stderr)
	}
	return workers
}

func (c *stateCheck) continued(phase string, r cargoResult, holders map[string]string, names ...string) {
	c.Helper()
	for name, worker := range c.state(phase, r, true, "", names...) {
		if worker != holders[name] {
			c.Fatalf("%s: %s compiled on %s, its state is on %s", phase, name, worker, holders[name])
		}
	}
}

func only(r cargoResult, names ...string) cargoResult {
	r.events = slices.DeleteFunc(slices.Clone(r.events), func(e workspaceEvent) bool { return !slices.Contains(names, e.Name) })
	return r
}

// dependants leaves out the crates whose clean results are stored.
func dependants(r cargoResult) cargoResult { return only(r, "base", "app", "tool") }

func (c *stateCheck) script(name, text string) {
	c.Helper()
	if err := os.WriteFile(filepath.Join(c.root, name), []byte(text), 0700); err != nil {
		c.Fatal(err)
	}
}

func (c *stateCheck) worker(name string) string {
	return filepath.Join(c.root, "homes", name, ".cache", "gust", "worker")
}

// session finds rustc's only finished session for base on a worker.
func (c *stateCheck) session(worker string) string {
	c.Helper()
	found, err := filepath.Glob(filepath.Join(c.worker(worker), "rust-state", "*", "*", "incremental", "base-*", "s-*", "dep-graph.bin"))
	if err != nil || len(found) != 1 {
		c.Fatalf("expected one state of base on %s: %v %v", worker, found, err)
	}
	return filepath.Dir(found[0])
}

// objects identifies each compiled object in base's state by its inode.
func (c *stateCheck) objects(worker string) map[string]uint64 {
	c.Helper()
	if *workspaceLive {
		return map[string]uint64{"reused": 0}
	}
	paths, err := filepath.Glob(filepath.Join(c.session(worker), "*.o"))
	if err != nil || len(paths) == 0 {
		c.Fatal("no objects in the state", err)
	}
	ids := map[string]uint64{}
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			c.Fatal(err)
		}
		ids[filepath.Base(path)] = info.Sys().(*syscall.Stat_t).Ino
	}
	return ids
}

// accepts lets rustc itself confirm that it loads the kept state. With this
// option it fails if it has to start over.
func (c *stateCheck) accepts(worker string) {
	c.Helper()
	if *workspaceLive {
		return
	}
	dir := filepath.Join(c.root, "accept")
	defer os.RemoveAll(dir)
	if err := os.CopyFS(filepath.Join(dir, "incremental"), os.DirFS(filepath.Dir(filepath.Dir(c.session(worker))))); err != nil {
		c.Fatal(err)
	}
	args := c.verbose("base")
	for i, arg := range args {
		if strings.HasPrefix(arg, "incremental=") {
			args[i] = "incremental=" + filepath.Join(dir, "incremental")
		}
		if i > 0 && args[i-1] == "--out-dir" {
			args[i] = dir
		}
	}
	for state, want := range map[string]int{"loaded": 0, "not-loaded": 1} {
		cmd := exec.CommandContext(c.Context(), c.rustc, append(slices.Clone(args), "-Zassert-incr-state="+state)...)
		cmd.Dir, cmd.Env = filepath.Join(c.root, "project"), append(slices.Clone(c.env), "RUSTC_BOOTSTRAP=1")
		out, err := cmd.CombinedOutput()
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != want {
			c.Fatalf("rustc with the state expected to be %s: %v\n%s", state, err, out)
		}
	}
}

// verbose asks plain Cargo for the compiler arguments of a crate.
func (c *stateCheck) verbose(name string) []string {
	c.Helper()
	log := filepath.Join(c.root, "rustc-args")
	c.script("bin/record-rustc", "#!/bin/sh\ncase \" $* \" in *' --crate-name "+name+" '*) for a in \"$@\"; do printf '%s\\n' \"$a\"; done > "+log+";; esac\nexec \"$@\"\n")
	aside := c.target + "-args"
	if err := os.Rename(c.target, aside); err != nil {
		c.Fatal(err)
	}
	c.cargo(true, []string{"RUSTC_WRAPPER=" + filepath.Join(c.root, "bin", "record-rustc")}, "build")
	c.clean()
	if err := os.Rename(aside, c.target); err != nil {
		c.Fatal(err)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		c.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")[1:]
}

// occupy takes every compiler slot of a worker, as another client's jobs would.
func (c *stateCheck) occupy(worker string) (release func()) {
	c.Helper()
	var held []*os.File
	for i := range runtime.NumCPU() {
		f, err := os.OpenFile(filepath.Join(c.worker(worker), "locks", fmt.Sprintf("compile-%d", i)), os.O_CREATE|os.O_RDWR, 0600)
		if err == nil {
			err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		}
		if err != nil {
			c.Fatal(err)
		}
		held = append(held, f)
	}
	return func() {
		for _, f := range held {
			f.Close()
		}
	}
}

// clients lists the owners of state across all workers.
func (c *stateCheck) clients() []string {
	c.Helper()
	dirs, err := filepath.Glob(filepath.Join(c.root, "homes", "*", ".cache", "gust", "worker", "rust-state", "*"))
	if err != nil {
		c.Fatal(err)
	}
	var names []string
	for _, dir := range dirs {
		names = append(names, filepath.Base(dir))
	}
	slices.Sort(names)
	return slices.Compact(names)
}
