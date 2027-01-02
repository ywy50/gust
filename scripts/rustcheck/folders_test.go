package main

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gust/scripts/internal/zigcheck"
)

// Each library shows one way in which a checkout's folder can, or cannot,
// reach the output.
var folderFixture = map[string]string{
	"Cargo.toml":           "[workspace]\nresolver='2'\nmembers=['base','generated','length','user','reader']\n",
	"base/Cargo.toml":      "[package]\nname='base'\nversion='0.1.0'\nedition='2021'\n",
	"base/src/lib.rs":      "#[path = \"../../shared.rs\"]\npub mod shared;\n#[inline]\npub fn place() -> &'static str { file!() }\n" + incrementalBase,
	"shared.rs":            "#[track_caller]\npub fn caller() -> &'static str { std::panic::Location::caller().file() }\n",
	"generated/build.rs":   "fn main() {\n    let out = std::env::var(\"OUT_DIR\").unwrap();\n    std::fs::write(out + \"/code.rs\", \"pub fn made() -> &'static str { file!() }\").unwrap();\n}\n",
	"generated/src/lib.rs": "include!(concat!(env!(\"OUT_DIR\"), \"/code.rs\"));\n",
	"length/src/lib.rs":    "pub const LENGTH: usize = env!(\"CARGO_MANIFEST_DIR\").len();\n",
	"user/src/lib.rs":      "pub fn all() -> String { format!(\"{}{}{}{}\", base::place(), base::shared::caller(), generated::made(), outside::place()) + &base::words::join(&[1, 2]) }\n",
	"reader/src/lib.rs":    "pub fn length() -> usize { length::LENGTH }\n",
}

// outsideFixture replaces the registry with a folder next to the checkouts.
var outsideFixture = map[string]string{
	"cargo/config.toml":                     "[source.crates-io]\nreplace-with='local'\n[source.local]\ndirectory='@/registry'\n",
	"registry/outside/Cargo.toml":           "[package]\nname='outside'\nversion='0.1.0'\nedition='2021'\n",
	"registry/outside/src/lib.rs":           "pub fn place() -> &'static str { file!() }\nfn unused() {}\n",
	"registry/outside/.cargo-checksum.json": `{"files":{},"package":"` + strings.Repeat("0", 64) + `"}`,
}

