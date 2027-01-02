package main

import (
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gust/scripts/internal/zigcheck"
)

// The macros ignore errors, so a file that a worker lacks would change the
// library without any message.
const filesMacros = `use proc_macro::TokenStream;
use std::io::Read;
fn path(input: TokenStream) -> std::path::PathBuf {
    let name = input.to_string();
    std::path::Path::new(&std::env::var("CARGO_MANIFEST_DIR").unwrap()).join(name.trim_matches('"'))
}
fn number(n: u64) -> TokenStream { format!("{n}u64").parse().unwrap() }
#[proc_macro]
pub fn nothing(_: TokenStream) -> TokenStream { number(7) }
#[proc_macro]
pub fn read(input: TokenStream) -> TokenStream {
    let mut start = [0; 8];
    let ok = std::fs::File::open(path(input)).and_then(|mut f| f.read_exact(&mut start)).is_ok();
    number(if ok { u64::from_le_bytes(start) } else { 0 })
}
#[proc_macro]
pub fn list(input: TokenStream) -> TokenStream {
    let sizes = std::fs::read_dir(path(input)).unwrap().map(|e| { let e = e.unwrap(); e.metadata().unwrap().len() + e.file_name().len() as u64 });
    number(sizes.sum())
}
#[proc_macro]
pub fn exists(input: TokenStream) -> TokenStream { number(path(input).exists() as u64) }
`

