package zig

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gust/internal/store"
)

// Measure both lookups in preflight order with discovery already cached.
func BenchmarkBuildFingerprints(b *testing.B) {
	name := os.Getenv("GUST_TEST_ZIG")
	if name == "" {
		b.Skip("set GUST_TEST_ZIG")
	}
	exe, err := exec.LookPath(name)
	if err != nil {
		b.Fatal(err)
	}
	for _, graph := range []string{"pure", "mixed"} {
		for _, state := range []string{"fresh", "warm"} {
			b.Run(graph+"/"+state, func(b *testing.B) {
				cache := b.TempDir()
				lookup := func() [2]string {
					tool, pure, _, err := Preflight(b.Context(), exe, cache, "", nil)
					if err != nil {
						b.Fatal(err)
					}
					var full string
					if graph == "mixed" {
						full, err = (&Sources{Cache: cache}).library(tool)
						if err != nil {
							b.Fatal(err)
						}
					}
					return [2]string{pure, full}
				}
				want := lookup()
				b.ReportAllocs()
				for b.Loop() {
					if state == "fresh" {
						b.StopTimer()
						if err := os.RemoveAll(filepath.Join(cache, "support", "fingerprints")); err != nil {
							b.Fatal(err)
						}
						b.StartTimer()
					}
					if got := lookup(); got != want {
						b.Fatalf("fingerprints changed: got %q, want %q", got, want)
					}
				}
			})
		}
	}
}

// BenchmarkToolchainRecheck compares the checks that long sessions repeat with
// one small compile. A worker calls SameFiles after each compile. The client
// calls Recheck before each step and again after a compile.
func BenchmarkToolchainRecheck(b *testing.B) {
	name := os.Getenv("GUST_TEST_ZIG")
	if name == "" {
		b.Skip("set GUST_TEST_ZIG")
	}
	exe, err := exec.LookPath(name)
	if err != nil {
		b.Fatal(err)
	}
	cache := b.TempDir()
	tool, id, _, err := Preflight(b.Context(), exe, cache, "", nil)
	if err != nil {
		b.Fatal(err)
	}
	for _, whole := range []bool{false, true} {
		s, label := &Sources{Cache: cache}, "zig-part"
		if whole {
			label = "whole-library"
			if _, err := s.library(tool); err != nil {
				b.Fatal(err)
			}
		}
		snapshot, err := tool.snapshot(whole)
		if err != nil {
			b.Fatal(err)
		}
		files := 0
		_ = snapshot.visit(func(string, fs.FileInfo) error { files++; return nil })
		for check, call := range map[string]func() error{
			"worker": func() error { return s.SameFiles(tool, id) },
			"client": func() error { return s.Recheck(b.Context(), exe, tool, id) },
		} {
			b.Run(label+"/"+check, func(b *testing.B) {
				for b.Loop() {
					if err := call(); err != nil {
						b.Fatal(err)
					}
				}
				b.ReportMetric(float64(files), "files")
			})
		}
	}
	for name, args := range map[string][]string{
		"c-object":   {"unit.c", "-lc", "-OReleaseSmall", "-fstrip"},
		"zig-object": {"unit.zig", "-OReleaseSmall", "-fstrip"},
	} {
		b.Run("compile/"+name, func(b *testing.B) {
			dir := b.TempDir()
			for file, text := range map[string]string{
				"unit.c":   "#include <stdio.h>\nint answer(int a) { printf(\"%d\\n\", a); return a + 42; }\n",
				"unit.zig": "const std = @import(\"std\");\nexport fn answer(a: c_int) c_int {\n    std.debug.print(\"{d}\\n\", .{a});\n    return a + 42;\n}\n",
			} {
				if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0600); err != nil {
					b.Fatal(err)
				}
			}
			for b.Loop() {
				local := b.TempDir() // Gust also gives each C miss a fresh local cache.
				cmd := exec.CommandContext(b.Context(), tool.Exe, append([]string{"build-obj", "-target", "x86_64-linux-musl", "--cache-dir", local, "-femit-bin=unit.o"}, args...)...)
				cmd.Dir = dir
				if out, err := cmd.CombinedOutput(); err != nil {
					b.Fatalf("%v: %s", err, out)
				}
			}
		})
	}
}

// BenchmarkPreflight measures separately the fixed costs incurred before
// scheduling the first job. Explicit opt-in keeps CI compiler independent.
func BenchmarkPreflight(b *testing.B) {
	name := os.Getenv("GUST_TEST_ZIG")
	if name == "" {
		b.Skip("set GUST_TEST_ZIG")
	}
	exe, err := exec.LookPath(name)
	if err != nil {
		b.Fatal(err)
	}
	cache := b.TempDir()
	tool, err := Discover(b.Context(), exe, cache)
	if err != nil {
		b.Fatal(err)
	}
	id, err := tool.Fingerprint(cache)
	if err != nil {
		b.Fatal(err)
	}
	b.Run("target", func(b *testing.B) {
		for b.Loop() {
			if _, err := Discover(b.Context(), exe, cache); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("toolchain", func(b *testing.B) {
		for b.Loop() {
			if got, err := tool.Fingerprint(cache); err != nil || got != id {
				b.Fatalf("invalid fingerprint %s: %v", got, err)
			}
		}
	})
	b.Run("runner", func(b *testing.B) {
		for b.Loop() {
			if _, err := tool.Runner(b.Context(), exe, cache, nil); err != nil {
				b.Fatal(err)
			}
		}
	})
}

// Plan one action of a project in which every action imports the same tree.
func BenchmarkSharedSources(b *testing.B) {
	dir, err := filepath.EvalSymlinks(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	body := strings.Repeat("// A comment.\nfn value(x: u32) u32 { return x + 1; }\n", 300)
	var root strings.Builder
	for i := range 300 {
		name := fmt.Sprintf("part%d.zig", i)
		fmt.Fprintf(&root, "const p%d = @import(%q);\n", i, name)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			b.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "main.zig"), []byte(root.String()), 0600); err != nil {
		b.Fatal(err)
	}
	tool := Tool{Version: "0.17.1", Target: "x86_64-linux-musl", CPU: "x86_64"}
	args := []string{"build-obj", "main.zig"}
	time.Sleep(store.Settled + 100*time.Millisecond)
	b.Run("Alone", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := PlanCompile(tool, "id", dir, args, false); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Shared", func(b *testing.B) {
		var shared Sources
		b.ReportAllocs()
		for b.Loop() {
			if _, err := shared.Plan(tool, "id", dir, args, false); err != nil {
				b.Fatal(err)
			}
		}
	})
}
