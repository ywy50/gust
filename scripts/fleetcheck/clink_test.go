package main

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"gust/scripts/internal/zigcheck"
)

// TestPortableCLink builds whole programs with C code on a simulated worker.
// The project uses what real C packages use: conditionals, comments, bundled
// headers, a macro include, assembly and a static library.
func TestPortableCLink(t *testing.T) {
	if os.Getenv("GUST_TEST_ZIG") == "" || runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("set GUST_TEST_ZIG on Linux x86-64")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Minute)
	defer cancel()
	compiler, err := executable(os.Getenv("GUST_TEST_ZIG"))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := configuration(false, "gust-1")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := zigcheck.Setup(root, compiler); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	defer func() { t.Log(log.String()) }()
	s := suite{root: root, project: filepath.Join(root, "project"), gust: filepath.Join(root, "gust"), zig: compiler, cfg: cfg, out: &log}
	build := exec.CommandContext(ctx, "go", "build", "-trimpath", "-o", s.gust, "../../cmd/gust")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	write := func(path, body string) {
		t.Helper()
		path = filepath.Join(s.project, path)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const zigRoot = "extern fn run() c_int;\npub fn main() u8 { return if (run() == 0) 0 else 1; }\n"
	write("src/main.c", `/* A comment
   over two lines. */
#include <stdio.h>
#include <stdint.h>
#include "../src/config.h"
#ifdef USER_CONFIG
#  include USER_CONFIG
#endif
#include VALUE_HEADER
#if defined(__has_include) && __has_include("optional.h")
#  include "optional.h"
#endif
#ifndef EXTRA
#define EXTRA 0
#endif
extern int half, archived(void), fromzig(void);
int run(void) { return printf("%d %d %d %d\\n", VALUE + EXTRA, half, archived(), fromzig()) < 0; }
`)
	write("src/config.h", "#if VARIANT == 1\n#define VALUE_HEADER <parts/one.h>\n#else\n#define VALUE_HEADER \"two.h\"\n#endif\n")
	write("include/parts/one.h", "#define VALUE 1\n")
	write("include/two.h", "#define VALUE 2\n")
	write("first/unused.h", "#error unrelated\n")
	write("src/half.S", "#include \"half.h\"\n.data\n.globl half\nhalf: .long HALF\n")
	write("src/half.h", "#define HALF 7\n")
	write("src/extra.zig", zigRoot+"export fn fromzig() c_int { return 9; }\n")
	write("lib/archived.c", "int archived(void) { return 5; }\n")
	plain := func(args ...string) {
		t.Helper()
		env, err := s.environment("plain", false)
		if err != nil {
			t.Fatal(err)
		}
		if out, err := s.command(ctx, env, s.zig, args...).CombinedOutput(); err != nil {
			t.Fatalf("plain Zig: %v: %s", err, out)
		}
	}
	plain("build-lib", "lib/archived.c", "-target", "x86_64-linux-musl", "-OReleaseSmall", "-fstrip", "-femit-bin=lib/libarchived.a", "--cache-dir", "../libcache")
	command := func(mode string) []string {
		return []string{"build-exe", "--cache-dir", ".zig-cache", "-cflags", "-Wall", "-std=gnu11", "-DVARIANT=1", "--", filepath.Join(s.project, "src/main.c"), "-cflags", "--", "src/half.S",
			"lib/libarchived.a", "-O" + mode, "-fstrip", "-target", "x86_64-linux-musl", "-mcpu", "baseline",
			"-isystem", filepath.Join(s.project, "first"), "-Iinclude", "-Mroot=src/extra.zig", "-lc", "--name", "tool", "-femit-bin=tool"}
	}
	output := filepath.Join(s.project, "tool")
	read := func() []byte {
		t.Helper()
		data, err := os.ReadFile(output)
		if err != nil || len(data) == 0 {
			t.Fatal("missing program", err)
		}
		if err := os.Remove(output); err != nil {
			t.Fatal(err)
		}
		return data
	}
	for _, phase := range []struct{ name, mode, file, text, prints string }{
		{"fast", "ReleaseFast", "", "", "1 7 5 9\n"},
		{"small", "ReleaseSmall", "", "", "1 7 5 9\n"},
		{"edit", "ReleaseSmall", "include/parts/one.h", "#define VALUE 11\n", "11 7 5 9\n"},
		{"shadow", "ReleaseSmall", "first/parts/one.h", "#define VALUE 12\n", "12 7 5 9\n"},
		{"optional", "ReleaseSmall", "include/optional.h", "#ifndef EXTRA\n#define EXTRA 100\n#endif\n", "112 7 5 9\n"},
		// stdio.h includes features.h first, so this value wins.
		{"bundled", "ReleaseSmall", "first/features.h", "#include_next <features.h>\n#define EXTRA 200\n", "212 7 5 9\n"},
		{"remove", "ReleaseSmall", "first/parts/one.h", "", "211 7 5 9\n"},
		{"assembly", "ReleaseSmall", "src/half.h", "#define HALF 8\n", "211 8 5 9\n"},
		{"zig", "ReleaseSmall", "src/extra.zig", zigRoot + "export fn fromzig() c_int { return 10; }\n", "211 8 5 10\n"},
	} {
		if phase.text != "" {
			write(phase.file, phase.text)
		} else if phase.file != "" {
			if err := os.Remove(filepath.Join(s.project, phase.file)); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.clean(); err != nil {
			t.Fatal(err)
		}
		plain(command(phase.mode)...)
		if out, err := exec.CommandContext(ctx, output).CombinedOutput(); err != nil || string(out) != phase.prints {
			t.Fatalf("plain %s printed %q: %v", phase.name, out, err)
		}
		want := read()
		for _, cached := range []bool{false, true} {
			if err := s.clean(); err != nil {
				t.Fatal(err)
			}
			tr, err := s.invoke(ctx, phase.name, "candidate", command(phase.mode)...)
			if err != nil || !bytes.Equal(read(), want) {
				t.Fatalf("%s differs from plain Zig: %v", phase.name, err)
			}
			a := tr.Actions["tool"]
			if cached && (a.Event != "hit" || tr.Summary.Pass != 0) {
				t.Fatalf("%s: expected a hit: %+v", phase.name, tr)
			}
			if !cached {
				if _, err := tr.solo("gust-1", "build-exe", "tool"); err != nil || a.Cached {
					t.Fatalf("%s: %v %+v", phase.name, err, tr)
				}
			}
		}
	}
	// Nothing that reached the worker, or came from it, may name the project.
	err = filepath.WalkDir(filepath.Join(root, "homes"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		data, err := os.ReadFile(path)
		if err == nil && bytes.Contains(data, []byte(s.project)) {
			t.Errorf("%s names the client's project directory", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	// Embedding the path of a source keeps the same program on the client.
	write("src/half.h", "#define HALF 7\n")
	main, err := os.ReadFile(filepath.Join(s.project, "src/main.c"))
	if err != nil {
		t.Fatal(err)
	}
	write("src/main.c", string(main)+"const char *where(void) { return __FILE__; }\n")
	tr, err := s.invoke(ctx, "own-path", "candidate", command("ReleaseSmall")...)
	if err != nil || tr.Summary.Local != 1 || tr.Summary.Remote != 0 {
		t.Fatalf("expected a client compile: %+v %v", tr, err)
	}
}