// TestCargoMacroFiles compares packages with large files beside their source
// with plain Cargo. Only what a macro opens may reach the worker.
func TestCargoMacroFiles(t *testing.T) {
	if *workspaceGust == "" {
		t.Skip("pass -rust-gust to compare packages with large files")
	}
	if *workspaceLTO || *workspaceLive {
		t.Skip("uses offline workers")
	}
	rustc := os.Getenv("GUST_TEST_RUSTC")
	if rustc == "" {
		rustc = "/usr/bin/rustc"
	}
	gust, err := filepath.Abs(*workspaceGust)
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.MkdirTemp("", "gust-rust-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	if err := zigcheck.Setup(root, "/usr/bin/false"); err != nil {
		t.Fatal(err)
	}
	cfg, err := zigcheck.Configuration(false, "")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Workers = cfg.Workers[:1]
	env, err := zigcheck.Environment(root, "/usr/bin/false", "", "cache", cfg, false, false)
	if err != nil {
		t.Fatal(err)
	}
	c := &incrementalCheck{T: t, target: filepath.Join(root, "target"), workerCheck: workerCheck{
		ctx: t.Context(), root: root, rustc: rustc, cargo: filepath.Join(filepath.Dir(rustc), "cargo"), gust: gust}}
	c.env = append(env, "RUSTC="+rustc, "CARGO_HOME="+filepath.Join(root, "cargo"), "CARGO_TARGET_DIR="+c.target,
		"TMPDIR="+root, "GUST_RUST_HERMETIC_PACKAGES=app", "CARGO_INCREMENTAL=0")
	c.edit("Cargo.toml", "[workspace]\nmembers=['mac','app']\nresolver='2'\n")
	c.edit("mac/Cargo.toml", "[package]\nname='mac'\nversion='0.1.0'\nedition='2021'\n[lib]\nproc-macro=true\n")
	c.edit("mac/src/lib.rs", filesMacros)
	c.edit("app/Cargo.toml", "[package]\nname='app'\nversion='0.1.0'\nedition='2021'\n[dependencies]\nmac={path='../mac'}\n")

	assets := filepath.Join(root, "project", "app", "assets")
	sparse := func(name string, size int64) {
		t.Helper()
		path := filepath.Join(assets, name)
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(path, size); err != nil {
			t.Fatal(err)
		}
	}
	random := rand.NewChaCha8([32]byte{1})
	data := func(name string, size int) {
		t.Helper()
		contents := make([]byte, size)
		random.Read(contents)
		if err := os.WriteFile(filepath.Join(assets, name), contents, 0600); err != nil {
			t.Fatal(err)
		}
	}
	empty := func() {
		if err := os.RemoveAll(assets); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(assets, 0700); err != nil {
			t.Fatal(err)
		}
	}
	const mib = 1 << 20
	const note = "a macro read assets/one.bin, so every package file was sent"
	// Without a rejected compilation first.
	const before = "a macro read assets/one.bin before, so every package file was sent"
	for _, tc := range []struct {
		name     string
		value    string // what the library contains
		files    func()
		event    string
		reason   string // the start of it
		min, max int64  // bytes sent for the crate
	}{
		{name: "no large file", value: "mac::nothing!()", files: empty, event: "remote", max: mib},
		{name: "64 MiB nobody reads", value: "mac::nothing!()", files: func() { data("one.bin", 64*mib) }, event: "remote", max: mib},
		{name: "other contents nobody reads", value: "mac::nothing!()", files: func() { data("one.bin", 64*mib) }, event: "hit"},
		{name: "another size", value: "mac::nothing!()", files: func() { data("one.bin", 65*mib) }, event: "remote", max: mib},
		{name: "existence of files nobody reads", value: "mac::exists!(\"assets/one.bin\") + 2 * mac::exists!(\"assets/two.bin\")", event: "remote", max: mib},
		{name: "five files of 2 GiB nobody reads", value: "mac::nothing!()", files: func() {
			empty()
			for _, name := range []string{"1", "2", "3", "4", "5"} {
				sparse(name, 2<<30)
			}
		}, event: "remote", max: mib},
		{name: "list of files nobody reads", value: "mac::list!(\"assets\")", event: "remote", max: mib},
		{name: "9 GiB nobody reads", value: "mac::nothing!()", files: func() { empty(); sparse("big.bin", 9<<30) }, event: "remote", max: mib},
		{name: "9 GiB a macro reads", value: "mac::read!(\"assets/big.bin\")", event: "local",
			reason: "a macro read assets/big.bin: inputs of 9."},
		{name: "9 GiB a macro no longer reads", value: "1 + mac::nothing!()", event: "remote", max: mib},
		{name: "a name with a space", value: "mac::list!(\"assets\")", files: func() { empty(); data("a b.bin", 2*mib); data("small one", 3) }, event: "remote", max: mib},
		{name: "a small file a macro reads", value: "mac::read!(\"assets/small\")", files: func() { data("small", 9) }, event: "remote", max: mib},
		{name: "a file a macro reads", value: "mac::read!(\"assets/one.bin\")", files: func() { empty(); data("one.bin", 2*mib) }, event: "remote", reason: note, min: 2 * mib, max: 3 * mib},
		{name: "a file a macro has read before", value: "mac::read!(\"assets/one.bin\")", event: "hit"},
		{name: "an edit with equal size", value: "mac::read!(\"assets/one.bin\")", files: func() { data("one.bin", 2*mib) }, event: "remote", reason: before, min: 2 * mib, max: 3 * mib},
		{name: "an edit with another size", value: "mac::read!(\"assets/one.bin\")", files: func() { data("one.bin", 2*mib+1) }, event: "remote", reason: before, min: 2 * mib, max: 3 * mib},
		{name: "an edited source", value: "1 + mac::read!(\"assets/one.bin\") / 2", event: "remote", reason: before, max: mib},
		{name: "another large file", value: "2 + mac::read!(\"assets/one.bin\") / 2", files: func() { data("two.bin", 2*mib) }, event: "remote", reason: note, min: 2 * mib, max: 3 * mib},
		{name: "a file rustc reads", value: "mac::nothing!() + include_bytes!(\"../assets/one.bin\")[3] as u64", files: func() { empty(); data("one.bin", 2*mib) }, event: "remote", min: 2 * mib, max: 3 * mib},
	} {
		if tc.files != nil {
			tc.files()
		}
		c.edit("app/src/lib.rs", "pub fn value() -> u64 { "+tc.value+" }\n")
		c.clean()
		want := c.reference(nil, "build")
		got := c.cargo(false, nil, "build")
		c.equal(tc.name, got, want)
		found := false
		for _, e := range got.events {
			if e.Name != "app" {
				continue
			}
			found = true
			t.Logf("%s: %s, %d bytes sent, %q", tc.name, e.Event, e.Sent, e.Reason)
			if e.Event != tc.event || tc.reason == "" && e.Reason != "" || !strings.HasPrefix(e.Reason, tc.reason) || e.Sent < tc.min || e.Sent > tc.max {
				t.Errorf("%s: want %s with %d to %d bytes and %q\n%s", tc.name, tc.event, tc.min, tc.max, tc.reason, got.stderr)
			}
			if tc.event == "local" && !strings.Contains(e.Reason, "the largest folder is assets with 9.0 GiB") {
				t.Errorf("%s: the reason does not name the folder: %s", tc.name, e.Reason)
			}
		}
		if !found {
			t.Fatalf("%s: no event for the crate\n%s", tc.name, got.stderr)
		}
	}
	if left, err := filepath.Glob(filepath.Join(root, "*", "*", "tmp", "rust-job-*")); err != nil || len(left) != 0 {
		t.Errorf("rejected compilations left %v, %v", left, err)
	}
}
