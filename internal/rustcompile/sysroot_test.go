package rustcompile

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"gust/internal/store"
)

func TestSysrootSelectionAndMounts(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tool := Tool{Bundle: Bundle{Exe: "/tool/bin/rustc", Interpreter: "/lib64/ld-linux-x86-64.so.2",
		Runtime: []Library{{Name: "ld-linux-x86-64.so.2", Path: "/usr/lib/ld-linux-x86-64.so.2"}}}}
	file := func(name, data string) store.File {
		t.Helper()
		f := store.File{Path: name, Hash: store.Sum([]byte(data)), Size: int64(len(data))}
		if err := s.Put(f, strings.NewReader(data)); err != nil {
			t.Fatal(err)
		}
		return f
	}
	tool.Files = []store.File{file("tool/bin/rustc", "compiler"), file("usr/lib/ld-linux-x86-64.so.2", "loader")}
	dir := tool.StdDir()[1:]
	core, std := file(dir+"/libcore.rmeta", "core"), file(dir+"/libstd.rmeta", "standard")
	src := file("tool/project/lib.rs", "pub fn sample() {}")
	other := file(dir+"/liballoc.rmeta", "allocator")
	tool.Standard = []store.File{core, std, other}
	files := []store.File{src, core, std}
	setup := tool.Setup(files)
	if err := setup.Check(); err != nil || !slices.Equal(setup.Preload, files[1:]) || setup.Key() != tool.Key() {
		t.Fatalf("bad selection %+v: %v", setup, err)
	}
	changed := core
	changed.Hash = store.Sum([]byte("edit"))
	for _, bad := range [][]store.File{{changed}, {src}, {std, std}} {
		if err := (Setup{Bundle: tool.Bundle, Preload: bad}).Check(); err == nil {
			t.Fatal("accepted undeclared or duplicate input", bad)
		}
	}
	stage := filepath.Join(t.TempDir(), "stage")
	if err := tool.StageSysroot(s, stage, nil); err != nil || !slices.Equal(tool.Inputs(files), files) {
		t.Fatalf("empty sysroot: %v", err)
	}
	if err := tool.StageSysroot(s, stage, []store.File{changed}); err == nil {
		t.Fatal("staged absent input")
	}
	if err := tool.StageSysroot(s, stage, []store.File{src}); err == nil {
		t.Fatal("accepted input outside the sysroot")
	}
	if err := tool.StageSysroot(s, stage, setup.Preload); err != nil {
		t.Fatal(err)
	}
	for _, different := range [][]store.File{{src, core}, {src, changed, std}, {src, core, std, other}} {
		if !slices.Equal(tool.Inputs(different), different) {
			t.Fatal("reused mismatched sysroot", different)
		}
	}
	if !slices.Equal(tool.Inputs(files), []store.File{src}) {
		t.Fatal("did not reuse matching sysroot")
	}
	tool.ID, tool.Root = tool.Key(), tool.Bundle.Root()
	args := leafArgs()
	args[slices.Index(args, "/src/leaf/lib.rs")] = "/" + src.Path
	// A declared file blocking the mount directory must fail closed.
	block := file("tool/lib", "not a directory")
	a := Action{ToolID: tool.ID, Compiler: tool.Exe, Interpreter: tool.Interpreter, Args: args,
		Dir: "/tool", PackageDir: "/tool", SourceFiles: []string{"/" + src.Path, "/tool/lib"},
		Files: append(slices.Clone(files), block)}
	if _, err := a.Compile(t.Context(), tool, s, "", new(time.Duration)); !errors.Is(err, syscall.ENOTDIR) {
		t.Fatalf("mount collision returned %v", err)
	}
	a.Files, a.SourceFiles = files, a.SourceFiles[:1]
	if _, err := a.Compile(t.Context(), tool, s, "", new(time.Duration)); err == nil {
		t.Fatal("compiled without an installed compiler")
	}
	root := t.TempDir()
	driver := filepath.Join(root, dir, "librustc_driver.so")
	if err := os.MkdirAll(filepath.Dir(driver), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/gust-toolchain/driver", driver); err != nil {
		t.Fatal(err)
	}
	mounts, err := tool.sysroot.mounts(root)
	if err != nil || !slices.Equal(mounts, []string{
		"--ro-bind", filepath.Join(stage, core.Path), "/" + core.Path,
		"--ro-bind", filepath.Join(stage, std.Path), "/" + std.Path,
	}) {
		t.Fatalf("bad file mounts %v, %v", mounts, err)
	}
	if _, err := tool.sysroot.mounts(filepath.Join(root, core.Path)); err == nil {
		t.Fatal("staged beneath a file")
	}
	if err := os.MkdirAll(filepath.Join(root, "collision", core.Path), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := tool.sysroot.mounts(filepath.Join(root, "collision")); err == nil {
		t.Fatal("overwrote existing directory")
	}
	path := filepath.Join(stage, core.Path)
	if err := os.WriteFile(path, []byte("edit"), 0600); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(tool.Inputs(files), files) {
		t.Fatal("accepted same-size corruption in staged sysroot")
	}
}
