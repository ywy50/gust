package traditional

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const cLauncher = "CMAKE_C_COMPILER_LAUNCHER"
const cxxLauncher = "CMAKE_CXX_COMPILER_LAUNCHER"

func TestCMakeDefaults(t *testing.T) {
	dir := t.TempDir()
	launcher := filepath.Join(dir, "cache space", "gust-cc")
	if err := os.MkdirAll(filepath.Dir(launcher), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(launcher, []byte("#!/bin/sh\nexec \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name           string
		args, env      []string
		wantC, wantCXX bool
	}{
		{"source+build", []string{"-S", "source dir", "-Bbuild", "-G", "Ninja"}, nil, true, true},
		{"positional", []string{".."}, nil, true, true},
		{"fresh", []string{"--fresh", "-S.", "-B", ".build"}, nil, true, true},
		{"params", []string{"-DCMAKE_C_FLAGS=-O3 -DDEBUG", "-D", "ENABLE=ON", "."}, nil, true, true},
		{"preset", []string{"--preset", "release"}, nil, true, true},
		{"env", []string{"."}, []string{cLauncher + "=ccache"}, false, true},
		{"env-empty", []string{"."}, []string{cxxLauncher + "="}, true, false},
		{"define", []string{"-D" + cLauncher + "=other", "."}, nil, false, true},
		{"typed", []string{"-D", cxxLauncher + ":STRING=other;--flag", "."}, nil, true, false},
		{"explicit-empty", []string{"-D" + cLauncher + "=", "-D" + cxxLauncher + ":FILEPATH=", "."}, nil, false, false},
		{"build", []string{"--build", "out", "--parallel", "2", "--", "-k"}, nil, false, false},
		{"build-preset", []string{"--build", "--preset", "release"}, nil, false, false},
		{"script", []string{"-D", "foo=bar", "-P", "project.cmake"}, nil, false, false},
		{"script-joined", []string{"-Pproject.cmake"}, nil, false, false},
		{"command", []string{"-E", "env", "CC=clang", "true"}, nil, false, false},
		{"install", []string{"--install", "out"}, nil, false, false},
		{"workflow", []string{"--workflow", "--preset", "test"}, nil, false, false},
		{"view", []string{"-N", "-LAH", "."}, nil, false, false},
		{"list-presets", []string{"--list-presets=configure"}, nil, false, false},
		{"help", []string{"--help-command", "project"}, nil, false, false},
		{"version", []string{"--version"}, nil, false, false},
		{"remove", []string{"-U", "CMAKE_*_COMPILER_LAUNCHER"}, nil, false, false},
		{"unsupported-generator", []string{"-G", "Xcode", "-S", "src"}, nil, false, false},
		{"unsupported-env-generator", []string{"-S", "src"}, []string{"CMAKE_GENERATOR=Xcode"}, false, false},
		{"generator-flag-wins", []string{"-GNinja", "-S", "src"}, []string{"CMAKE_GENERATOR=Xcode"}, true, true},
		{"alternate-project-file", []string{"--project-file", "other.cmake", "-S", "src"}, nil, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command("/bin/cmake", tc.args...)
			cmd.Dir = dir
			cmd.Env = append([]string{"PATH=/original", "GUST_INTERNAL_TRAD_C=ccache", "CC=/toolchain/cc", "CXX=/toolchain/c++"}, tc.env...)
			origArgs, origEnv := slices.Clone(cmd.Args), slices.Clone(cmd.Env)
			configureCMake(cmd, tc.args, launcher, Options{})
			if !slices.Equal(cmd.Args, origArgs) || cmd.Path != "/bin/cmake" {
				t.Fatalf("changed invocation to %q", cmd.Args)
			}
			for _, kv := range origEnv {
				if !slices.Contains(cmd.Env, kv) {
					t.Fatalf("overrode %q", kv)
				}
			}
			want := len(origEnv)
			for key, added := range map[string]bool{cLauncher: tc.wantC, cxxLauncher: tc.wantCXX} {
				if added {
					want++
				}
				if slices.Contains(cmd.Env, key+"="+launcher) != added {
					t.Fatalf("wrong launcher defaults %q", cmd.Env)
				}
			}
			if len(cmd.Env) != want {
				t.Fatalf("unexpected environment %q", cmd.Env)
			}
		})
	}
}

func TestCMakeOnlyStableLauncher(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"", "relative/path", dir, filepath.Join(dir, "missing"), filepath.Join(dir, "split;path"), filepath.Join(dir, "$<IF:bad>")} {
		if strings.ContainsAny(name, ";$") {
			if err := os.WriteFile(name, []byte("unused"), 0700); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command("cmake", "-S.", "-Bbuild")
		cmd.Env = []string{"PATH=/limited"}
		configureCMake(cmd, cmd.Args[1:], name, Options{})
		if len(cmd.Env) != 1 {
			t.Fatalf("accepted unsafe launcher %q", name)
		}
	}
}

func TestCMakeReal(t *testing.T) {
	tools := make(map[string]string)
	for _, tool := range []string{"cmake", "cc", "c++"} {
		path, err := exec.LookPath(tool)
		if err != nil {
			t.Skipf("%s unavailable", tool)
		}
		tools[tool] = path
	}
	version, err := exec.CommandContext(t.Context(), tools["cmake"], "--version").Output()
	if err != nil {
		t.Fatal(err)
	}
	var major, minor int
	if _, err := fmt.Sscanf(string(version), "cmake version %d.%d", &major, &minor); err != nil {
		t.Fatal(err)
	}
	if major < 3 || major == 3 && minor < 17 {
		t.Skip("CMake compiler launcher defaults require 3.17")
	}
	for _, generator := range []string{"Ninja", "Unix Makefiles"} {
		t.Run(generator, func(t *testing.T) {
			tool := "ninja"
			if generator == "Unix Makefiles" {
				tool = "make"
			}
			if _, err := exec.LookPath(tool); err != nil {
				t.Skipf("%s unavailable", tool)
			}
			dir := t.TempDir()
			log := filepath.Join(dir, "calls")
			write := func(name, data string, mode os.FileMode) string {
				p := filepath.Join(dir, name)
				if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(data), mode); err != nil {
					t.Fatal(err)
				}
				return p
			}
			body := `#!/bin/sh
set -eu
case "$1" in /*) ;; *) exit 81 ;; esac
printf '%s\n' "${0##*/}" >> "$CALLS"
exec "$@"
`
			cache := filepath.Join(dir, "stable path")
			t.Setenv("GUST_CACHE_DIR", cache)
			backend := compiler{program: write("tools/record-cc", body, 0700), label: "test"}
			custom := write("custom path/user-cc", body, 0700)
			write("project/x.c", "int first(void){return 1;}\n", 0600)
			write("project/y.cpp", "int second(){return 2;}\n", 0600)
			project := `cmake_minimum_required(VERSION 3.17)
project(demo LANGUAGES C CXX)
add_library(demo OBJECT x.c y.cpp)
`
			write("project/CMakeLists.txt", project, 0600)
			run := func(gust bool, args ...string) {
				t.Helper()
				ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, tools["cmake"], args...)
				cmd.Dir = dir
				cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "CALLS=" + log, "CC=" + tools["cc"], "CXX=" + tools["c++"], "LC_ALL=C"}
				if gust {
					backend.cmake(cmd, args, Options{})
				}
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("cmake %q failed: %v\n%s", args, err, out)
				}
			}
			checkBuild := func(gust bool, build string, want ...string) {
				t.Helper()
				if err := os.WriteFile(log, nil, 0600); err != nil {
					t.Fatal(err)
				}
				run(gust, "--build", build, "--clean-first", "--parallel", "2")
				contents, err := os.ReadFile(log)
				if err != nil {
					t.Fatal(err)
				}
				got := strings.Fields(string(contents))
				slices.Sort(got)
				slices.Sort(want)
				if !slices.Equal(got, want) {
					t.Fatalf("build=%s gust=%t got %q, expected %q", build, gust, got, want)
				}
			}
			run(true, "-S", "project", "-B", "new tree", "-G", generator)
			entries, err := os.ReadFile(filepath.Join(dir, "new tree", "CMakeCache.txt"))
			if err != nil {
				t.Fatal(err)
			}
			for _, key := range []string{cLauncher, cxxLauncher} {
				_, tail, ok := strings.Cut(string(entries), key+":STRING=")
				path, _, _ := strings.Cut(tail, "\n")
				if !ok || !strings.HasPrefix(path, cache+string(filepath.Separator)) || filepath.Base(path) != "gust-cc" {
					t.Fatalf("expected stable launcher at %s, got %q", key, path)
				}
			}
			checkBuild(true, "new tree", "record-cc", "record-cc")
			checkBuild(false, "new tree")
			run(false, "-S", "project", "-B", "old", "-G", generator)
			checkBuild(true, "old")
			run(true, "-S", "project", "-B", "old")
			checkBuild(true, "old", "record-cc", "record-cc")
			run(true, "-S", "project", "-B", "choice", "-G", generator, "-D"+cLauncher+":STRING="+custom, "-D", cxxLauncher+"=")
			checkBuild(true, "choice", "user-cc")
			run(true, "-S", "project", "-B", "choice")
			checkBuild(true, "choice", "user-cc")
			if major > 3 || minor >= 21 {
				preset := fmt.Sprintf(`{
 "version": 3,
 "configurePresets": [{
  "name": "choice",
  "generator": %q,
  "binaryDir": "${sourceDir}/../preset-tree",
  "cacheVariables": {"CMAKE_C_COMPILER_LAUNCHER": %q}
 }]
}`, generator, custom)
				path := write("project/CMakePresets.json", preset, 0600)
				run(true, "-S", "project", "--preset=choice")
				checkBuild(true, "preset-tree", "user-cc", "record-cc")
				if got, err := os.ReadFile(path); err != nil || string(got) != preset {
					t.Fatal("changed preset", err)
				}
			}
			write("project/CMakeLists.txt", project+"set_property(TARGET demo PROPERTY C_COMPILER_LAUNCHER "+strconv.Quote(custom)+")\n", 0600)
			run(true, "-S", "project", "-B", "project-choice", "-G", generator)
			checkBuild(true, "project-choice", "record-cc", "user-cc")
			decl := fmt.Sprintf("set(CMAKE_CXX_COMPILER_LAUNCHER %q CACHE STRING \"configured by project\")\n", custom)
			write("project/CMakeLists.txt", strings.Replace(project, "add_library(", decl+"add_library(", 1), 0600)
			run(true, "project", "-B", "project-cache", "-G", generator)
			checkBuild(true, "project-cache", "record-cc", "user-cc")
			// CMake treats the environment default as a cache entry in project().
			// A later included set(... CACHE ...) must retain the project's choice.
			write("project/CMakeLists.txt", strings.Replace(project, "add_library(", "include(local.cmake)\nadd_library(", 1), 0600)
			write("project/local.cmake", `include("${CMAKE_CURRENT_LIST_DIR}/cmake/launchers.cmake")`, 0600)
			write("project/cmake/launchers.cmake", strings.Replace(decl, "CXX_COMPILER", "C_COMPILER", 1), 0600)
			run(true, "-Sproject", "-B", "included-cache", "-G", generator)
			checkBuild(true, "included-cache", "record-cc", "user-cc")
		})
	}
}

