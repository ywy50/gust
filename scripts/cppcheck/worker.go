package main

import (
	"bytes"
	"context"
	_ "embed"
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
	"sync"
	"time"
)

var errNoCCache = errors.New("ccache unavailable")

//go:embed standin.sh
var workerStandIn string

const fixtureProject = `cmake_minimum_required(VERSION 3.20)
project(fixture C CXX ASM)
set(CMAKE_CXX_STANDARD 17)
add_compile_options(-Wall)
add_custom_command(OUTPUT "${CMAKE_BINARY_DIR}/gen/generated.h"
    COMMAND "${CMAKE_COMMAND}" -E copy "${CMAKE_SOURCE_DIR}/generated.in" "${CMAKE_BINARY_DIR}/gen/generated.h")
add_library(parts STATIC plain.c object.cpp split.c native.c noisy.c assembly.S "${CMAKE_BINARY_DIR}/gen/generated.h")
target_include_directories(parts PRIVATE linked "${CMAKE_BINARY_DIR}/gen")
set_source_files_properties(split.c PROPERTIES COMPILE_OPTIONS "-g;-gsplit-dwarf")
set_source_files_properties(native.c PROPERTIES COMPILE_OPTIONS "-O3;-g;-march=native")
add_library(shared_header STATIC precompiled.cpp)
target_precompile_headers(shared_header PRIVATE <vector>)
add_executable(program main.c)
target_link_libraries(program parts)
`

var fixtureFiles = map[string]string{
	"CMakeLists.txt": fixtureProject,
	"generated.in":   "#define GENERATED 7\n",
	"headers/used.h": "#define USED 3\n",
	"plain.c": `#include <stdio.h>
#include "used.h"
#include "generated.h"
#if __has_include("later.h")
#include "later.h"
#else
#define LATER 0
#endif
int plain(void) { return printf("%s", __FILE__) + USED + GENERATED + LATER; }
`,
	"object.cpp":      "#include <map>\n#include <string>\nextern \"C\" int from_cpp() { return std::map<int, std::string>{{1, \"one\"}}.size(); }\n",
	"split.c":         "struct point { int x, y; };\nint split(struct point *p) { return p->x + p->y; }\n",
	"native.c":        "void native(float *a, const float *b) { for (int i = 0; i < 64; i++) a[i] += b[i] * 3; }\n",
	"noisy.c":         "int noisy(int x) { int unused; return x; }\n",
	"assembly.S":      "#include \"used.h\"\n.globl assembly\nassembly: mov $USED, %eax\n ret\n.section .note.GNU-stack,\"\",@progbits\n",
	"precompiled.cpp": "std::vector<int> precompiled() { return {1, 2}; }\n",
	"main.c":          "int plain(void); int from_cpp(void); int assembly(void);\nint main(void) { return plain() == assembly() + from_cpp(); }\n",
}

type workerCheck struct {
	ctx        context.Context
	root, gust string
	generator  string
	settings   []string
}

type compilerEvent struct{ Event, Command, Name, Reason, Worker string }

func checkCompilerEvents(step string, events []compilerEvent, want map[string]string) error {
	seen := make(map[string]string)
	for _, e := range events {
		if e.Name == "cmake_pch.hxx.cxx" || e.Name == "" || e.Event == "unavailable" {
			continue // Precompiled headers and links are local.
		}
		if e.Event == "remote" && e.Worker != "gust-gcc-fixture" {
			return fmt.Errorf("%s: unexpected worker for %s: %q", step, e.Name, e.Worker)
		}
		if _, duplicate := seen[e.Name]; duplicate {
			return fmt.Errorf("%s: duplicate action for %s: %v", step, e.Name, events)
		}
		seen[e.Name] = e.Event
	}
	if !maps.Equal(seen, want) {
		return fmt.Errorf("%s: actions %v, want %v\n%v", step, seen, want, events)
	}
	return nil
}

