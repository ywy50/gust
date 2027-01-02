package rustcompile

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gust/internal/store"
)

// TestStateReusedByRustc compiles in the worker's sandbox and lets rustc report
// what it reused. rustc has assertions for its own tests. It fails if the state
// was not loaded, or if an object was reused or compiled against expectation.
func TestStateReusedByRustc(t *testing.T) {
	rustc := os.Getenv("GUST_TEST_RUSTC")
	if rustc == "" {
		t.Skip("set GUST_TEST_RUSTC to the native Linux x86-64 rustc")
	}
	if _, err := os.Stat("/usr/bin/bwrap"); err != nil {
		t.Skip("needs Bubblewrap")
	}
	root := t.TempDir()
	tool, err := Inspect(t.Context(), rustc)
	if err != nil {
		t.Fatal(err)
	}
	s := stateStore(t)
	put := func(files []store.File) {
		t.Helper()
		for _, f := range files {
			if err := s.Import(f, "/"+f.Path); err != nil {
				t.Fatal(err)
			}
		}
	}
	put(tool.Files)
	tool.Staged = filepath.Join(root, "toolchain")
	if err := s.Stage(tool.Files, tool.Staged); err != nil {
		t.Fatal(err)
	}
	project, out := filepath.Join(root, "project"), filepath.Join(root, "target", "debug", "deps")
	for _, dir := range []string{project, out} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	args := []string{"--crate-name", "leaf", "--edition=2021", "lib.rs", "--crate-type", "lib", "--error-format=json",
		"--json=artifacts", "--emit=dep-info,metadata,link", "-C", "metadata=abc", "-C", "extra-filename=-abc",
		"--out-dir", out, "-C", "incremental=" + filepath.Join(root, "target", "debug", "incremental")}
	source := func(two string, expectations ...string) string {
		text := "#![allow(internal_features)]\n#![feature(rustc_attrs)]\n" + strings.Join(expectations, "\n")
		for name, line := range map[string]string{"one": "one {}", "two": two} {
			text += "\npub mod " + name + " { #[inline(never)] pub fn f(x: u64) -> u64 { println!(\"" + line + "\", x); x.wrapping_mul(3) } }"
		}
		return text
	}
	expect := func(module, kind string) string {
		return `#![rustc_expected_cgu_reuse(module="leaf-` + module + `", cfg="unix", kind="` + kind + `")]`
	}
	compile := func(text, state string) (bool, error) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(project, "lib.rs"), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		p, err := Parse(args)
		if err != nil {
			t.Fatal(err)
		}
		env := []string{"CARGO_MANIFEST_DIR=" + project, "CARGO_PKG_NAME=leaf"}
		a, err := Plan(t.Context(), tool, project, p, env, nil, "")
		if err != nil {
			t.Fatal(err)
		}
		put(a.Files)
		st, err := TakeState(s, store.Sum(nil), a)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		checked := tool
		checked.assertions = []string{"-Zquery-dep-graph", "-Zassert-incr-state=" + state}
		_, err = a.Compile(t.Context(), checked, s, st.Dir, new(time.Duration))
		if err == nil || st.Reused && errors.Is(err, ErrCompile) {
			if err := st.Keep(); err != nil {
				t.Fatal(err)
			}
		}
		return st.Reused, err
	}
	for _, step := range []struct {
		name, source, state string
		reused              bool
		fails               string
	}{
		{"clean", source("two {}"), "not-loaded", false, ""},
		{"edit", source("changed {}", expect("one", "post-lto"), expect("two", "no")), "loaded", true, ""},
		{"wrong expectation", source("again {}", expect("one", "no")), "loaded", true, "CGU-reuse"},
		{"error", source("again {}") + "\npub fn bad() -> u32 { \"text\" }", "loaded", true, "mismatched types"},
		{"fix", source("fixed {}", expect("one", "post-lto"), expect("two", "no")), "loaded", true, ""},
	} {
		reused, err := compile(step.source, step.state)
		if reused != step.reused || (err == nil) != (step.fails == "") || err != nil && !strings.Contains(err.Error(), step.fails) {
			t.Fatalf("%s: reused %t, %v", step.name, reused, err)
		}
	}
}
