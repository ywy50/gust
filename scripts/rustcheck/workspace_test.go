package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"gust/internal/rustcompile"
	"gust/internal/store"
	"gust/scripts/internal/zigcheck"
)

var (
	workspaceGust    = flag.String("rust-gust", "", "Gust executable for real Cargo workspace comparisons")
	workspaceBase    = flag.String("rust-baseline", "", "optional second Gust executable")
	workspaceLive    = flag.Bool("rust-live", false, "use enrolled Sortie workers for successful builds")
	workspaceLink    = flag.Bool("rust-local-link", false, "check an edited remote library with a local LLD program link")
	workspaceWorkers = flag.Int("rust-workers", 1, "number of offline workers")
	workspaceSize    = flag.Int("rust-size", 16, "independent library crates")
)

type crateEvent = zigcheck.Event

type workspaceEvent struct {
	crateEvent
	Tool     int64 `json:"tool_sent_bytes"`
	ToolWire int64 `json:"tool_wire_sent_bytes"`
	Setup    int64 `json:"tool_setup_ms"`
	Connect  int64 `json:"connect_ms"`
	Scan     int64 `json:"scan_ms"`
	ScanWait int64 `json:"scan_wait_ms"`
	Queue    int64 `json:"queue_ms"`
	Schedule int64 `json:"schedule_ms"`
	Compile  int64 `json:"compile_ms"`
	Stage    int64 `json:"stage_ms"`
	Send     int64 `json:"send_ms"`
	Receive  int64 `json:"receive_ms"`
	Reused   bool  `json:"state_reused"`
	Bytes    int64 `json:"state_bytes"`
}

