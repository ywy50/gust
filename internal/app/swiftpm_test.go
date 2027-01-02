package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestInstalledSwiftPM(t *testing.T) {
	swift := os.Getenv("GUST_TEST_SWIFT")
	if swift == "" {
		t.Skip("set GUST_TEST_SWIFT to an installed Swift driver")
	}
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" || !filepath.IsAbs(swift) || filepath.Base(swift) != "swift" {
		t.Fatal("expected the absolute path to swift on Linux x86-64")
	}
	gust := gustBinary(t)
	for _, engine := range []string{"swiftbuild", "native"} {
		t.Run(engine, func(t *testing.T) {
			root := t.TempDir()
			source := filepath.Join("..", "..", "examples", "swift")
			project := filepath.Join(root, "mixed package")
			out := filepath.Join(root, "custom objects")
			if err := os.CopyFS(filepath.Join(project, "Sources"), os.DirFS(filepath.Join(source, "Sources"))); err != nil {
				t.Fatal(err)
			}
			manifest, err := os.ReadFile(filepath.Join(source, "Package.swift"))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(project, "Package.swift"), manifest, 0600); err != nil {
				t.Fatal(err)
			}
			bin := filepath.Dir(swift)
			env := []string{"PATH=" + bin + ":/usr/bin:/bin", "HOME=" + root, "TMPDIR=" + root, "LC_ALL=C.UTF-8",
				"XDG_CACHE_HOME=" + root + "/cache", "GUST_CACHE_DIR=" + root + "/gust", "GUST_WORKERS=-invalid", "GUST_ROUTE=remote"}
			clang := filepath.Join(bin, "clang")
			if engine == "native" {
				clang = "/usr/bin/clang"
				env = append(env, "CC="+clang, "CXX=/usr/bin/clang++", "SWIFT_EXEC="+bin+"/swiftc", "SWIFT_EXEC_MANIFEST="+bin+"/swiftc")
			}
			args := []string{"build", "-v", "-j", "2", "-debug-info-format", "none", "--build-system", engine, "--package-path", project,
				"--scratch-path", out, "-Xcc", "-DFACTOR=2", "-Xcxx", "-DBONUS=2", "-Xswiftc", "-DEXTRA"}
			build := func(wrapped bool, fail bool) map[string][32]byte {
				t.Helper()
				if err := os.RemoveAll(out); err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
				defer cancel()
				exe, argv := swift, args
				if wrapped {
					exe, argv = gust, append([]string{"--trace=json", "swift"}, args...)
				}
				cmd := exec.CommandContext(ctx, exe, argv...)
				cmd.Dir, cmd.Env = root, env
				var stdout, stderr bytes.Buffer
				cmd.Stdout, cmd.Stderr = &stdout, &stderr
				start := time.Now()
				err := cmd.Run()
				if ctx.Err() != nil || cmd.ProcessState == nil {
					t.Fatal("SwiftPM launch", err)
				}
				t.Logf("wrapped=%t broken=%t wall=%s CPU=%s", wrapped, fail, time.Since(start).Round(time.Millisecond),
					(cmd.ProcessState.UserTime() + cmd.ProcessState.SystemTime()).Round(time.Millisecond))
				log := stdout.String() + stderr.String()
				if wrapped {
					line, _, _ := strings.Cut(stderr.String(), "\n")
					var e event
					if json.Unmarshal([]byte(line), &e) != nil || e.Event != "pass" || e.Command != "swift" || e.Reason == "" || e.Worker != "" {
						t.Fatalf("unexpected trace %.300s", line)
					}
				}
				if fail {
					if cmd.ProcessState.ExitCode() != 1 || !strings.Contains(log, "broken_scale_header") {
						t.Fatalf("expected header diagnostic and status 1, got %v: %s", err, log)
					}
					return nil
				}
				if err != nil {
					t.Fatalf("compile: %v: %s", err, log)
				}
				for _, file := range []string{"scale.c", "bonus.cpp"} {
					found := false
					for line := range strings.SplitSeq(log, "\n") {
						if strings.Contains(line, clang+" ") && strings.Contains(line, " -c ") && strings.Contains(line, "/Scale/"+file) {
							found = true
							break
						}
					}
					if !found {
						t.Fatalf("no selected Clang compile for %s", file)
					}
				}
				run := exec.CommandContext(ctx, filepath.Join(out, "debug", "Mixed"))
				run.Dir, run.Env = root, env
				if data, err := run.CombinedOutput(); err != nil || string(data) != "142\n" {
					t.Fatalf("native result %q: %v", data, err)
				}
				return swiftArtifacts(t, out, engine)
			}
			plain := build(false, false)
			got := build(true, false)
			if !maps.Equal(plain, got) {
				for _, path := range slices.Sorted(maps.Keys(plain)) {
					if plain[path] != got[path] {
						t.Errorf("changed artifact %s", path)
					}
				}
				t.Fatalf("plain %d artifacts, Gust %d", len(plain), len(got))
			}
			t.Logf("matched %d artifacts", len(got))
			header := filepath.Join(project, "Sources", "Scale", "include", "Scale.h")
			if err := os.WriteFile(header, []byte("#error broken_scale_header\n"), 0600); err != nil {
				t.Fatal(err)
			}
			build(false, true)
			build(true, true)
		})
	}
}

func swiftArtifacts(t *testing.T, root, engine string) map[string][32]byte {
	t.Helper()
	files := make(map[string][32]byte)
	names := make(map[string]bool)
	err := fs.WalkDir(os.DirFS(root), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		name := entry.Name()
		if !slices.Contains([]string{".o", ".dia", ".d", ".modulemap", ".resp"}, filepath.Ext(name)) &&
			name != "Mixed" && name != "Mixed.swiftmodule" {
			return nil
		}
		data, err := os.ReadFile(filepath.Join(root, path))
		if err == nil {
			names[name] = true
			files[path] = sha256.Sum256(data)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	required := []string{"Mixed", "Mixed.swiftmodule"}
	if engine == "swiftbuild" {
		required = append(required, "scale.o", "bonus.o", "main.o", "Scale.modulemap", "scale.d", "scale.dia")
	} else {
		required = append(required, "scale.c.o", "bonus.cpp.o", "main.swift.o", "module.modulemap", "scale.c.d")
	}
	for _, name := range required {
		if !names[name] {
			t.Errorf("missing %s", name)
		}
	}
	return files
}
