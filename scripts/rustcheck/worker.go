package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"gust/internal/store"
)

const consumer = `
include!(concat!(env!("OUT_DIR"), "/generated.rs"));
fixture_macro::package_length!();
unsafe extern "C" { fn fixture_native() -> usize; }
pub fn answer() -> usize {
    dep::VALUE + GENERATED + MANIFEST_BYTES + env!("FIXTURE_VALUE").len() + DATA.len() + unsafe { fixture_native() }
}
const DATA: &[u8] = include_bytes!("fixture.data");
`

const dependency = `pub const VALUE: usize = include_bytes!("../../shared.data").len();`
const editedDependency = dependency + "\npub const EXTRA: usize = 27;\n"

const proceduralMacro = `
#[proc_macro]
pub fn package_length(_: proc_macro::TokenStream) -> proc_macro::TokenStream {
    if let Some(marker) = std::env::var_os("FIXTURE_INTERRUPT_PID") {
        std::fs::write(marker, std::process::id().to_string()).unwrap();
        std::thread::sleep(std::time::Duration::from_secs(60));
    }
    let parent = std::path::PathBuf::from(std::env::var_os("CARGO_MANIFEST_DIR").unwrap());
    let manifest = std::fs::read_to_string(parent.join("Cargo.toml")).unwrap();
    let private = std::env::var("FIXTURE_PRIVATE").unwrap_or_default();
    format!("const MANIFEST_BYTES: usize = {};", manifest.len() + private.len()).parse().unwrap()
}
`

const buildScript = `
fn main() {
    let out = std::path::PathBuf::from(std::env::var_os("OUT_DIR").unwrap());
    let value = std::fs::read_to_string("value.txt").unwrap();
    println!("cargo:rustc-env=FIXTURE_VALUE={}", value.trim());
    std::fs::write(out.join("generated.rs"), "const GENERATED: usize = 2;").unwrap();
    assert!(std::process::Command::new("cc").args(["-c", "native.c", "-o"])
        .arg(out.join("native.o")).status().unwrap().success());
    assert!(std::process::Command::new("ar").arg("crs").arg(out.join("libfixture.a"))
        .arg(out.join("native.o")).status().unwrap().success());
    println!("cargo:rustc-link-search=native={}", out.display());
    println!("cargo:rustc-link-lib=static=fixture");
    println!("cargo:rustc-link-search=native=/usr/lib");
    println!("cargo:rustc-link-lib=dylib=m");
}
`

const workerStandIn = `#!/bin/sh
set -eu
test "$#" = 4 && test "$1" = exec && test "$2" = gust-rust-fixture && test "$3" = --
printf 'contact\n' >> "$FIXTURE_ROOT/contacts"
if test -f "$FIXTURE_ROOT/down"; then
    exit 75
fi
home="$FIXTURE_ROOT/worker"
mkdir -p "$home"
cd "$home"
exec env -i HOME="$home" PATH=/usr/bin:/bin LC_ALL=C sh -c "$4"
`

type workerCheck struct {
	root, gust, rustc, cargo, pathRustc string
	ctx                                 context.Context
	settings                            []string
}

type compilerEvent struct {
	Event, Command, Name, Reason string
}