func checkWorkers(ctx context.Context, gust, part string, out io.Writer) error {
	gust, err := filepath.Abs(gust)
	if err != nil {
		return err
	}
	// The checks are independent. Four at once keep a small machine usable.
	const parallel = 4
	type check struct {
		name string
		run  func() error
	}
	var checks []check
	if part != "nested" {
		for _, generator := range []string{"Ninja", "Unix Makefiles"} {
			checks = append(checks, check{generator + ": parity, replay, edits, new headers, messages, errors, routes and an outage",
				func() error { return checkGenerator(ctx, gust, generator) }})
		}
	}
	if part != "projects" {
		for _, tc := range nestedCases {
			checks = append(checks, check{"Nested: " + tc.name, func() error { return checkNestedCase(ctx, gust, tc) }})
		}
	}
	failed := make([]error, len(checks))
	slots := make(chan struct{}, parallel)
	var running sync.WaitGroup
	for i, c := range checks {
		running.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			if err := c.run(); err != nil {
				failed[i] = fmt.Errorf("%s: %w", c.name, err)
			}
		})
	}
	running.Wait()
	for i, c := range checks {
		result := "PASS"
		if errors.Is(failed[i], errNoCCache) {
			result = "SKIP"
			c.name += " (" + errNoCCache.Error() + ")"
			failed[i] = nil
		} else if failed[i] != nil {
			result = "FAIL"
		}
		fmt.Fprintf(out, "%s  %s\n", result, c.name)
	}
	return errors.Join(failed...)
}

func checkGenerator(ctx context.Context, gust, generator string) error {
	root, err := os.MkdirTemp("", "gust-cpp-workers-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return err
	}
	c := workerCheck{ctx: ctx, root: root, gust: gust, generator: generator}
	for name, text := range fixtureFiles {
		if err := c.write(name, text); err != nil {
			return err
		}
	}
	if err := os.Symlink("headers", filepath.Join(c.root, "a project", "linked")); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(c.root, "sortie"), []byte(workerStandIn), 0700); err != nil {
		return err
	}
	// Gust leaves a header that changed during its scan to the next build.
	time.Sleep(50 * time.Millisecond)

	remote := []string{"assembly.S", "main.c", "native.c", "noisy.c", "object.cpp", "plain.c", "split.c"}
	expect := func(step string, want map[string]string, fail string) error {
		plain, messages, _, err := c.build(false, fail)
		if err != nil {
			return fmt.Errorf("%s: plain build: %w", step, err)
		}
		got, gustMessages, events, err := c.build(true, fail)
		if err != nil {
			return fmt.Errorf("%s: %w", step, err)
		}
		if fail == "" && (!maps.EqualFunc(plain, got, bytes.Equal) || len(got) < 9) {
			for name, data := range plain {
				if !bytes.Equal(data, got[name]) {
					return fmt.Errorf("%s: %s differs from a plain build", step, name)
				}
			}
			return fmt.Errorf("%s: other files than a plain build", step)
		}
		if messages != gustMessages {
			return fmt.Errorf("%s: messages differ\nplain:\n%s\ngust:\n%s", step, messages, gustMessages)
		}
		if want != nil {
			return checkCompilerEvents(step, events, want)
		}
		return nil
	}
	all := func(event string, other ...string) map[string]string {
		m := map[string]string{"precompiled.cpp": "local"}
		for _, name := range remote {
			m[name] = event
		}
		for i := 0; i < len(other); i += 2 {
			m[other[i]] = other[i+1]
		}
		return m
	}
	down := filepath.Join(c.root, "down")
	if err := expect("first build", all("remote"), ""); err != nil {
		return err
	}
	if err := os.WriteFile(down, nil, 0600); err != nil {
		return err
	}
	if err := expect("replay without workers", all("hit"), ""); err != nil {
		return err
	}
	if err := os.Remove(down); err != nil {
		return err
	}
	for _, edit := range []struct{ step, name, text string }{
		{"edited header", "headers/used.h", "#define USED 4\n"},
		{"new tested header", "headers/later.h", "#define LATER 9\n"},
		{"edited generated header", "generated.in", "#define GENERATED 8\n"},
	} {
		if err := c.write(edit.name, edit.text); err != nil {
			return err
		}
		time.Sleep(50 * time.Millisecond)
		want := all("hit", "plain.c", "remote")
		if edit.name == "headers/used.h" {
			want["assembly.S"] = "remote"
		}
		if err := expect(edit.step, want, ""); err != nil {
			return err
		}
	}
	if err := c.write("noisy.c", "int noisy(int x) { return y; }\n"); err != nil {
		return err
	}
	if err := expect("compile error", nil, "undeclared"); err != nil {
		return err
	}
	if err := c.write("noisy.c", "int noisy(int x) { return x + 1; }\n"); err != nil {
		return err
	}
	if err := os.WriteFile(down, nil, 0600); err != nil {
		return err
	}
	if err := expect("outage", all("hit", "noisy.c", "local"), ""); err != nil {
		return err
	}
	if err := expect("replay of a local result", all("hit"), ""); err != nil {
		return err
	}
	if err := os.Remove(down); err != nil {
		return err
	}
	return nil
}

