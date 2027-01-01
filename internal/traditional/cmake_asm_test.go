package traditional

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"gust/internal/store"
)

func TestCMakeASMChoices(t *testing.T) {
	dir := t.TempDir()
	launcher := filepath.Join(dir, "gust-cc")
	if err := os.WriteFile(launcher, []byte("test"), 0700); err != nil {
		t.Fatal(err)
	}
	const project = "project(mixed LANGUAGES C CXX\n ASM)\n"
	const key = "CMAKE_PROJECT_mixed_INCLUDE"
	const choice = "CMAKE_ASM_COMPILER_LAUNCHER"
	if err := os.WriteFile(filepath.Join(dir, "config.cmake"), []byte("set("+choice+" explicit)"), 0600); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"hooks.cmake":  `set(CMAKE_PROJECT_mixed_INCLUDE custom.cmake CACHE FILEPATH "")`,
		"nested.cmake": `include("${unknown}/settings.cmake")`,
		"safe.cmake":   "set(SAFE ON)",
		"outer.cmake":  `include("${CMAKE_CURRENT_LIST_DIR}/safe.cmake")`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	module := filepath.Join(dir, "asm-"+store.Sum(asmModule)+".cmake")
	var many strings.Builder
	for i := range cmakeFileLimit {
		name := fmt.Sprintf("include%d.cmake", i)
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&many, "include(${CMAKE_SOURCE_DIR}/%s)\n", name)
	}
	for _, tc := range []struct {
		name, body string
		args, env  []string
		want       bool
	}{
		{"default", project, nil, nil, true},
		{"reused", project, []string{"-GNinja"}, nil, true},
		{"env", project, nil, []string{choice + "="}, false},
		{"typed", project, []string{"-D", choice + ":STRING=custom"}, nil, false},
		{"empty", project, []string{"-D" + choice + "="}, nil, false},
		{"project-hook", project, []string{"-D" + key + "=user.cmake"}, nil, false},
		{"global-hook", project, nil, []string{"CMAKE_PROJECT_INCLUDE=user.cmake"}, false},
		{"local-include", project + "include(config.cmake)", nil, nil, false},
		{"source-root-hook", "include(\"${CMAKE_SOURCE_DIR}/hooks.cmake\")\n" + project, nil, nil, false},
		{"source-root-safe", "include(${CMAKE_SOURCE_DIR}/safe.cmake)\n" + project, nil, nil, true},
		{"nested-root-safe", "include(outer.cmake)\ninclude(safe.cmake)\n" + project, nil, nil, true},
		{"unresolved-path", "include(\"${unknown}/hooks.cmake\")\n" + project, nil, nil, false},
		{"unresolved-segment", "include(\"${CMAKE_CURRENT_LIST_DIR}/${unknown}/../safe.cmake\")\n" + project, nil, nil, false},
		{"unresolved-file", "include(${hooks})\n" + project, nil, nil, false},
		{"unresolved-module", "include(CustomHooks)\n" + project, nil, nil, false},
		{"nested-unresolved", "include(nested.cmake)\n" + project, nil, nil, false},
		{"missing-before", "include(missing.cmake OPTIONAL)\n" + project, nil, nil, false},
		{"too-many-before", many.String() + project, nil, nil, false},
		{"unresolved-after", project + "include(${hooks})", nil, nil, true},
		{"target-launcher", project + "set_property(TARGET t PROPERTY ASM_COMPILER_LAUNCHER custom)", nil, nil, false},
		{"project-rule", project + "set(CMAKE_ASM_COMPILE_OBJECT custom)", nil, nil, false},
		{"C-only", "project(mixed C)", nil, nil, false},
		{"dialect", "project(mixed C ASM_NASM)", nil, nil, false},
		{"unparsed", "project(${name} C ASM)", nil, nil, false},
		{"wrapper", project, nil, nil, false},
		{"toolchain", project, []string{"--toolchain=custom"}, nil, false},
		{"toolchain-file", project, []string{"-DCMAKE_TOOLCHAIN_FILE=custom"}, nil, false},
		{"cache-script", project, []string{"-C", "initial.cmake"}, nil, false},
		{"preset", project, []string{"--preset", "choice"}, nil, false},
		{"other-generator", project, []string{"-G", "Ninja Multi-Config"}, nil, false},
		{"existing", project, nil, nil, false},
		{"cannot-stage", project, nil, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(dir, "CMakeLists.txt"), []byte(tc.body), 0600); err != nil {
				t.Fatal(err)
			}
			opts := Options{CPPLauncher: "/worker"}
			switch tc.name {
			case "wrapper":
				opts.CPPLauncher = ""
			case "existing":
				cache := filepath.Join(dir, "build", "CMakeCache.txt")
				if err := os.MkdirAll(filepath.Dir(cache), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(cache, []byte(key+":FILEPATH=existing\n"), 0600); err != nil {
					t.Fatal(err)
				}
				defer os.Remove(cache)
			case "cannot-stage":
				if err := os.Remove(module); err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
				if err := os.Mkdir(module, 0700); err != nil {
					t.Fatal(err)
				}
				defer os.Remove(module)
			}
			args := append([]string{"-S.", "-Bbuild"}, tc.args...)
			cmd := exec.Command("cmake", args...)
			cmd.Dir, cmd.Env = dir, append([]string{"PATH=/usr/bin"}, tc.env...)
			configureCMake(cmd, args, launcher, opts)
			want := args
			if tc.want {
				want = append(slices.Clone(args), "-D"+key+":FILEPATH="+module)
			}
			if !slices.Equal(cmd.Args[1:], want) {
				t.Fatalf("arguments %q, want %q", cmd.Args[1:], want)
			}
			if strings.HasPrefix(tc.name, "unresolved") && (!slices.Contains(cmd.Env, cmakeC+"="+launcher) || !slices.Contains(cmd.Env, cmakeCXX+"="+launcher)) {
				t.Fatal("ASM decision changed C or C++ launcher defaults")
			}
		})
	}
}