func TestCMakeIncludeBoundaries(t *testing.T) {
	project := t.TempDir()
	put := func(name, data string) {
		t.Helper()
		path := filepath.Join(project, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put("module/a.cmake", `include("${CMAKE_CURRENT_LIST_DIR}/nested launcher.cmake")`)
	put("module/nested launcher.cmake", `include(module/a.cmake)
set(CMAKE_C_COMPILER_LAUNCHER project CACHE STRING "")`)
	put("dynamic.cmake", `set(CMAKE_${lang}_COMPILER_LAUNCHER project CACHE STRING "")`)
	put("unused.cmake", `set(CMAKE_CXX_COMPILER_LAUNCHER unreferenced)`)
	put("optional.cmake", `if(USE_CCACHE)
set(CMAKE_C_COMPILER_LAUNCHER ccache)
set(CMAKE_CXX_COMPILER_LAUNCHER ccache)
endif()`)
	put("too-big.cmake", strings.Repeat(" ", 1<<20))
	for _, tc := range []struct {
		name, body     string
		skipC, skipCXX bool
	}{
		{"builtin", strings.Repeat("include(FetchContent)\n", 70), false, false},
		{"missing", `include(missing.cmake OPTIONAL)`, false, false},
		{"comment", `# include(unused.cmake)`, false, false},
		{"nested-cycle", `INCLUDE (
  "${CMAKE_CURRENT_SOURCE_DIR}/module/a.cmake"
)`, true, false},
		{"optional", `include(optional.cmake)`, false, false},
		{"dynamic-launcher", `include(dynamic.cmake)`, true, true},
		{"bounded", `include(too-big.cmake)`, true, true},
		{"many", strings.Repeat("include(a.cmake)\n", 65), true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			put("CMakeLists.txt", tc.body)
			skip := map[string]bool{}
			cmakeProjectChoices(project, skip, &cmakeASM{})
			if skip[cLauncher] != tc.skipC || skip[cxxLauncher] != tc.skipCXX {
				t.Fatal(skip)
			}
		})
	}
}
