package rustcompile

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gust/internal/store"
)

func stateStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func takeState(t *testing.T, s *store.Store, client string, a Action) *State {
	t.Helper()
	st, err := TakeState(s, client, a)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	return st
}

func keepState(t *testing.T, s *store.Store, client string, a Action, text string) {
	t.Helper()
	st := takeState(t, s, client, a)
	if err := os.WriteFile(filepath.Join(st.Dir, "graph"), []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	if err := st.Keep(); err != nil || st.Bytes < int64(len(text)) {
		t.Fatalf("kept %d bytes: %v", st.Bytes, err)
	}
}

func contents(st *State) string {
	data, _ := os.ReadFile(filepath.Join(st.Dir, "graph"))
	return string(data)
}

// Only the source may change between two compilations that share state.
func TestStateKey(t *testing.T) {
	a := Action{ToolID: "tool", Dir: "/work/one", Args: leafArgs(), Files: []store.File{{Path: "a"}}}
	edited := a
	edited.Files = []store.File{{Path: "b"}}
	if a.StateKey() != edited.StateKey() {
		t.Error("an edit lost the state")
	}
	with := func(change func(*Action)) Action { b := a; b.Args = slices.Clone(a.Args); change(&b); return b }
	for name, b := range map[string]Action{
		"compiler":         with(func(b *Action) { b.ToolID = "other" }),
		"project":          with(func(b *Action) { b.Dir = "/work/two" }),
		"target directory": with(func(b *Action) { b.Args[slices.Index(b.Args, "/target/deps")] = "/other/deps" }),
		"target":           with(func(b *Action) { b.Args = append(b.Args, "--target", Host) }),
		"feature":          with(func(b *Action) { b.Args = append(b.Args, "--cfg", `feature="x"`) }),
		"option":           with(func(b *Action) { b.Args = append(b.Args, "-C", "opt-level=1") }),
		"dependency":       with(func(b *Action) { b.Args = append(b.Args, "--extern", "dep=/target/deps/libdep-2.rlib") }),
	} {
		if a.StateKey() == b.StateKey() {
			t.Errorf("another %s shares the state", name)
		}
	}
}

func TestStateOwnership(t *testing.T) {
	s, a := stateStore(t), Action{ToolID: "tool", Args: leafArgs()}
	one, two := store.Sum([]byte("one")), store.Sum([]byte("two"))
	if HasKept(s, one, a) || takeState(t, s, one, a).Reused {
		t.Fatal("state appeared from nowhere")
	}
	keepState(t, s, one, a, "first")
	if takeState(t, s, two, a).Reused {
		t.Fatal("another client got the state")
	}
	first, second := takeState(t, s, one, a), takeState(t, s, one, a)
	if !first.Reused || contents(first) != "first" || second.Reused || contents(second) != "" || HasKept(s, one, a) {
		t.Fatal("two jobs shared one state")
	}
	// Both finish. The later state replaces the earlier one.
	for _, st := range []*State{first, second} {
		if err := os.WriteFile(filepath.Join(st.Dir, "graph"), []byte(filepath.Base(st.own)), 0600); err != nil {
			t.Fatal(err)
		}
		if err := st.Keep(); err != nil {
			t.Fatal(err)
		}
	}
	last := takeState(t, s, one, a)
	if contents(last) != filepath.Base(second.own) {
		t.Fatal("an older state replaced a newer one")
	}
	last.Close() // A job that fails or is cancelled.
	if HasKept(s, one, a) || takeState(t, s, one, a).Reused {
		t.Fatal("state survived a job that did not keep it")
	}
	for _, client := range []string{"", "..", "one"} {
		if _, err := TakeState(s, client, a); err == nil {
			t.Errorf("accepted the owner %q", client)
		}
		if err := ForgetStates(s, client); err == nil {
			t.Errorf("forgot the states of %q", client)
		}
	}
	keepState(t, s, one, a, "1")
	keepState(t, s, two, a, "2")
	if err := ForgetStates(s, one); err != nil || HasKept(s, one, a) || !HasKept(s, two, a) {
		t.Fatal("clearing one client's state", err)
	}
}

func TestStateAfterRestart(t *testing.T) {
	s, a, client := stateStore(t), Action{Args: leafArgs()}, store.Sum(nil)
	path := filepath.Join(stateRoot(s), client, a.StateKey(), "state.json")
	for name, record := range map[string]string{"other boot": `{"Boot":"earlier"}`, "damaged": `{`, "missing": ""} {
		keepState(t, s, client, a, "old")
		err := os.WriteFile(path, []byte(record), 0600)
		if record == "" {
			err = os.Remove(path)
		}
		if err != nil {
			t.Fatal(err)
		}
		st := takeState(t, s, client, a)
		if st.Reused || contents(st) != "" || st.Reason == "" {
			t.Errorf("%s: reused %t, %q", name, st.Reused, st.Reason)
		}
		st.Close()
	}
}

func TestStateLimits(t *testing.T) {
	s, client, now := stateStore(t), store.Sum(nil), time.Now()
	crate := func(n int) Action { return Action{Args: []string{strings.Repeat("x", n)}} }
	age := func(n int, d time.Duration) {
		t.Helper()
		if err := os.Chtimes(filepath.Join(stateRoot(s), client, crate(n).StateKey()), now, now.Add(-d)); err != nil {
			t.Fatal(err)
		}
	}
	for n := range stateCount + 3 {
		keepState(t, s, client, crate(n), "x")
		age(n, time.Duration(n)*time.Second)
	}
	age(1, StateAge+time.Hour)
	running, abandoned := takeState(t, s, client, Action{}), takeState(t, s, client, Action{})
	if err := os.Chtimes(abandoned.own, now, now.Add(-stateAbandoned-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := SweepStates(s, now); err != nil {
		t.Fatal(err)
	}
	for n := range stateCount + 3 {
		// Crate 1 is too old and sorts last, so one more of the others fits.
		if want := n != 1 && n <= stateCount; HasKept(s, client, crate(n)) != want {
			t.Errorf("crate %d kept: %t, want %t", n, !want, want)
		}
	}
	for st, want := range map[*State]bool{running: true, abandoned: false} {
		if _, err := os.Stat(st.own); (err == nil) != want {
			t.Errorf("a job's directory exists: %t, want %t", err == nil, want)
		}
	}
	// A state larger than the limit goes, and a smaller older one stays.
	path := filepath.Join(stateRoot(s), client, crate(0).StateKey(), "state.json")
	if err := os.WriteFile(path, []byte(`{"Bytes":1000000000000000}`), 0600); err != nil {
		t.Fatal(err)
	}
	age(0, 0)
	if err := SweepStates(s, now); err != nil || HasKept(s, client, crate(0)) || !HasKept(s, client, crate(2)) {
		t.Error("disk limit", err)
	}
}

// A damaged directory has no size, so it must not escape the limits.
func TestSweepDropsDamagedStates(t *testing.T) {
	s, client := stateStore(t), store.Sum(nil)
	good := Action{Args: []string{"good"}}
	keepState(t, s, client, good, "x")
	dir := filepath.Join(stateRoot(s), client)
	var damaged []string
	for _, name := range []string{"empty record", "broken record", "no record", "record is a directory"} {
		a := Action{Args: []string{name}}
		keepState(t, s, client, a, "x")
		path := filepath.Join(dir, a.StateKey())
		record := filepath.Join(path, "state.json")
		err := os.Remove(record)
		switch {
		case err != nil:
		case name == "empty record":
			err = os.WriteFile(record, nil, 0600)
		case name == "broken record":
			err = os.WriteFile(record, []byte("{"), 0600)
		case name == "record is a directory":
			err = os.Mkdir(record, 0700)
		}
		if err != nil {
			t.Fatal(err)
		}
		damaged = append(damaged, path)
	}
	// Files that nobody put there must not stop the others from being checked.
	for _, path := range []string{filepath.Join(stateRoot(s), "0-stray"), filepath.Join(dir, "0-stray")} {
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	_ = SweepStates(s, time.Now())
	for _, path := range damaged {
		if _, err := os.Lstat(path); err == nil {
			t.Errorf("damaged state survived: %s", path)
		}
	}
	if !HasKept(s, client, good) {
		t.Error("intact state was deleted")
	}
}
