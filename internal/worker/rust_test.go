package worker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gust/internal/rustcompile"
	"gust/internal/store"
)

func TestRustLinkSlotBudget(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	s := testStore(t)
	dir, err := lockDir(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"off", "thin", "fat"} {
		want := 2
		if mode == "off" {
			want = 1
		}
		p, err := rustcompile.Parse([]string{"--crate-name", "app", "src/main.rs", "--crate-type", "bin",
			"--error-format=json", "--json=artifacts", "--emit=dep-info,link", "-C", "lto=" + mode, "--out-dir", "/target/deps"})
		if err != nil || p.WorkerSlots() != want {
			t.Fatalf("lto=%s slots=%d, expected %d: %v", mode, p.WorkerSlots(), want, err)
		}
		_, err = withCompileSlots(ctx, s, p.WorkerSlots(), func() (store.Result, error) {
			held := 0
			for i := range compileSlots() {
				f, err := tryLock(filepath.Join(dir, fmt.Sprintf("compile-%d", i)))
				if err != nil {
					return store.Result{}, err
				}
				if f == nil {
					held++
				} else {
					f.Close()
				}
			}
			if held != min(want, compileSlots()) {
				t.Fatalf("lto=%s reserved %d compiler slots", mode, held)
			}
			if held > 1 {
				heavy, err := tryLock(filepath.Join(dir, "compile-heavy"))
				if err != nil || heavy != nil {
					t.Fatal("a second LTO link could take a partial reservation", err)
				}
			}
			return store.Result{}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestRustCompilerAndSysrootOneUpload(t *testing.T) {
	if _, err := os.Stat("/usr/bin/bwrap"); err != nil {
		t.Skip("worker needs Bubblewrap")
	}
	s, client := testStore(t), testStore(t)
	root := t.TempDir()
	file := func(rel string) store.File {
		t.Helper()
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(rel), 0600); err != nil {
			t.Fatal(err)
		}
		return artifact(path[1:], rel)
	}
	exe, loader := file("bin/rustc"), file("lib/ld-linux-x86-64.so.2")
	b := rustcompile.Bundle{Exe: "/" + exe.Path, Interpreter: "/lib64/ld-linux-x86-64.so.2",
		Runtime: []rustcompile.Library{{Name: "ld-linux-x86-64.so.2", Path: "/" + loader.Path}}, Files: []store.File{exe, loader}}
	std := "lib/rustlib/" + rustcompile.Host + "/lib/"
	first, second := file(std+"libcore.rmeta"), file(std+"libstd.rmeta")
	b.Standard = []store.File{first, second}
	src := file("project/src/lib.rs")
	h := Hello{Protocol: Protocol, Version: rustcompile.Version, ToolID: b.Key(), Compiler: "rustc"}
	prepare := func(selected store.File, want int64) {
		t.Helper()
		c := pair(t, s, h)
		if err := c.PrepareRust(client, h.ToolID, b, []store.File{selected, src}); err != nil {
			t.Fatal(err)
		}
		if got := c.setup.ToolSent; got != want || !validBlob(s, selected) {
			t.Fatalf("sent %d bytes, wanted %d of declared tool inputs", got, want)
		}
		before := c.outBytes()
		if err := c.PrepareRust(client, h.ToolID, b, []store.File{second}); err != nil || c.outBytes() != before {
			t.Fatalf("repeated setup exchanged more data: %v", err)
		}
	}
	prepare(first, exe.Size+loader.Size+first.Size)
	if s.Has(second) || s.Has(src) {
		t.Fatal("uploaded unrelated standard library or source at setup")
	}
	prepare(first, 0)
	prepare(second, second.Size)
	a := rustcompile.Action{ToolID: h.ToolID, Toolchain: &b, Compiler: b.Exe, Interpreter: b.Interpreter,
		PackageDir: root + "/project", Dir: root + "/project", Files: []store.File{src, first},
		SourceFiles: []string{"/" + src.Path},
		Args: []string{"--crate-name", "leaf", "src/lib.rs", "--crate-type", "lib",
			"--error-format=json", "--json=artifacts", "--emit=dep-info,link",
			"-C", "extra-filename=-abc", "--out-dir", root + "/target/deps"}}
	// The fake compiler cannot execute. The declared crate input should still
	// reach the worker and failure must never publish an action.
	if _, err := pair(t, s, h).SubmitRust(client, a, nil); !errors.Is(err, ErrAction) || !s.Has(src) {
		t.Fatalf("unexpected failure for unusable compiler: %v", err)
	}
	if _, hit := s.Lookup(a.Key()); hit {
		t.Fatal("failed compiler created an action")
	}
	if err := os.WriteFile(s.Blob(second.Hash), []byte(strings.Repeat("x", int(second.Size))), 0600); err != nil {
		t.Fatal(err)
	}
	prepare(second, second.Size)
	bad := b
	bad.Standard = []store.File{artifact(std+strings.Repeat("a", 300), "broken")}
	bad.Standard[0].Path = root[1:] + "/" + bad.Standard[0].Path
	if err := s.Put(bad.Standard[0], strings.NewReader("broken")); err != nil {
		t.Fatal(err)
	}
	h.ToolID = bad.Key()
	if err := pair(t, s, h).PrepareRust(client, h.ToolID, bad, bad.Standard); err == nil {
		t.Fatal("accepted impossible mount path")
	}
	h.ToolID = b.Key()
	if err := os.RemoveAll(filepath.Join(s.Dir, "tmp")); err != nil {
		t.Fatal(err)
	}
	if err := pair(t, s, h).PrepareRust(client, h.ToolID, b, []store.File{first}); err == nil {
		t.Fatal("continued without private scratch space")
	}
	staged := filepath.Join(s.Dir, "rust-tools", h.ToolID, exe.Path)
	original, err := os.ReadFile(staged)
	if err != nil {
		t.Fatal(err)
	}
	changed := bytes.Clone(original)
	changed[0] ^= 0xff
	if err := os.WriteFile(staged, changed, 0700); err != nil {
		t.Fatal(err)
	}
	if err := pair(t, s, h).PrepareRust(client, h.ToolID, b, []store.File{first}); err == nil || !strings.Contains(err.Error(), "staged Rust toolchain changed") {
		t.Fatal("continued with a same-size compiler replacement", err)
	}
	if err := os.WriteFile(staged, original, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(staged); err != nil {
		t.Fatal(err)
	}
	if err := pair(t, s, h).PrepareRust(client, h.ToolID, b, []store.File{first}); err == nil || !strings.Contains(err.Error(), "installed Rust toolchain file changed") {
		t.Fatal("continued with a missing compiler", err)
	}
}