// TestCargoFolders builds the same code in two folders with one cache. Every
// build must equal plain Cargo in its own folder, hit or not.
func TestCargoFolders(t *testing.T) {
	if *workspaceGust == "" {
		t.Skip("pass -rust-gust to compare two checkouts with plain Cargo")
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
	for name, text := range outsideFixture {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(strings.ReplaceAll(text, "@", root)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// gust cargo takes Cargo from PATH, and both builds need the same one.
	for i, v := range env {
		if path, ok := strings.CutPrefix(v, "PATH="); ok {
			env[i] = "PATH=" + filepath.Dir(rustc) + ":" + path
		}
	}
	checkout := func(name string) *incrementalCheck {
		dir := filepath.Join(root, name)
		target := filepath.Join(dir, "project", "target")
		c := &incrementalCheck{T: t, target: target, workerCheck: workerCheck{
			ctx: t.Context(), root: dir, rustc: rustc, cargo: filepath.Join(filepath.Dir(rustc), "cargo"), gust: gust}}
		c.env = append(slices.Clone(env), "RUSTC="+rustc, "CARGO_HOME="+filepath.Join(root, "cargo"), "CARGO_TARGET_DIR="+target,
			"GUST_RUST_LOCAL_JOBS=2", "TMPDIR="+root)
		for file, text := range folderFixture {
			c.edit(file, text)
		}
		for _, crate := range []string{"generated", "length", "user", "reader"} {
			manifest := strings.Replace(folderFixture["base/Cargo.toml"], "base", crate, 1) + "[dependencies]\n"
			switch crate {
			case "user":
				manifest += "base={path='../base'}\ngenerated={path='../generated'}\noutside='0.1.0'\n"
			case "reader":
				manifest += "length={path='../length'}\n"
			}
			c.edit(crate+"/Cargo.toml", manifest)
		}
		return c
	}
	one, two := checkout("one"), checkout("a-longer-folder")

	local := []string{"GUST_WORKERS=off"}
	// The folders appear as @ here.
	const remap = "--remap-path-prefix=@=/name"
	const joined = " -Cdebuginfo=2 -Cstrip=none -Copt-level=1 -C opt-level=2"
	const nested = " --remap-path-prefix=@/base=/base"
	covered := []string{"base", "user", "outside"}
	for _, tc := range []struct {
		name          string
		first, second string // RUSTFLAGS in each folder
		settings      []string
		hits          []string
	}{
		{name: "no remap", settings: local, hits: []string{"outside"}},
		{name: "remap", first: remap, second: remap, settings: local, hits: covered},
		{name: "remap with debug information", first: remap, second: remap, settings: append([]string{"CARGO_PROFILE_RELEASE_DEBUG=2"}, local...), hits: covered},
		{name: "separate arguments and a trailing slash", first: "--remap-path-prefix @/=/name", second: "--remap-path-prefix @/=/name", settings: local, hits: covered},
		{name: "remapped Cargo home", first: "--remap-path-prefix=" + root + "/cargo=/cargo " + remap, second: "--remap-path-prefix=" + root + "/cargo=/cargo " + remap, settings: local, hits: covered},
		{name: "nested remap", first: remap + nested, second: remap + nested, settings: local, hits: covered},
		{name: "remap of one folder inside the checkout", first: "--remap-path-prefix=@/base=/base", second: "--remap-path-prefix=@/base=/base", settings: local, hits: []string{"outside"}},
		{name: "another order", first: remap + nested, second: strings.TrimSpace(nested) + " " + remap, settings: local},
		{name: "another target name", first: remap, second: "--remap-path-prefix=@=/other", settings: local},
		{name: "one remap more", first: remap, second: remap + nested, settings: local},
		{name: "a later remap above the checkout", first: remap + " --remap-path-prefix=" + root + "=/root", second: remap + " --remap-path-prefix=" + root + "=/root", settings: local, hits: []string{"outside"}},
		{name: "an earlier remap above the checkout", first: "--remap-path-prefix=" + root + "=/root " + remap, second: "--remap-path-prefix=" + root + "=/root " + remap, settings: local, hits: covered},
		{name: "joined options that repeat Cargo's", first: remap + joined, second: remap + joined, settings: local, hits: covered},
		{name: "joined options on workers", first: remap + joined, second: remap + joined, settings: []string{"GUST_ROUTE=remote"}, hits: covered},
		{name: "workers", first: remap, second: remap, settings: []string{"GUST_ROUTE=remote"}, hits: covered},
	} {
		t.Logf("case %q", tc.name)
		cache := []string{"GUST_CACHE_DIR=" + filepath.Join(root, "cache-"+strings.ReplaceAll(tc.name, " ", "-"))}
		build := func(c *incrementalCheck, flags string, hits []string) cargoResult {
			t.Helper()
			c.T = t
			settings := append(slices.Concat(cache, tc.settings), "RUSTFLAGS="+strings.ReplaceAll(flags, "@", filepath.Join(c.root, "project")))
			want := c.reference(settings, "build", "--release")
			c.clean()
			got := c.cargo(false, settings, "build", "--release")
			c.equal(tc.name, got, want)
			miss := "local"
			if slices.Contains(tc.settings, "GUST_ROUTE=remote") {
				miss = "remote"
			}
			events := map[string]string{}
			for _, e := range got.events {
				if e.Name == "" || e.Name == "build_script_build" {
					continue
				}
				events[e.Name] += e.Event
			}
			expect := map[string]string{"base": miss, "generated": miss, "length": miss, "user": miss, "reader": miss, "outside": miss}
			for _, name := range hits {
				expect[name] = "hit"
			}
			if !maps.Equal(events, expect) {
				t.Fatalf("%s: placement %v, want %v\n%s", tc.name, events, expect, got.stderr)
			}
			return want
		}
		first := build(one, tc.first, nil)
		second := build(two, tc.second, tc.hits)
		if len(tc.hits) == len(covered) {
			// Sharing by folder name alone would return a wrong library here.
			for name := range first.files {
				if strings.Contains(name, "liblength") && first.files[name] == second.files[name] {
					t.Fatalf("%s: %s does not depend on the folder", tc.name, name)
				}
			}
		}
	}

	// An edit in one checkout must not return the other's library, and undoing
	// it must find the shared one again.
	cache := append([]string{"GUST_CACHE_DIR=" + filepath.Join(root, "cache-remap"), "RUSTFLAGS=" + strings.ReplaceAll(remap, "@", filepath.Join(two.root, "project"))}, local...)
	for _, step := range []struct{ text, event string }{
		{"pub fn caller() -> &'static str { \"edited\" }\n", "local"},
		{folderFixture["shared.rs"], "hit"},
	} {
		two.edit("shared.rs", step.text)
		want := two.reference(cache, "build", "--release")
		two.clean()
		got := two.cargo(false, cache, "build", "--release")
		two.equal("edit", got, want)
		for _, e := range got.events {
			if (e.Name == "base" || e.Name == "user") && e.Event != step.event {
				t.Fatalf("edited checkout: %s event for %s, want %s\n%s", e.Event, e.Name, step.event, got.stderr)
			}
		}
	}
}
