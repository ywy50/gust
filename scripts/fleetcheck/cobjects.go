package main

import (
	"bytes"
	"context"
	"debug/elf"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const cGraph = `const std = @import("std");
pub fn build(b: *std.Build) void {
    const target = b.resolveTargetQuery(.{ .cpu_arch = .aarch64, .os_tag = .linux, .abi = .musl });
    const opt = b.standardOptimizeOption(.{});
    for (0..%d) |i| {
        const name = b.fmt("unit{d}", .{i});
        const m = b.createModule(.{
            .target = target, .optimize = opt, .strip = true, .link_libc = true,
            .root_source_file = if (i == 1) b.path("extra.zig") else null,
        });
        if (i == 1) m.addIncludePath(b.path("include"));
        m.addCSourceFile(.{ .file = b.path(b.fmt("{s}.c", .{name})), .flags = &.{"-DPLUS=3"} });
        const obj = b.addObject(.{ .name = name, .root_module = m });
        b.getInstallStep().dependOn(&b.addInstallFile(obj.getEmittedBin(), b.fmt("{s}.o", .{name})).step);
    }
}
`

// cObjects checks actual build runner invocations, with a new output tree
// for each build. The baseline is an optional earlier, local-only Gust.
func (s *suite) cObjects(ctx context.Context, baseline string) error {
	sub := *s
	sub.project = filepath.Join(s.root, "cproject")
	if err := os.Mkdir(sub.project, 0700); err != nil {
		return err
	}
	return sub.cBuild(ctx, baseline)
}

func (s *suite) cBuild(ctx context.Context, baseline string) error {
	write := func(name, text string) error { return os.WriteFile(filepath.Join(s.project, name), []byte(text), 0600) }
	n := max(2, len(s.cfg.Workers))
	if err := write("build.zig", fmt.Sprintf(cGraph, n)); err != nil {
		return err
	}
	if err := write("extra.zig", "export fn extra() u32 { return 42; }\n"); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(s.project, "include"), 0700); err != nil {
		return err
	}
	if err := write("include/mixed.h", "#define MIXED 7\n"); err != nil {
		return err
	}
	for i := range n {
		c := fmt.Sprintf("#include <stdint.h>\nint32_t f%d(void) { return PLUS + %d; }\n", i, i)
		if i == 0 {
			c = "#include \"value.h\"\n#include <stdint.h>\nint32_t f0(void) { return PLUS + VALUE; }\n"
		} else if i == 1 {
			c = "#include <mixed.h>\nint f1(void) { return PLUS + MIXED; }\n"
		}
		if err := write(fmt.Sprintf("unit%d.c", i), c); err != nil {
			return err
		}
	}
	read := func() (map[string][]byte, error) {
		result := map[string][]byte{}
		for i := range n {
			name := fmt.Sprintf("unit%d", i)
			path := filepath.Join(s.project, "zig-out", name+".o")
			data, err := os.ReadFile(path)
			if err != nil {
				return nil, err
			}
			f, err := elf.NewFile(bytes.NewReader(data))
			if err != nil || f.Machine != elf.EM_AARCH64 || f.Class != elf.ELFCLASS64 || f.Type != elf.ET_REL {
				return nil, fmt.Errorf("%s is not an AArch64 ELF object", name)
			}
			result[name] = data
		}
		return result, nil
	}
	check := func(expected map[string][]byte) error {
		got, err := read()
		if err != nil {
			return err
		}
		for name, data := range expected {
			if !bytes.Equal(data, got[name]) {
				return fmt.Errorf("C object %s differs from plain Zig", name)
			}
		}
		return nil
	}
	args := []string{"build", "-j4", "-Doptimize=" + s.opt}
	var cold trace
	var original []byte
	actual := s.gust
	for _, phase := range []string{"cold", "warm", "edit"} {
		if phase != "warm" {
			value := 7
			if phase == "edit" {
				value = 19
			}
			if err := write("value.h", fmt.Sprintf("#define VALUE %d\n", value)); err != nil {
				return err
			}
		}
		if err := s.clean(); err != nil {
			return err
		}
		env, err := s.environment("c-plain", false)
		if err != nil {
			return err
		}
		cmd := s.command(ctx, env, s.zig, args...)
		start := time.Now()
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("plain Zig: %w\n%s", err, out)
		}
		fmt.Fprintf(s.out, "%-10s %79s\n", "zig-"+phase, time.Since(start).Round(time.Millisecond))
		s.resources(cmd)
		want, err := read()
		if err != nil {
			return err
		}
		if phase == "cold" {
			original = want["unit0"]
		}
		if phase == "edit" && bytes.Equal(original, want["unit0"]) {
			return fmt.Errorf("header edit did not change the plain object")
		}
		if baseline != "" {
			if err := s.clean(); err != nil {
				return err
			}
			s.gust = baseline
			tr, err := s.invoke(ctx, "old-"+phase, "c-old", args...)
			s.gust = actual
			if err != nil {
				return err
			}
			if tr.Summary.Remote != 0 || tr.Summary.Local+tr.Summary.Hits != n {
				return fmt.Errorf("baseline did not use the local route: %+v", tr.Summary)
			}
			if err := check(want); err != nil {
				return err
			}
		}
		if err := s.clean(); err != nil {
			return err
		}
		tr, err := s.invoke(ctx, "c-"+phase, "c-new", args...)
		if err != nil {
			return err
		}
		if err := check(want); err != nil {
			return err
		}
		if err := s.checkCGraph(phase, n, tr, cold); err != nil {
			return err
		}
		if phase == "cold" {
			cold = tr
		}
	}
	one := *s
	one.cfg.Workers = s.cfg.Workers[:1]
	if err := one.cDirect(ctx); err != nil {
		return err
	}
	fmt.Fprintln(s.out, "PASS  Explicit-target C objects, header edit, both caches and diagnostics")
	return nil
}

