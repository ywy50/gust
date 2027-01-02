package zig

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"gust/internal/store"
)

func TestSharedLinkIdentity(t *testing.T) {
	dir := scratch(t)
	const (
		lib = ".zig-cache/o/abc/libname.so.1.98.0"
		elf = "\x7fELF\x02\x01\x01\x00"
		rp  = "$ORIGIN/../lib"
	)
	put(t, dir, "main.zig", "")
	put(t, dir, "liba.a", "!<arch>\n")
	put(t, dir, "file.o", elf)
	put(t, dir, lib, elf+"v1")
	put(t, dir, "libother.so", elf)
	put(t, dir, "source.c", "")
	args := []string{"build-exe", "main.zig", "source.c", "liba.a", "file.o", lib, "-rpath", rp, "-rpath", ".zig-cache/o/abc", "--name", "consumer"}
	plan := func(args ...string) Plan {
		t.Helper()
		p, err := foreignPlan(t, dir, args...)
		if err != nil || !p.Local() || p.Foreign == nil || p.CLibrary != "" {
			t.Fatalf("expected local shared link: %+v %v", p, err)
		}
		return p
	}
	p := plan(args...)
	if !slices.Equal(p.Args, args) || len(p.Files) != 4 || p.Files[0].Path != lib || p.Files[1].Path != "file.o" ||
		p.Files[2].Path != "liba.a" || p.Files[3].Path != "main.zig" || p.Name != "consumer" || p.VerifySources(dir) != nil ||
		!slices.Contains(p.Foreign.Inputs, filepath.Join(dir, "source.c")) {
		t.Fatalf("changed shared link: %+v", p)
	}
	if err := new(Sources).CheckCLibrary(Tool{}, p.Action); err == nil {
		t.Fatal("worker accepted a local shared link")
	}
	if p.Key() != plan(args...).Key() {
		t.Fatal("unstable shared link key")
	}
	other := slices.Clone(args)
	other[7], other[9] = other[9], other[7]
	for _, variant := range [][]string{
		other, append(slices.Clone(args), "-rpath", "/usr/local/lib"), append(slices.Clone(args), "--cache-dir", "other"),
	} {
		if p.Key() == plan(variant...).Key() {
			t.Fatalf("ignored runtime path or cache root %q", variant)
		}
	}
	for _, file := range []string{lib, "libother.so"} {
		plan("build-exe", "main.zig", file, "-rpath", rp)
	}
	plan("build-exe", "main.zig", lib)
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	facts, err := observed(t, p, "ld.lld -rpath "+rp+" "+lib+"\n", "main.zig")
	if err != nil {
		t.Fatal(err)
	}
	put(t, dir, "out/consumer", "linked")
	files, err := s.Capture(filepath.Join(dir, "out"))
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Remember(s, facts, store.Result{Files: files}); err != nil {
		t.Fatal(err)
	}
	hit, ok := plan(args...).Recall(s)
	if !ok {
		t.Fatal("shared link not recalled")
	}
	info, err := os.Stat(filepath.Join(dir, lib))
	if err != nil {
		t.Fatal(err)
	}
	put(t, dir, lib, elf+"v2")
	if err := os.Chtimes(filepath.Join(dir, lib), info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if _, ok := p.Recall(s); ok || p.VerifySources(dir) == nil || p.Key() == plan(args...).Key() {
		t.Fatal("missed same-size library replacement under Zig's cache")
	}
	if err := os.Remove(filepath.Join(dir, lib)); err != nil {
		t.Fatal(err)
	}
	if _, ok := p.Recall(s); ok || p.VerifySources(dir) == nil {
		t.Fatal("recalled missing library")
	}
	put(t, dir, lib, elf+"v1")
	if restored, ok := plan(args...).Recall(s); !ok || restored != hit {
		t.Fatal("lost prior link after restoring input bytes")
	}
}

func TestSharedLinkFallback(t *testing.T) {
	dir := scratch(t)
	put(t, dir, "main.zig", "")
	put(t, dir, "a.so.1", "\x7fELF\x02\x01\x01\x00")
	put(t, dir, "script.so.1", "INPUT ( a.so.1 )")
	put(t, dir, "thin.a", "!<thin>\n")
	if err := os.Symlink("a.so.1", filepath.Join(dir, "alias.so")); err != nil {
		t.Fatal(err)
	}
	if binaryInput(filepath.Join(dir, "missing")) {
		t.Fatal("nonexistent linker input")
	}
	for _, opts := range [][]string{
		{"a.so.1", "-rpath"}, {"a.so.1", "-rpath", ""}, {"a.so.1", "-rpath", "@file"},
		{"a.so.1", "-rpath", "-lc"}, {"a.so.1", "-rpath", "\xff"}, {"a.so.1", "-rpath", "dir\narg"},
		{"a.so.1", "-rpath", "one two"}, {"a.so.1", "-rpath", "dir\x00extra"}, {"a.so.1", "-target", "aarch64-macos"},
		{"script.so.1"}, {"a.so.1", "thin.a"}, {"a.so.1", "-fallow-so-scripts"}, {"alias.so", "-rpath", "."},
		{"-lc", "-rpath", "."}, {"../lib.so.1"}, {"missing.so.1"}, {"/bin/external.so.1"}, {"dir/../a.so.1"},
		{"a.so.1", "--name", "-target"},
	} {
		if _, err := foreignPlan(t, dir, append([]string{"build-exe", "main.zig"}, opts...)...); err == nil {
			t.Fatalf("cached unverifiable link %q", opts)
		}
	}
	if _, err := foreignPlan(t, dir, "build-obj", "main.zig", "a.so.1"); err == nil {
		t.Fatal("accepted a non-link action")
	}
	if _, err := foreignPlan(t, dir, "run", "main.zig", "a.so.1", "-rpath", "$ORIGIN/../../.."); err == nil {
		t.Fatal("changed the loader origin of zig run")
	}
	for _, name := range []string{"a.so.bad", "a.so.", "a.so..2", "a.so.1beta", "a.so.1.bak", "a.so.1.dir/app", "-l.so.1", "@a.so.1"} {
		if foreignFile(name) {
			t.Fatalf("misclassified shared object %q", name)
		}
	}
}
