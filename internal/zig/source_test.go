package zig

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestModuleBoundaries(t *testing.T) {
	dir := scratch(t)
	put(t, dir, "outside.txt", "outside module")
	put(t, dir, "outside.zig", "pub const x = 1;")
	put(t, dir, "src/data.txt", "allowed")
	put(t, dir, "src/nested/read.zig", `pub const bytes = @embedFile("../data.txt");`)
	put(t, dir, "src/main.zig", `const sub = @import("nested/read.zig");`)
	plan := func() (Plan, error) {
		return PlanCompile(Tool{}, "zig", dir, []string{"build-obj", filepath.Join(dir, "src/main.zig")}, false)
	}
	p, err := plan()
	var files []string
	for _, f := range p.Files {
		files = append(files, f.Path)
	}
	if err != nil || !slices.Equal(files, []string{"src/data.txt", "src/main.zig", "src/nested/read.zig"}) {
		t.Fatalf("nested parent import %v: %v", p.Files, err)
	}
	for _, text := range []string{`@embedFile("../outside.txt")`, `@import("../outside.zig")`} {
		put(t, dir, "src/main.zig", text)
		if _, err := plan(); err == nil {
			t.Errorf("collected outside module input via %s", text)
		}
	}
}

func TestNamedInputsShadowFiles(t *testing.T) {
	dir := scratch(t)
	put(t, dir, "src/main.zig", `const a = @embedFile("data");
const joined = @embedFile("da" ++ "ta");
const b = @embedFile("std");
const c = @embedFile("builtin");
const d = @embedFile("root");
const e = @import("alias.zig");`)
	for _, n := range []string{"data", "std", "builtin", "root", "alias.zig"} {
		put(t, dir, filepath.Join("src", n), "unrelated")
	}
	put(t, dir, "src/opts.zig", `pub const val = @embedFile("data");`)
	put(t, dir, "pkg/input.zig", "pub const x = 1;")
	args := []string{"build-obj", "--dep", "data=asset", "--dep", "alias.zig=asset", "-Mroot=src/main.zig", "-Masset=pkg/input.zig"}
	plan := func(args []string) Plan {
		p, err := PlanCompile(Tool{}, "zig", dir, args, false)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	first := plan(args)
	if len(first.Files) != 2 || first.Files[0].Path != "pkg/input.zig" || first.Files[1].Path != "src/main.zig" {
		t.Fatalf("unrelated files in manifest: %+v", first.Files)
	}
	put(t, dir, "src/data", "ignored")
	if plan(args).Key() != first.Key() {
		t.Fatal("shadowed data affected cache")
	}
	put(t, dir, "pkg/input.zig", "pub const x = 2;")
	if plan(args).Key() == first.Key() {
		t.Fatal("missing aliased module edit")
	}
	// --dep scopes end at -M. A later module can use the file normally.
	second := plan(append(slices.Clone(args), "-Mopts=src/opts.zig"))
	var secondFiles []string
	for _, f := range second.Files {
		secondFiles = append(secondFiles, f.Path)
	}
	if !slices.Equal(secondFiles, []string{"pkg/input.zig", "src/data", "src/main.zig", "src/opts.zig"}) {
		t.Fatalf("alias leaked into another module: %+v", second.Files)
	}
}
