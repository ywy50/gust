package gocompile

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"gust/internal/store"
)

func TestPackageInputs(t *testing.T) {
	dir := t.TempDir()
	write := func(name, contents string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	cfg := Settings{GOTOOLDIR: "/tools", GOVERSION: "go1.27.5", GOOS: "linux", GOARCH: "amd64", GOAMD64: "v1"}
	id := store.Sum([]byte("compiler"))
	src := write("main.go", "package main")
	work := t.TempDir()
	imports := filepath.Join(work, "importcfg")
	exports := write("word.a", "exports")
	config := func(data string) {
		if err := os.WriteFile(imports, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	good := "importmap foo=bar\npackagefile bar=" + exports + "\n"
	config(good)
	asset := write("asset", "data")
	manifest := write("embedcfg", `{"Patterns":{"asset":["asset"]},"Files":{"asset":"`+asset+`"}}`)
	base := []string{"-trimpath", dir + "=>example.org/pkg;" + work + "=>", "-o", work + "/_pkg_.a", "-p", "main"}
	args := slices.Concat(base, []string{"-lang=go1.27", "-buildid", "id", "-c=2", "-goversion", cfg.GOVERSION, "-importcfg", imports, "-embedcfg", manifest, "-nolocalimports", "-pack", "-complete", src})
	plan := func() string {
		t.Helper()
		p, err := cfg.Plan("/tools/compile", id, args)
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(p.Action)
		if err != nil || bytes.Contains(data, []byte(dir)) || bytes.Contains(data, []byte(work)) || len(p.Local) != 3 || !slices.Contains(p.Action.command(), "-embedcfg") {
			t.Fatal("unsafe or incomplete Go manifest", err)
		}
		return p.Action.Key()
	}
	key := plan()
	if key != plan() {
		t.Fatal("unstable package key")
	}
	p, err := cfg.Plan("/tools/compile", id, args)
	if err != nil {
		t.Fatal(err)
	}
	bad := p.Action
	bad.Imports = "packagefile bar=/etc/passwd\n"
	if bad.Validate(id) == nil {
		t.Fatal("accepted an undeclared import path")
	}
	bad = p.Action
	bad.Embeds = `{"Files":{"asset":"/etc/passwd"}}`
	if bad.Validate(id) == nil {
		t.Fatal("accepted an undeclared embed path")
	}
	for _, name := range []string{"main.go", "asset", "word.a"} {
		write(name, "updated")
		if next := plan(); next == key {
			t.Fatal("stale key after edit", name)
		} else {
			key = next
		}
	}
	cfg.GOAMD64 = "v3"
	if key == plan() {
		t.Fatal("target ignored")
	}
	reject := func(tool string, args []string) {
		t.Helper()
		if _, err := cfg.Plan(tool, id, args); err == nil {
			t.Fatalf("accepted %s %v", tool, args)
		}
	}
	reject("/tools/asm", base)
	reject("/tools/asm", append(slices.Clone(base), "hello.s"))
	reject("/tools/link", args)
	reject("/tools/compile", []string{"-std"})
	reject("/else/compile", args)
	replace := func(old, value string) []string {
		out := slices.Clone(args)
		out[slices.Index(out, old)] = value
		return out
	}
	for old, value := range map[string]string{base[1]: work + "=>", src: work + "/generated.go", "-complete": "-complete=false", "-pack": "-pack=false", cfg.GOVERSION: "go1.26", manifest: "/missing"} {
		reject("/tools/compile", replace(old, value))
	}
	for _, bad := range []string{"broken", "packageshlib foo=/tmp/so", "packagefile foo=relative", "packagefile foo=/missing"} {
		config(bad)
		reject("/tools/compile", args)
	}
	config(good)
	for _, bad := range []string{"{}", `{"Files":{"../escape":"/missing"}}`, `{"Files":{"asset":"/missing"}}`} {
		write("embedcfg", bad)
		reject("/tools/compile", args)
	}
	os.Remove(imports)
	reject("/tools/compile", args)

	config("# import config\n")
	header, abi := work+"/go_asm.h", work+"/symabis"
	mixed := slices.Concat(base, []string{"-goversion", cfg.GOVERSION, "-nolocalimports", "-pack", "-asmhdr", header, "-symabis", abi, "-importcfg", imports, src})
	reject("/tools/compile", mixed)
	if err := os.WriteFile(abi, []byte("symbols"), 0600); err != nil {
		t.Fatal(err)
	}
	p, err = cfg.Plan("/tools/compile", id, mixed)
	if err != nil || !slices.Contains(p.Action.command(), "-asmhdr") {
		t.Fatalf("missing assembly header: %v", err)
	}
	os.Remove(src)
	reject("/tools/compile", mixed)

	inc := t.TempDir()
	instruction := "#include \"textflag.h\"\n#include \"textflag.h\"\n"
	assembly := write("value.s", instruction)
	asm := slices.Concat(base, []string{"-I", work, "-I", inc, "-D", "GOOS_linux", "-D", "GOARCH_amd64", "-D", "GOAMD64_v3", "-gensymabis", assembly})
	reject("/tools/asm", asm)
	if err := os.WriteFile(inc+"/textflag.h", []byte("#define VALUE 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	first, err := cfg.Plan("/tools/asm", id, asm)
	if err != nil || len(first.Local) != 2 || !slices.Contains(first.Action.command(), "-gensymabis") {
		t.Fatalf("assembly: %v", err)
	}
	write("textflag.h", "#include \"other.h\"\n")
	write("other.h", "#define VALUE 2\n")
	second, err := cfg.Plan("/tools/asm", id, asm)
	if err != nil || len(second.Local) != 3 || first.Action.Key() == second.Action.Key() {
		t.Fatal("header shadowing missed")
	}
	write("other.h", "#include NEXT")
	reject("/tools/asm", asm)
	if second.includes(assembly, nil, nil) == nil {
		t.Fatal("stale dependency snapshot")
	}
	write("secret.h", "private")
	for _, data := range []string{"/*\n#include \"secret.h\"\n*/\n", "#define L \\\n#include \"secret.h\"\n"} {
		write("value.s", data)
		reject("/tools/asm", asm)
	}
	write("value.s", "#include \"alias.h\"\n")
	if err := os.Symlink("secret.h", dir+"/alias.h"); err != nil {
		t.Fatal(err)
	}
	reject("/tools/asm", asm)
	if err := os.Mkdir(dir+"/directory.h", 0700); err != nil {
		t.Fatal(err)
	}
	write("value.s", "#include \"directory.h\"\n")
	reject("/tools/asm", asm)
}

func TestPackageToolAndOutput(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("Linux tools")
	}
	if static("/missing") || static("/bin/sh") {
		t.Fatal("non-static executable allowed")
	}
	if _, err := Inspect(t.TempDir()); err == nil {
		t.Fatal("missing tools")
	}
	dir := filepath.Join(runtime.GOROOT(), "pkg/tool/linux_amd64")
	if !static(dir + "/compile") {
		t.Skip("requires static Go tools")
	}
	oversized := t.TempDir()
	data, err := os.ReadFile(dir + "/asm")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oversized+"/compile", data, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(oversized+"/compile", store.MaxBytes+1); err != nil {
		t.Fatal(err)
	}
	if _, err := Inspect(oversized); err == nil {
		t.Fatal("oversized compiler accepted")
	}
	if err := new(Plan).add(oversized+"/compile", "src/large.go"); err == nil {
		t.Fatal("oversized source accepted")
	}
	tools, err := Inspect(dir)
	if err != nil || !tools.Bundle.Valid() || !tools.Unchanged() {
		t.Fatalf("inspect: %v", err)
	}
	tools.Local[0].Path = "missing"
	if tools.Unchanged() {
		t.Fatal("missed tool substitution")
	}
	action := Action{ToolID: tools.Bundle.Key(), Package: "main", Trim: "example", Tool: "compile", GoVersion: "go1.27.5", AMD64: "v1"}
	if action.Validate(strings.Repeat("0", 64)) == nil {
		t.Fatal("mismatched compiler")
	}
	artifact := store.File{Path: "artifact", Size: 1, Hash: store.Sum([]byte("a"))}
	r := store.Result{Files: []store.File{artifact}}
	if action.CheckResult(r) != nil {
		t.Fatal("valid result rejected")
	}
	empty := r
	empty.Files = []store.File{{Path: "artifact", Size: 0, Hash: store.Sum(nil)}}
	if action.CheckResult(empty) == nil {
		t.Fatal("empty artifact accepted")
	}
	exec := r
	exec.Files = []store.File{{Path: "artifact", Size: 1, Hash: artifact.Hash, Exec: true}}
	if action.CheckResult(exec) == nil {
		t.Fatal("executable artifact accepted")
	}
	reply := r
	reply.Reply = []byte("stdout")
	if action.CheckResult(reply) == nil {
		t.Fatal("reply bytes accepted")
	}
	wrong := r
	wrong.Files = []store.File{{Path: "out.a", Size: 1, Hash: artifact.Hash}}
	if action.CheckResult(wrong) == nil {
		t.Fatal("wrong output path accepted")
	}
	action.AssemblyHeader = true
	if action.CheckResult(r) == nil {
		t.Fatal("missing header")
	}
	artifact.Path = "go_asm.h"
	r.Files = append(r.Files, artifact)
	if action.CheckResult(r) != nil {
		t.Fatal("valid header rejected")
	}
}