func checkWorkers(ctx context.Context, gust, rustc, cargo, pathRustc, tmp string, nativeLink bool, out io.Writer) error {
	var err error
	resolve := func(name string) string {
		if err != nil {
			return ""
		}
		var path string
		path, err = exec.LookPath(name)
		if err != nil {
			return ""
		}
		path, err = filepath.Abs(path)
		return path
	}
	c := workerCheck{ctx: ctx, gust: resolve(gust), rustc: resolve(rustc), cargo: resolve(cargo)}
	if pathRustc != "" {
		c.pathRustc = resolve(pathRustc)
	}
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp(tmp, "gust-rust-workers-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	c.root, err = filepath.Abs(dir)
	if err != nil {
		return err
	}
	fixture := []struct{ name, data string }{
		{"Cargo.toml", "[package]\nname='sample'\nversion='0.1.0'\nedition='2021'\n[workspace]\nmembers=['dep','macros']\n[dependencies]\ndep={path='dep'}\nfixture_macro={path='macros'}\n"},
		{"src/lib.rs", consumer}, {"src/fixture.data", "cargo-data"}, {"build.rs", buildScript}, {"value.txt", "alpha"},
		{"native.c", "unsigned long fixture_native(void) { return 1; }\n"},
		{"dep/Cargo.toml", "[package]\nname='dep'\nversion='0.1.0'\nedition='2021'\n"},
		{"dep/src/lib.rs", dependency}, {"shared.data", "workspace-data"},
		{"macros/Cargo.toml", "[package]\nname='fixture_macro'\nversion='0.1.0'\nedition='2021'\n[lib]\nproc-macro=true\n"},
		{"macros/src/lib.rs", proceduralMacro},
	}
	for _, f := range fixture {
		if err := c.write(f.name, f.data); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(c.root, "sortie"), []byte(workerStandIn), 0700); err != nil {
		return err
	}
	if c.pathRustc != "" {
		cmd := exec.CommandContext(ctx, c.gust, "workers", "set", "--rustc="+c.rustc, "gust-rust-fixture")
		cmd.Env = []string{"GUST_CONFIG=" + filepath.Join(c.root, "workers.json"), "GUST_KEEPALIVE=off"}
		if log, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("enroll compiler: %w\n%s", err, log)
		}
	}
	direct, _, err := c.build(false, true)
	if err != nil {
		return err
	}
	initial, events, err := c.build(true, true)
	if err != nil {
		return err
	}
	if !maps.Equal(initial, direct) || len(initial) < 4 {
		for name, digest := range direct {
			if initial[name] != digest {
				return fmt.Errorf("artifact %s differs from direct rustc\n%s", name, places(events))
			}
		}
		return fmt.Errorf("artifact set differs from direct rustc\n%s", places(events))
	}
	if err := expectedActions(events, "remote", "remote"); err != nil {
		return err
	}
	if c.pathRustc != "" {
		other := c
		other.rustc = c.pathRustc
		artifacts, _, err := other.build(false, true)
		if err != nil {
			return err
		}
		if maps.Equal(initial, artifacts) {
			return errors.New("the enrolled and PATH compilers produced indistinguishable fixture artifacts")
		}
		fmt.Fprintln(out, "PASS  Cargo used the enrolled compiler while a different compiler was on PATH")
	}
	if err := c.write("down", "offline"); err != nil {
		return err
	}
	contacts, err := os.ReadFile(filepath.Join(c.root, "contacts"))
	if err != nil {
		return err
	}
	warm, events, err := c.build(true, true)
	if err != nil {
		return err
	}
	after, err := os.ReadFile(filepath.Join(c.root, "contacts"))
	if err != nil || string(contacts) != string(after) || !maps.Equal(initial, warm) {
		return errors.New("clean replay changed the outputs or contacted a worker")
	}
	if err := expectedActions(events, "hit", "hit"); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(c.root, "down")); err != nil {
		return err
	}
	for _, edit := range []struct{ path, value, dep string }{
		{"src/lib.rs", consumer + "pub fn new_api() {}\n", "hit"},
		{"dep/src/lib.rs", editedDependency, "remote"},
		{"shared.data", "changed-workspace-data", "remote"},
		{"src/fixture.data", "changed-cargo-data", "hit"},
		{"value.txt", "changed-variable", "hit"},
	} {
		if err := c.write(edit.path, edit.value); err != nil {
			return err
		}
		got, events, err := c.build(true, true)
		if err != nil {
			return err
		}
		if err := expectedActions(events, edit.dep, "remote"); err != nil {
			return fmt.Errorf("edit %s: %w", edit.path, err)
		}
		if maps.Equal(initial, got) {
			return fmt.Errorf("edit %s kept stale outputs", edit.path)
		}
		initial = got
	}
	if err := os.WriteFile(filepath.Join(c.root, "outside.data"), []byte("outside workspace"), 0600); err != nil {
		return err
	}
	if err := c.write("dep/src/lib.rs", strings.Replace(dependency, "../../shared.data", "../../../outside.data", 1)); err != nil {
		return err
	}
	_, events, err = c.build(true, true)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(events, func(e compilerEvent) bool {
		return e.Name == "dep" && e.Event == "local" && e.Reason == "unverified Rust dependency path (.data)"
	}) {
		return errors.New("Rust input outside the Cargo workspace did not stay local")
	}
	if err := c.write("dep/src/lib.rs", editedDependency); err != nil {
		return err
	}
	c.settings = []string{"GUST_RUST_LOCAL_PACKAGES=sample", "FIXTURE_PRIVATE=local-only"}
	private, events, err := c.build(true, true)
	if err != nil {
		return err
	}
	if err := expectedActions(events, "hit", "local"); err != nil || maps.Equal(initial, private) {
		return fmt.Errorf("private macro environment must affect the opted-out local compile: %v", err)
	}
	c.settings = nil
	if err := c.write("src/lib.rs", consumer+"pub fn explicit_route() {}\n"); err != nil {
		return err
	}
	for _, route := range []string{"local", "auto"} {
		// One local slot for two Cargo jobs lets the automatic route start.
		c.settings = []string{"GUST_ROUTE=" + route, "GUST_LOCAL_JOBS=1"}
		_, events, err := c.build(true, true)
		if err != nil {
			return err
		}
		err = expectedActions(events, "hit", "local")
		if err != nil && route == "auto" {
			// With the only local slot taken, the crate overflows.
			err = expectedActions(events, "hit", "remote")
		}
		if err != nil {
			return fmt.Errorf("GUST_ROUTE=%s: %w", route, err)
		}
	}
	// A library compiled on the client is stored too. The other crate runs a
	// procedural macro, which could read files that nobody reports.
	if err := c.write("dep/src/lib.rs", editedDependency+"pub fn recorded() {}\n"); err != nil {
		return err
	}
	c.settings = []string{"GUST_ROUTE=local"}
	var recorded [2]map[string]string
	for i, want := range []string{"local", "hit"} {
		recorded[i], events, err = c.build(true, true)
		if err != nil {
			return err
		}
		for _, e := range events {
			if e.Name == "dep" && e.Event != want || e.Name == "sample" && e.Event != "local" {
				return fmt.Errorf("recording a local compilation: unexpected %s event for %s\n%s", e.Event, e.Name, places(events))
			}
		}
	}
	if !maps.Equal(recorded[0], recorded[1]) {
		return errors.New("a recorded library differs from the compiled one")
	}
	if err := c.write("dep/src/lib.rs", editedDependency); err != nil {
		return err
	}
	c.settings = nil
	if err := c.write("src/lib.rs", consumer+"compile_error!(\"fixture compile failure\");\n"); err != nil {
		return err
	}
	if _, _, err := c.build(true, false); err != nil {
		return err
	}
	if err := c.write("src/lib.rs", consumer+"pub fn after_outage() {}\n"); err != nil {
		return err
	}
	if err := c.write("down", "offline"); err != nil {
		return err
	}
	_, events, err = c.build(true, true)
	if err != nil {
		return err
	}
	if err := expectedActions(events, "hit", "local"); err != nil {
		return err
	}
	if err := c.checkDispatch(); err != nil {
		return err
	}
	if err := c.checkTerminal(); err != nil {
		return err
	}
	if err := c.checkInterrupt(); err != nil {
		return err
	}
	fmt.Fprintln(out, "PASS  Rust worker parity, replay, edits, private inputs, errors, outage, dispatch, terminal input and interruption")
	if nativeLink {
		if err := c.checkNativeLink(); err != nil {
			return err
		}
		fmt.Fprintln(out, "PASS  Thin-LTO executable, build script and proc macro match direct links with a warm worker runtime")
	}
	return nil
}