func (s *suite) checkCGraph(phase string, n int, tr, cold trace) error {
	used := map[string]bool{}
	if len(tr.Actions) != n || tr.Summary.Pass != 0 || len(tr.Retries) != 0 {
		return fmt.Errorf("C %s: unexpected totals %+v", phase, tr.Summary)
	}
	for i := range n {
		name := fmt.Sprintf("unit%d", i)
		a := tr.Actions[name]
		hit := phase == "warm" || phase == "edit" && i != 0
		if a.Command != "build-obj" || a.Reason != "" {
			return fmt.Errorf("C %s %s: unexpected action %+v", phase, name, a)
		}
		if hit {
			if a.Event != "hit" || !a.Cached || a.Key != cold.Actions[name].Key {
				return fmt.Errorf("C %s: expected hit for %s", phase, name)
			}
		} else {
			if a.Event != "remote" || !slices.Contains(s.cfg.Workers, a.Worker) || a.Received <= 0 || a.Key == cold.Actions[name].Key || (!s.live && a.Cached) {
				return fmt.Errorf("C %s: expected remote compile for %s, got %+v", phase, name, a)
			}
			fmt.Fprintf(s.out, "  %-8s %-12s worker cache hit=%t\n", name, a.Worker, a.Cached)
			used[a.Worker] = true
		}
	}
	if phase == "cold" && len(used) != len(s.cfg.Workers) {
		return fmt.Errorf("C cold: used %d of %d selected workers", len(used), len(s.cfg.Workers))
	}
	return nil
}

func (s *suite) cDirect(ctx context.Context) error {
	args := []string{"build-obj", "-cflags", "-DPLUS=4", "--", "unit0.c", "-target", "x86_64-linux-musl", "-lc", "-fstrip", "-O" + s.opt, "-femit-bin=direct.o"}
	path := filepath.Join(s.project, "direct.o")
	env, err := s.environment("plain", false)
	if err != nil {
		return err
	}
	if out, err := s.command(ctx, env, s.zig, args...).CombinedOutput(); err != nil {
		return fmt.Errorf("plain C object: %w\n%s", err, out)
	}
	want, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var key string
	for _, label := range []string{"c-first", "c-replay", "c-local"} {
		if err := os.Remove(path); err != nil {
			return err
		}
		if err := s.clean(); err != nil {
			return err
		}
		flags := args
		if label == "c-local" {
			flags = append(slices.Clone(args), "-I", ".")
		}
		tr, err := s.invoke(ctx, label, label, flags...)
		if err != nil {
			return err
		}
		got, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(got, want) {
			return fmt.Errorf("%s: output differs from plain Zig (%v)", label, err)
		}
		if label == "c-local" {
			if tr.Summary.Local != 1 || tr.Summary.Remote != 0 || tr.Summary.Pass != 0 {
				return fmt.Errorf("expected client-only C search paths, got %+v", tr.Summary)
			}
			continue
		}
		a, err := tr.solo(s.cfg.Workers[0], "build-obj", "unit0")
		if err != nil {
			return err
		}
		if label == "c-replay" && (!a.Cached || key != a.Key || a.Sent != 0) {
			return fmt.Errorf("expected identical worker hit without upload: %+v", a)
		}
		key = a.Key
	}
	if _, err := os.Stat(filepath.Join(s.project, "support")); !os.IsNotExist(err) {
		return errors.New("fingerprint cache leaked into the project")
	}
	// Missing local headers are ineligible. Compare the compiler's diagnostic.
	if err := os.Remove(filepath.Join(s.project, "value.h")); err != nil {
		return err
	}
	var diagnostic string
	for _, program := range []string{s.zig, s.gust} {
		if program == s.gust {
			args = append([]string{"--trace=json", "zig"}, args...)
		}
		out, err := s.command(ctx, env, program, args...).CombinedOutput()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 || !bytes.Contains(out, []byte("value.h")) {
			return fmt.Errorf("expected missing-header error: %v\n%s", err, out)
		}
		if program == s.zig {
			diagnostic = string(out)
			continue
		}
		tr, err := parse(out)
		if err != nil || tr.Summary.Pass != 1 || len(tr.Retries) != 0 || len(tr.Actions) != 0 || !strings.Contains(string(out), diagnostic) {
			return fmt.Errorf("unexpected missing-header route or diagnostic: %v\n%s", err, out)
		}
	}
	return nil
}