func TestCMakeASMReal(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("native Linux amd64 assembly fixture")
	}
	for _, exe := range []string{"cmake", "ninja", "/usr/bin/gcc"} {
		if _, err := exec.LookPath(exe); err != nil {
			t.Skip(err)
		}
	}
	dir := t.TempDir()
	t.Setenv("GUST_CACHE_DIR", filepath.Join(dir, "cache with spaces"))
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write("entry.S", "nop\n")
	write("record", "#!/bin/sh\necho invoked >> \"$CALLS\"\nexec \"$@\"\n")
	const project = "cmake_minimum_required(VERSION 3.19)\nproject(mixed ASM)\nadd_library(parts OBJECT entry.S)\n"
	log := filepath.Join(dir, "calls")
	backend := compiler{program: filepath.Join(dir, "record")}
	run := func(t *testing.T, gust bool, args ...string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "cmake", args...)
		cmd.Dir, cmd.Env = dir, []string{"PATH=/usr/bin:/bin", "HOME=" + dir, "CALLS=" + log}
		if gust {
			backend.cmake(cmd, args, Options{CPPLauncher: backend.program})
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("cmake %q: %v\n%s", args, err, out)
		}
	}
	write("hooks.cmake", `set(CMAKE_PROJECT_mixed_INCLUDE "${CMAKE_SOURCE_DIR}/required.cmake" CACHE FILEPATH "")`)
	write("required.cmake", "set(required_hook_loaded ON)\n")
	for _, tc := range []struct{ name, include string }{
		{"root-hook", `include("${CMAKE_SOURCE_DIR}/hooks.cmake")`},
		{"dynamic-hook", `set(hooks "${CMAKE_SOURCE_DIR}/hooks.cmake")
include("${hooks}")`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			write("CMakeLists.txt", "cmake_minimum_required(VERSION 3.19)\n"+tc.include+`
project(mixed C ASM)
if(NOT required_hook_loaded)
  message(FATAL_ERROR "required project hook was shadowed")
endif()
`)
			run(t, true, "-S.", "-B", tc.name, "-GNinja")
		})
	}
	for _, tc := range []struct{ dir, suffix, option string }{
		{"new", "", ""},
		{"unsupported", "", "-DCMAKE_SYSTEM_NAME=Generic"},
		{"explicit", "", "-DCMAKE_ASM_COMPILER_LAUNCHER="},
		{"target", "set(lang ASM)\nset_property(TARGET parts PROPERTY ${lang}_COMPILER_LAUNCHER custom)\n", ""},
	} {
		write("CMakeLists.txt", project+tc.suffix)
		args := []string{"-S.", "-B", tc.dir, "-GNinja", "-DCMAKE_ASM_COMPILER=/usr/bin/gcc"}
		if tc.option != "" {
			args = append(args, tc.option)
		}
		run(t, true, args...)
		for _, gust := range []bool{true, false} {
			write("calls", "")
			run(t, gust, "--build", tc.dir, "--parallel", "1", "--clean-first")
			run(t, gust, "--build", tc.dir, "--parallel", "1")
			calls, err := os.ReadFile(log)
			want := 0
			if gust && tc.dir == "new" {
				want = 1
			}
			if err != nil || strings.Count(string(calls), "invoked") != want {
				t.Fatalf("tree=%s gust=%t calls=%q err=%v", tc.dir, gust, calls, err)
			}
		}
	}
}