func (c workerCheck) write(name, text string) error {
	path := filepath.Join(c.root, "project", name)
	if name == "down" {
		path = filepath.Join(c.root, name)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(text), 0600)
}

func (c workerCheck) build(distributed, succeed bool) (map[string]string, []compilerEvent, error) {
	target := filepath.Join(c.root, "target")
	if err := os.RemoveAll(target); err != nil {
		return nil, nil, err
	}
	args := []string{"build", "--release", "--offline", "--lib", "-j", "2"}
	env := []string{"HOME=" + c.root, "CARGO_HOME=" + filepath.Join(c.root, "cargo"),
		"CARGO_TARGET_DIR=" + target, "LC_ALL=C"}
	if distributed && c.pathRustc != "" {
		env = append(env, "PATH="+filepath.Dir(c.pathRustc)+":"+filepath.Dir(c.cargo)+":/usr/bin:/bin")
	} else {
		env = append(env, "RUSTC="+c.rustc, "PATH="+filepath.Dir(c.cargo)+":"+filepath.Dir(c.rustc)+":/usr/bin:/bin")
	}
	program := c.cargo
	if distributed {
		program = c.gust
		args = append([]string{"--trace=json", "cargo"}, args...)
		if c.pathRustc == "" {
			env = append(env, "GUST_WORKERS=gust-rust-fixture")
		}
		env = append(env, "GUST_SORTIE="+filepath.Join(c.root, "sortie"),
			"GUST_RUST_HERMETIC_PACKAGES=sample",
			"GUST_CONFIG="+filepath.Join(c.root, "workers.json"), "GUST_CACHE_DIR="+filepath.Join(c.root, "cache"),
			"FIXTURE_ROOT="+c.root, "GUST_ROUTE=remote", "GUST_KEEPALIVE=off")
	}
	env = append(env, c.settings...)
	cmd := exec.CommandContext(c.ctx, program, args...)
	cmd.Dir, cmd.Env = filepath.Join(c.root, "project"), env
	log, err := cmd.CombinedOutput()
	if !succeed {
		if err == nil || !strings.Contains(string(log), "fixture compile failure") {
			return nil, nil, fmt.Errorf("expected a Rust error, got %v\n%s", err, log)
		}
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("compile fixture: %w\n%s", err, log)
	}
	var events []compilerEvent
	for line := range strings.SplitSeq(string(log), "\n") {
		var e compilerEvent
		if json.Unmarshal([]byte(line), &e) == nil && e.Command == "rustc" {
			events = append(events, e)
		}
	}
	files := map[string]string{}
	err = filepath.WalkDir(target, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "incremental" {
				return filepath.SkipDir
			}
			return nil
		}
		if ext := filepath.Ext(path); ext != ".rlib" && ext != ".rmeta" {
			return nil
		}
		name, err := filepath.Rel(target, path)
		if err != nil {
			return err
		}
		f, err := store.Describe(path, name)
		if err == nil {
			files[name] = f.Hash
		}
		return err
	})
	return files, events, err
}

// places says where each crate compiled.
func places(events []compilerEvent) string {
	var b strings.Builder
	for _, e := range events {
		fmt.Fprintf(&b, "  %-8s %s  %s\n", e.Event, e.Name, e.Reason)
	}
	return b.String()
}

func expectedActions(events []compilerEvent, dep, sample string) error {
	want := map[string]string{"dep": dep, "sample": sample}
	producers := map[string]bool{"build_script_build": true, "fixture_macro": true}
	for _, e := range events {
		if producers[e.Name] && (e.Event == "local" || e.Event == "remote" || e.Event == "hit") {
			delete(producers, e.Name)
			continue
		}
		if want[e.Name] != e.Event {
			return fmt.Errorf("unexpected %s event for %s, expected %s", e.Event, e.Name, want[e.Name])
		}
		delete(want, e.Name)
	}
	if len(want) != 0 || len(producers) != 0 {
		return fmt.Errorf("missing Rust actions: %v %v", want, producers)
	}
	return nil
}
