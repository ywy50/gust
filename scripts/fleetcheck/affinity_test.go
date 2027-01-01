package main

import (
	"bytes"
	"context"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"gust/internal/store"
	"gust/scripts/internal/zigcheck"
)

var (
	affinityGust     = flag.String("affinity-gust", "", "Gust executable for the Zig worker placement test")
	affinityBaseline = flag.String("affinity-baseline", "", "earlier first-worker scheduler to compare")
)

// Each process compiles one object. Count the outer pipes, including
// the worker bootstrap, separately from the action trace.
const meter = `#!/bin/bash
set -euo pipefail
tee "$FLEET_ROOT/request" | "$FLEET_ROOT/bin/sortie" "$@" | tee "$FLEET_ROOT/reply"
`

func TestWorkerAffinity(t *testing.T) {
	if os.Getenv("GUST_TEST_ZIG") == "" || runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("set GUST_TEST_ZIG on Linux x86-64")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	compiler, err := executable(os.Getenv("GUST_TEST_ZIG"))
	if err != nil {
		t.Fatal(err)
	}
	gust := *affinityGust
	if gust == "" {
		gust = filepath.Join(t.TempDir(), "gust")
		cmd := exec.CommandContext(ctx, "go", "build", "-trimpath", "-o", gust, "../../cmd/gust")
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build: %v: %s", err, out)
		}
	}
	if *affinityBaseline != "" {
		t.Run("previous", func(t *testing.T) { checkAffinity(t, ctx, compiler, *affinityBaseline, true) })
	}
	t.Run("candidate", func(t *testing.T) { checkAffinity(t, ctx, compiler, gust, false) })
}

func checkAffinity(t *testing.T, ctx context.Context, compiler, program string, previous bool) {
	gust, err := executable(program)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := zigcheck.Setup(root, compiler); err != nil {
		t.Fatal(err)
	}
	cfg, err := configuration(false, "gust-a,gust-b")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Sortie = "meter"
	if err := os.WriteFile(filepath.Join(root, "bin", "meter"), []byte(meter), 0700); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	s := suite{root: root, gust: gust, zig: compiler, cfg: cfg, out: &log}
	first := map[string]event{}
	original := map[string][]byte{}
	objects := []string{"add", "mul"}
	for _, phase := range []string{"cold", "warm", "replay", "edit", "missing", "damaged"} {
		if phase == "replay" {
			slices.Reverse(s.cfg.Workers)
			slices.Reverse(objects)
		}
		if phase == "edit" {
			if previous {
				break
			}
			objects = []string{"add"}
		}
		s.project = filepath.Join(root, phase+"-project")
		if err := os.Mkdir(s.project, 0700); err != nil {
			t.Fatal(err)
		}
		cache := phase
		if phase == "warm" {
			cache = "cold"
		}
		env, err := s.environment(cache, false)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range objects {
			source := name + ".zig"
			text, err := os.ReadFile(filepath.Join("../../examples/zig-objects", source))
			if err != nil {
				t.Fatal(err)
			}
			if phase == "edit" {
				text = bytes.ReplaceAll(text, []byte("a + b"), []byte("a + b + 1"))
			}
			if err := os.WriteFile(filepath.Join(s.project, source), text, 0600); err != nil {
				t.Fatal(err)
			}
			before := first[name]
			if phase == "missing" || phase == "damaged" {
				worker := store.Store{Dir: filepath.Join(root, "homes", before.Worker, ".cache/gust/worker")}
				blob := worker.Blob(store.Sum(original[name]))
				if phase == "missing" {
					err = os.Remove(blob)
				} else {
					err = os.WriteFile(blob, make([]byte, len(original[name])), 0600)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			args := []string{"build-obj", source, "-OReleaseSmall", "-fstrip", "-femit-bin=" + name + ".o"}
			path := filepath.Join(s.project, name+".o")
			if out, err := s.command(ctx, env, compiler, args...).CombinedOutput(); err != nil {
				t.Fatalf("plain: %v: %s", err, out)
			}
			want, err := os.ReadFile(path)
			if err != nil || len(want) == 0 {
				t.Fatal("plain object missing", err)
			}
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			contacts := filepath.Join(root, "contacts")
			if err := os.WriteFile(contacts, nil, 0600); err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			tr, err := s.invoke(ctx, phase, cache, args...)
			elapsed := time.Since(start)
			if err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("%s %s: differs from plain Zig: %v", phase, name, err)
			}
			calls, err := os.ReadFile(contacts)
			if err != nil || len(tr.Actions) != 1 || tr.Summary.Pass != 0 {
				t.Fatalf("%s %s: unexpected trace %+v (%v)", phase, name, tr, err)
			}
			a := tr.Actions[name]
			if phase == "warm" {
				if a.Event != "hit" || a.Key != before.Key || !a.Cached || len(calls) != 0 {
					t.Fatalf("warm: unexpected contact %q or result %+v", calls, a)
				}
				t.Logf("warm %s %s, no worker", name, elapsed)
				continue
			}
			hit := phase == "replay" && !previous
			if _, err := tr.solo(a.Worker, "build-obj", name); err != nil || !slices.Contains(s.cfg.Workers, a.Worker) ||
				strings.TrimSpace(string(calls)) != a.Worker || a.Cached != hit || hit && a.Sent != 0 {
				t.Fatalf("%s %s: contacts %q, action %+v, err %v", phase, name, calls, a, err)
			}
			switch phase {
			case "cold":
				first[name], original[name] = a, got
			case "edit":
				if a.Key == before.Key || bytes.Equal(got, original[name]) {
					t.Fatal("source edit reused old action")
				}
			default:
				if a.Key != before.Key || (a.Worker == before.Worker) == previous || !bytes.Equal(got, original[name]) {
					t.Fatalf("%s %s: unexpected placement or output: %+v then %+v", phase, name, before, a)
				}
			}
			size := func(file string) int64 {
				info, err := os.Stat(filepath.Join(root, file))
				if err != nil {
					t.Fatal(err)
				}
				return info.Size()
			}
			t.Logf("%s %s %s %s cached=%t input=%d action=%d/%d pipes=%d/%d", phase, name, a.Worker, elapsed, a.Cached, a.Sent, a.WireSent, a.WireReceived, size("request"), size("reply"))
		}
	}
}