func TestCargoWorkspace(t *testing.T) {
	if *workspaceGust == "" {
		t.Skip("pass -rust-gust to compare the real Cargo workspace")
	}
	if *workspaceLTO {
		checkConcurrentLinks(t)
		return
	}
	if *workspaceLive && os.Getenv("GUST_WORKERS") != "" {
		t.Fatal("live checks require saved enrollment")
	}
	if *workspaceLive && *workspaceLink {
		t.Fatal("the local LLD comparison requires offline workers")
	}
	cfg, err := zigcheck.Configuration(*workspaceLive, "")
	if err != nil || cfg.Provider != "" && cfg.Provider != "sortie" {
		t.Fatal("expected enrolled Sortie workers", err)
	}
	if !*workspaceLive {
		cfg.Workers = nil
		for i := range *workspaceWorkers {
			cfg.Workers = append(cfg.Workers, fmt.Sprintf("gust-rust-%d", i))
		}
	}
	if len(cfg.Workers) < 1 || *workspaceSize < len(cfg.Workers) {
		t.Fatal("provide at least one independent crate per worker")
	}
	cfg.WorkerSlots = 1
	rustc := os.Getenv("GUST_TEST_RUSTC")
	if rustc == "" {
		rustc = "/usr/bin/rustc"
	}
	tool, err := rustcompile.Inspect(t.Context(), rustc)
	if err != nil {
		t.Fatal(err)
	}
	if *workspaceLive && strings.HasPrefix(rustc, "/home/") {
		t.Fatal("live checks need an anonymous system compiler path")
	}
	cargo := filepath.Join(filepath.Dir(rustc), "cargo")
	jobs := max(4, len(cfg.Workers))
	var runtimeBytes int64
	for _, f := range tool.Files {
		runtimeBytes += f.Size
	}
	var programs []string
	for _, name := range []string{*workspaceBase, *workspaceGust} {
		if name != "" {
			path, err := filepath.Abs(name)
			if err != nil {
				t.Fatal(err)
			}
			programs = append(programs, path)
		}
	}
	for i, program := range programs {
		label := "candidate"
		if i+1 != len(programs) {
			label = "baseline"
		}
		t.Run(label, func(t *testing.T) {
			parent := os.TempDir()
			if *workspaceLive {
				parent = "/tmp"
			}
			root, err := os.MkdirTemp(parent, "gust-rust-")
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(root)
			if err := zigcheck.Setup(root, "/usr/bin/false"); err != nil {
				t.Fatal(err)
			}
			c := workerCheck{ctx: t.Context(), root: root, rustc: rustc, cargo: cargo, gust: program}
			write := func(path, contents string) {
				t.Helper()
				if err := c.write(path, contents); err != nil {
					t.Fatal(err)
				}
			}
			write("Cargo.toml", "[workspace]\nresolver='2'\nmembers=['runner', 'macros', 'leaf*']\n[profile.release]\ncodegen-units=1\nstrip=true\n[profile.release.build-override]\nopt-level=3\ncodegen-units=1\nstrip=true\n")
			manifest := func(name string) string {
				return fmt.Sprintf("[package]\nname='%s'\nversion='0.1.0'\nedition='2021'\n", name)
			}
			write("macros/Cargo.toml", manifest("macros")+"[lib]\nproc-macro=true\n")
			macro := func(value int) string {
				return fmt.Sprintf("#[proc_macro]\npub fn value(_: proc_macro::TokenStream) -> proc_macro::TokenStream { \"%du64\".parse().unwrap() }", value)
			}
			write("macros/src/lib.rs", macro(1))
			runner := manifest("runner") + "[dependencies]\nmacros={path='../macros'}\n"
			expr := "macros::value!()"
			leaf := func(i int) string { return fmt.Sprintf("leaf%03d", i) }
			for i := range *workspaceSize {
				name := leaf(i)
				write(name+"/Cargo.toml", manifest(name))
				runner += fmt.Sprintf("%s={path='../%s'}\n", name, name)
				expr += "+" + name + "::VALUE"
			}
			leaves := func(seed int) {
				for i := range *workspaceSize {
					write(leaf(i)+"/src/lib.rs", fmt.Sprintf("pub const VALUE:u64=%d;\n", seed+i))
				}
			}
			leaves(1)
			write("runner/Cargo.toml", runner)
			write("runner/src/main.rs", "fn main(){println!(\"{}\", "+expr+");}\n")

			build := func(phase string, plain, outage bool, expected int) ([]store.File, map[string]workspaceEvent, string) {
				t.Helper()
				env, err := zigcheck.Environment(root, "/usr/bin/false", "", "cache", cfg, *workspaceLive, outage)
				if err != nil {
					t.Fatal(err)
				}
				target := filepath.Join(root, "target")
				if err := os.RemoveAll(target); err != nil {
					t.Fatal(err)
				}
				env = append(env, "RUSTC="+rustc, "CARGO_HOME="+filepath.Join(root, "cargo"), "CARGO_TARGET_DIR="+target,
					"GUST_RUST_LOCAL_JOBS=2", "GUST_RUST_SCAN_JOBS=2", "GOMAXPROCS=3", "TMPDIR="+root)
				args := []string{"build", "--workspace", "--release", "--offline", "--message-format=json", "-j", strconv.Itoa(jobs)}
				exe := cargo
				if !plain {
					exe, args = program, append([]string{"--trace=json", "cargo"}, args...)
					if phase != "untrusted" && phase != "private" && phase != "private-edit" {
						env = append(env, "GUST_RUST_HERMETIC_PACKAGES=runner")
					}
					if phase == "mixed" {
						env = append(env, "GUST_LINKER=lld")
					}
				}
				switch phase {
				case "private":
					env = append(env, "FIXTURE_NUMBER=2")
				case "private-edit":
					env = append(env, "FIXTURE_NUMBER=3")
				}
				cmd := exec.CommandContext(t.Context(), exe, args...)
				cmd.Dir, cmd.Env = filepath.Join(root, "project"), env
				var stdout, stderr bytes.Buffer
				cmd.Stdout, cmd.Stderr = &stdout, &stderr
				start := time.Now()
				err = cmd.Run()
				elapsed := time.Since(start)
				if err != nil && (expected >= 0 || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 101) || err == nil && expected < 0 {
					t.Fatalf("%s unexpected Cargo status %v\n%s\n%s", phase, err, &stderr, &stdout)
				}
				var stat workspaceEvent
				var hit, remote, local int
				events := make(map[string]workspaceEvent)
				placements := make(map[string]int)
				var selected int
				for line := range bytes.Lines(stderr.Bytes()) {
					var e workspaceEvent
					if json.Unmarshal(line, &e) != nil {
						continue
					}
					if e.Event == "linker" {
						if phase != "mixed" || e.Name != "lld" || e.Reason != "selected" {
							t.Fatalf("%s unexpected linker decision: %s", phase, line)
						}
						selected++
						continue
					}
					if e.Command != "rustc" {
						continue
					}
					if _, ok := events[e.Name]; ok || e.Name == "" {
						t.Fatalf("%s duplicate or nameless event %+v\n%s", phase, e, &stderr)
					}
					events[e.Name] = e
					switch e.Event {
					case "hit":
						hit++
					case "local":
						local++
					case "remote":
						if !slices.Contains(cfg.Workers, e.Worker) || e.WireReceived == 0 || e.Cached {
							t.Fatalf("%s unexpected worker result %+v", phase, e)
						}
						remote++
						placements[e.Worker]++
					default:
						t.Fatalf("%s unexpected event %+v", phase, e)
					}
					stat.Tool += e.Tool
					stat.ToolWire += e.ToolWire
					stat.WireSent += e.WireSent
					stat.WireReceived += e.WireReceived
					stat.Connect += e.Connect
					stat.Setup += e.Setup
					stat.Schedule += e.Schedule
					stat.Scan += e.Scan
					stat.ScanWait += e.ScanWait
					stat.Queue += e.Queue
					stat.Compile += e.Compile
					stat.Stage += e.Stage
					stat.Send += e.Send
					stat.Receive += e.Receive
				}
				r := cmd.ProcessState.SysUsage().(*syscall.Rusage)
				t.Logf("%s plain=%t jobs=%d hits=%d local=%d remote=%d workers=%d wall=%d cpu=%d rss=%d read=%d write=%d wire=%d/%d setup=%d/%d connect=%d tool=%d scan=%d wait=%d schedule=%d queue=%d stage=%d compile=%d send=%d receive=%d", phase, plain, jobs, hit, local, remote, len(placements), elapsed.Milliseconds(), (cmd.ProcessState.UserTime() + cmd.ProcessState.SystemTime()).Milliseconds(), r.Maxrss, r.Inblock, r.Oublock, stat.WireSent, stat.WireReceived, stat.Tool, stat.ToolWire, stat.Connect, stat.Setup, stat.Scan, stat.ScanWait, stat.Schedule, stat.Queue, stat.Stage, stat.Compile, stat.Send, stat.Receive)
				if !plain && (phase == "fresh" || phase == "warm") && len(placements) != len(cfg.Workers) {
					t.Fatalf("incomplete worker placement\n%s", &stderr)
				}
				if phase == "fresh" && !plain && !*workspaceLive && label == "candidate" && stat.Tool <= runtimeBytes*int64(len(cfg.Workers)) {
					t.Fatal("setup missed the selected standard libraries")
				}
				if expected < 0 {
					for line := range bytes.Lines(stdout.Bytes()) {
						var msg struct{ Message struct{ Rendered string } }
						if json.Unmarshal(line, &msg) == nil && strings.Contains(msg.Message.Rendered, "broken fixture") {
							return nil, events, msg.Message.Rendered
						}
					}
					t.Fatal("missing Rust diagnostic")
				}
				if !plain && len(events) != *workspaceSize+2 {
					t.Fatalf("expected one action per crate\n%s", &stderr)
				}
				if !plain && (phase == "untrusted" || phase == "private" || phase == "private-edit") &&
					events["runner"].Reason != "procedural macro inputs require local rustc" {
					t.Fatalf("unexpected procedural macro route: %+v", events["runner"])
				}
				if phase == "mixed" && !plain && (selected != 1 || events["runner"].Reason != "opt-in Rust link on client") {
					t.Fatalf("expected one verified local LLD link\n%s", &stderr)
				}
				out, err := exec.CommandContext(t.Context(), filepath.Join(target, "release", "runner")).Output()
				if err != nil || string(out) != fmt.Sprintln(expected) {
					t.Fatalf("runner output %q, expected %d: %v", out, expected, err)
				}
				var files []store.File
				err = filepath.WalkDir(filepath.Join(target, "release"), func(path string, d fs.DirEntry, err error) error {
					if err != nil || !d.Type().IsRegular() || d.Name() != "runner" && !slices.Contains([]string{".rlib", ".rmeta", ".d", ".so"}, filepath.Ext(path)) {
						return err
					}
					f, err := store.Describe(path, strings.TrimPrefix(path, target+"/"))
					files = append(files, f)
					return err
				})
				if err != nil || len(files) < *workspaceSize*3+2 {
					t.Fatal("incomplete Cargo artifacts", err, len(files))
				}
				return files, events, ""
			}
			check := func(phase string, value int, want func(string) string) {
				t.Helper()
				ref, _, diag := build(phase, true, false, value)
				got, events, actual := build(phase, false, phase == "outage", value)
				if !slices.Equal(got, ref) || diag != actual {
					t.Fatalf("%s Cargo artifacts or diagnostics changed", phase)
				}
				if value < 0 {
					if events[leaf(0)].Event != "local" {
						t.Fatal("compiler failure did not return to the client")
					}
					return
				}
				for name, e := range events {
					if e.Event != want(name) {
						t.Fatalf("%s %s %s: %s, expected %s", phase, name, e.Event, e.Reason, want(name))
					}
				}
			}
			all := func(string) string { return "remote" }
			total := (*workspaceSize)*(*workspaceSize+1)/2 + 1
			check("fresh", total, all)
			check("replay", total, func(string) string { return "hit" })
			if *workspaceLink && label == "candidate" {
				write(leaf(0)+"/src/lib.rs", "pub const VALUE:u64=3;\n")
				check("mixed", total+2, func(name string) string {
					switch name {
					case "runner":
						return "local"
					case leaf(0):
						return "remote"
					default:
						return "hit"
					}
				})
			}
			leaves(2)
			total += *workspaceSize
			check("warm", total, func(name string) string {
				if name == "macros" {
					return "hit"
				}
				return "remote"
			})
			write("macros/src/lib.rs", macro(7))
			total += 6
			check("macro", total, func(name string) string {
				if name == "macros" || name == "runner" {
					return "remote"
				}
				return "hit"
			})
			if label == "candidate" && !*workspaceLive {
				// Removing permission must bypass even a populated result.
				localRunner := func(name string) string {
					if name == "runner" {
						return "local"
					}
					return "hit"
				}
				check("untrusted", total, localRunner)
				write("macros/src/lib.rs", `#[proc_macro]
pub fn value(_: proc_macro::TokenStream) -> proc_macro::TokenStream {
    std::env::var("FIXTURE_NUMBER").unwrap_or_else(|_| "1".into()).parse().unwrap()
}`)
				check("private", total-7+2, func(name string) string {
					if name == "macros" {
						return "remote"
					}
					return localRunner(name)
				})
				check("private-edit", total-7+3, localRunner)
				write("macros/src/lib.rs", macro(7))
			}
			write(leaf(0)+"/src/lib.rs", "compile_error!(\"broken fixture\");\n")
			check("failure", -1, nil)
			write(leaf(0)+"/src/lib.rs", "pub const VALUE:u64=42;\n")
			check("outage", total+40, func(name string) string {
				if name == leaf(0) || name == "runner" {
					return "local"
				}
				return "hit"
			})
			if _, err := os.Stat(filepath.Join(root, "outage")); err != nil {
				t.Fatal("missing simulated worker outage", err)
			}
		})
	}
}