func (c workerCheck) write(name, text string) error {
	path := filepath.Join(c.root, "a project", name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(text), 0600)
}

func (c workerCheck) build(distributed bool, fail string) (map[string][]byte, string, []compilerEvent, error) {
	tree := filepath.Join(c.root, "tree")
	if err := os.RemoveAll(tree); err != nil {
		return nil, "", nil, err
	}
	env := append([]string{"HOME=" + c.root, "PATH=/usr/bin:/bin", "LC_ALL=C.UTF-8", "CCACHE_DISABLE=1",
		"GUST_WORKERS=gust-gcc-fixture", "GUST_SORTIE=" + filepath.Join(c.root, "sortie"), "GUST_ROUTE=remote", "GUST_KEEPALIVE=off",
		"GUST_CONFIG=" + filepath.Join(c.root, "workers.json"), "GUST_CACHE_DIR=" + filepath.Join(c.root, "cache"),
		"FIXTURE_ROOT=" + c.root}, c.settings...)
	run := func(args ...string) (string, error) {
		if distributed {
			args = append([]string{c.gust, "--trace=json"}, args...)
		}
		cmd := exec.CommandContext(c.ctx, args[0], args[1:]...)
		cmd.Env, cmd.Dir, cmd.WaitDelay = env, c.root, 5*time.Second
		log, err := cmd.CombinedOutput()
		return string(log), err
	}
	if log, err := run("cmake", "-S", "a project", "-B", tree, "-G", c.generator, "-DCMAKE_BUILD_TYPE=Release",
		"-DCMAKE_C_COMPILER=/usr/bin/gcc", "-DCMAKE_CXX_COMPILER=/usr/bin/g++"); err != nil {
		return nil, "", nil, fmt.Errorf("configure: %w\n%s", err, log)
	}
	build := []string{"cmake", "--build", tree}
	if distributed && c.generator == "Unix Makefiles" {
		env = append(env, "GUST_LOCAL_JOBS=1", "GUST_WORKER_SLOTS=1")
	} else {
		build = append(build, "--parallel", "2")
	}
	log, err := run(build...)
	if fail != "" {
		if err == nil || !strings.Contains(log, fail) {
			return nil, "", nil, fmt.Errorf("expected a failed build with %q, got %v\n%s", fail, err, log)
		}
	} else if err != nil {
		return nil, "", nil, fmt.Errorf("build: %w\n%s", err, log)
	}
	var events []compilerEvent
	var messages []string
	for line := range strings.SplitSeq(log, "\n") {
		var e compilerEvent
		if json.Unmarshal([]byte(line), &e) == nil && e.Command == "gcc" {
			events = append(events, e)
		} else if strings.Contains(line, "noisy.c:") {
			messages = append(messages, line)
		}
	}
	slices.Sort(messages)
	files := make(map[string][]byte)
	err = filepath.WalkDir(tree, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), "CompilerId") || d.Name() == "CMakeScratch" {
				return filepath.SkipDir
			}
			return nil
		}
		if ext := filepath.Ext(path); ext != ".o" && ext != ".dwo" && ext != ".a" && d.Name() != "program" {
			return nil
		}
		name, err := filepath.Rel(tree, path)
		if err == nil {
			files[name], err = os.ReadFile(path)
		}
		return err
	})
	if err == nil && len(files) == 0 {
		err = errors.New("no build outputs")
	}
	return files, strings.Join(messages, "\n"), events, err
}
