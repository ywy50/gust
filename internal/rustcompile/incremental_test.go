package rustcompile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"gust/internal/store"
)

func TestIncrementalDirectory(t *testing.T) {
	for dir, want := range map[string]bool{
		"/target/incremental": true, "/target/deps/incremental": false, "/elsewhere/incremental": false,
		"/target/other": false, "target/incremental": false, "": false, "/": false,
	} {
		for _, args := range [][]string{{"-C", "incremental=" + dir}, {"-C=incremental=" + dir}} {
			if p, err := Parse(append(leafArgs(), args...)); (err == nil && p.Incremental()) != want {
				t.Errorf("%v: accepted %t, want %t: %v", args, err == nil, want, err)
			}
		}
	}
	twice := append(leafArgs(), "-C", "incremental=/target/incremental", "-C", "incremental=/target/incremental")
	if _, err := Parse(twice); err == nil {
		t.Error("a second incremental option from the user's flags was accepted")
	}
	if got := withoutIncremental(twice); !slices.Equal(got, leafArgs()) {
		t.Errorf("scan arguments %v", got)
	}
}

// Before this option reached workers, an incremental request was stored
// without it, and those outputs differ from Cargo's.
func TestIncrementalKeys(t *testing.T) {
	key := func(args []string) string { return Action{Args: args}.Key() }
	incremental := append(leafArgs(), "-C", "incremental=/target/incremental")
	data, err := json.Marshal(Action{Args: withoutIncremental(incremental)})
	if err != nil {
		t.Fatal(err)
	}
	before := store.Sum(append([]byte("gust-rust-v6\x00"), data...))
	if key(incremental) == before {
		t.Error("an incremental request restores an entry made without the option")
	}
	if key(leafArgs()) != before {
		t.Error("nonincremental entries lost their key")
	}
}

func TestIncrementalState(t *testing.T) {
	tool := Tool{version: "1.0.0 (test)"}
	header := "RSIC\x00\x00\x0c1.0.0 (test)graph"
	for _, tc := range []struct {
		name, path, data string
		want             bool
	}{
		{"missing directory", "", "", false},
		{"finished session", "leaf-1a/s-x-y-z/dep-graph.bin", header, true},
		{"unfinished session", "leaf-1a/s-x-y-working/dep-graph.bin", header, false},
		{"session without a graph", "leaf-1a/s-x-y-z/query-cache.bin", header, false},
		{"lock file only", "leaf-1a/s-x-y.lock", "", false},
		{"other crate", "leafy-1a/s-x-y-z/dep-graph.bin", header, false},
		{"other compiler", "leaf-1a/s-x-y-z/dep-graph.bin", "RSIC\x00\x00\x0c0.9.0 (test)graph", false},
		{"other compiler with a longer version", "leaf-1a/s-x-y-z/dep-graph.bin", "RSIC\x00\x00\x0f1.0.0 (test) newgraph", false},
		{"unknown format", "leaf-1a/s-x-y-z/dep-graph.bin", "RSIC\x01\x00\x0c0.9.0 (test)graph", true},
		{"unknown magic number", "leaf-1a/s-x-y-z/dep-graph.bin", "RSID\x00\x00\x0c0.9.0 (test)graph", true},
		{"cut short in the format", "leaf-1a/s-x-y-z/dep-graph.bin", "RSIC\x00", true},
		{"cut short in the version", "leaf-1a/s-x-y-z/dep-graph.bin", "RSIC\x00\x00\x0c0.9", true},
		{"empty graph", "leaf-1a/s-x-y-z/dep-graph.bin", "", true},
		{"unreadable graph", "leaf-1a/s-x-y-z/dep-graph.bin/file", "", true},
		{"unreadable directory", "leaf-1a", "", true},
	} {
		dir := filepath.Join(t.TempDir(), "incremental")
		if tc.path != "" {
			path := filepath.Join(dir, tc.path)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(tc.data), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if got := (Invocation{Name: "leaf", incremental: dir}).HasState(tool); got != tc.want {
			t.Errorf("%s: state %t, want %t", tc.name, got, tc.want)
		}
	}
}

func TestTemporaryFilesOfAStoppedCompiler(t *testing.T) {
	for base, rmeta := range map[string]bool{"out": false, "deps": true} {
		dir := filepath.Join(t.TempDir(), base)
		p := Invocation{Name: "leaf", suffix: "-abc", OutDir: dir}
		if err := os.MkdirAll(filepath.Join(dir, "rmetaAb3dEf"), 0700); err != nil {
			t.Fatal(err)
		}
		own := "leaf-abc.leaf.1a2b-cgu.0.rcgu.o"
		keep := []string{"libleaf-abc.rlib", "leaf-abc.d", "leaf-abcd.leaf.1a2b-cgu.0.rcgu.o", "other-abc.other.1a2b-cgu.0.rcgu.o"}
		for _, name := range append([]string{own}, keep...) {
			if err := os.WriteFile(filepath.Join(dir, name), nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
		p.RemoveTemporary()
		exists := func(name string) bool { _, err := os.Lstat(filepath.Join(dir, name)); return err == nil }
		if exists(own) || exists("rmetaAb3dEf") != rmeta {
			t.Errorf("%s: kept the object %t and the folder %t", base, exists(own), exists("rmetaAb3dEf"))
		}
		for _, name := range keep {
			if !exists(name) {
				t.Errorf("%s: deleted %s", base, name)
			}
		}
	}
}
