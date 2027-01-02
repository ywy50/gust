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
// TestStateReusedByRustc in internal/rustcompile shows that rustc reuses it.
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
	c.fresh("unchanged build", c.cargo(false, nil, "build"), first)

	// One line changes. Each worker continues from its own state.
	c.edit("base/src/lib.rs", source(14, ""))
	edited := c.step("edit", nil, true)
	c.continued("edit", edited, holders, "base", "app", "tool")
	c.runs("14 1,2")
	if *workspaceLive {
		c.clear() // The machines outlive this test.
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

	c.edit("base/src/lib.rs", source(42, "pub fn broken() -> u32 { \"text\" }\n"))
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
	c.state("explicit target", target, false, "", "base", "build_script_build", "app", "tool")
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

	c.clear()
	if left := c.clients(); len(left) != 1 {
		t.Fatalf("after clearing one client, workers keep state for %v", left)
	}
	c.noState()
}

type stateCheck struct{ *incrementalCheck }

// clear deletes this client's state from the workers.
func (c *stateCheck) clear() {
	c.Helper()
	cmd := exec.CommandContext(c.Context(), c.gust, "workers", "clear")
	cmd.Env, cmd.Dir = c.env, c.root
	if out, err := cmd.CombinedOutput(); err != nil || strings.Contains(string(out), "could not") {
		c.Fatalf("gust workers clear: %v\n%s", err, out)
	}
}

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
