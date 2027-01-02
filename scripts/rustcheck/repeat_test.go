package main

import (
	"bytes"
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gust/scripts/internal/zigcheck"
)

var workspaceRepeat = flag.Bool("rust-repeat", false, "check how a local repeat races a worker (about three minutes)")

// The macro decides how long a compile takes on each machine, whatever the
// load. A worker's sandbox has its own runtime folder.
const repeatMacro = `use proc_macro::TokenStream;
#[proc_macro]
pub fn wait(_: TokenStream) -> TokenStream {
    let file = std::path::Path::new(&std::env::var("CARGO_MANIFEST_DIR").unwrap()).join("seconds");
    let text = std::fs::read_to_string(file).unwrap();
    let (client, worker) = text.trim().split_once(' ').unwrap();
    let seconds = if std::path::Path::new("/gust-runtime").exists() { worker } else { client };
    if !std::env::args().any(|a| a.contains("binary-dep-depinfo")) {
        std::thread::sleep(std::time::Duration::from_secs(seconds.parse().unwrap()));
    }
    "1u32".parse().unwrap()
}
`

// TestCargoRepeat waits for the real delay. The race itself is tested on a
// simulated clock in internal/fleet and with real processes in internal/app.
func TestCargoRepeat(t *testing.T) {
	if *workspaceGust == "" || !*workspaceRepeat {
		t.Skip("pass -rust-gust and -rust-repeat to wait for a repeat")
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
		ctx: t.Context(), root: root, rustc: "/usr/bin/rustc", cargo: "/usr/bin/cargo", gust: gust}}
	c.env = append(env, "RUSTC="+c.rustc, "CARGO_HOME="+filepath.Join(root, "cargo"), "CARGO_TARGET_DIR="+c.target, "TMPDIR="+root,
		"GUST_ROUTE=auto", "GUST_RUST_LOCAL_JOBS=1", "GUST_RUST_LOCAL_PACKAGES=one", "GUST_RUST_HERMETIC_PACKAGES=two", "CARGO_INCREMENTAL=0")
	c.edit("Cargo.toml", "[workspace]\nmembers=['mac','one','two']\nresolver='2'\n")
	c.edit("mac/Cargo.toml", "[package]\nname='mac'\nversion='0.1.0'\nedition='2021'\n[lib]\nproc-macro=true\n")
	c.edit("mac/src/lib.rs", repeatMacro)
	for _, name := range []string{"one", "two"} {
		c.edit(name+"/Cargo.toml", "[package]\nname='"+name+"'\nversion='0.1.0'\nedition='2021'\n[dependencies]\nmac={path='../mac'}\n")
		c.edit(name+"/src/lib.rs", "fn unused() {}\npub fn value() -> u32 { mac::wait!() }\n")
		c.edit(name+"/seconds", "0 0")
	}
	want := c.reference(nil, "build")
	c.cargo(false, nil, "build") // The worker gets the compiler, and mac is a hit.
	for _, tc := range []struct {
		name, seconds string
		event, reason string
		limit         time.Duration
	}{
		{"the worker answers during the repeat", "200 75", "remote", "", 130 * time.Second},
		{"the repeat finishes first", "10 300", "local", "finished before " + cfg.Workers[0], 130 * time.Second},
	} {
		c.clean()
		c.edit("one/seconds", "20 20") // It holds the only local slot at first.
		c.edit("two/seconds", tc.seconds)
		began := time.Now()
		got := c.cargo(false, nil, "build")
		took := time.Since(began)
		c.equal(tc.name, got, want)
		events := map[string]string{}
		for _, e := range got.events {
			if e.Name == "two" {
				events[e.Event] += e.Reason
			}
		}
		if !maps.Equal(events, map[string]string{tc.event: tc.reason}) {
			t.Errorf("%s: events %q\n%s", tc.name, events, got.stderr)
		}
		if took < time.Minute || took > tc.limit {
			t.Errorf("%s: took %s", tc.name, took)
		}
		t.Logf("%s: %s", tc.name, took.Round(time.Second))
		if left := processesOf(root); left != "" {
			t.Errorf("%s: left processes behind\n%s", tc.name, left)
		}
		if left, _ := filepath.Glob(filepath.Join(c.target, "debug", "build", "two", "*", "out", "rmeta*")); len(left) != 0 {
			t.Errorf("%s: left %v", tc.name, left)
		}
	}
}

// processesOf lists rustc processes that work below dir.
func processesOf(dir string) string {
	var found strings.Builder
	paths, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err == nil && bytes.Contains(data, []byte("rustc")) && bytes.Contains(data, []byte(dir)) {
			fmt.Fprintf(&found, "%s %q\n", path, data)
		}
	}
	return found.String()
}
