package c3compile

import (
	"bytes"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"gust/internal/store"
)

const portable = "compile-only test.c3 --emit-only test --use-stdlib=no -g0 --linux-libc=gnu --threads 1 --x86cpu=baseline --target linux-x64"
const projectJSON = `{
 // Project label
 "target":"linux-x64", "cpu":"generic","output":".","sources":["./**"],
 "targets":{"demo":{"type":"executable",}},
 "linker":"builtin","use-stdlib":false,"link-libc":false,
}`

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestAdmission(t *testing.T) {
	for _, cmd := range []string{"", "run", "build --trust=full", "compile-run test.c3", "compile test.c3 -o x", "compile-only", "build file.c3", portable + " -o extra.o", portable + " --target linux-arm", portable + " --threads 2", portable + " --lib ../lib", portable + " /tmp/other.c3", portable + " -o", portable + " --emit-only other", portable + " --single-module=yes", portable + " --x86cpu=native"} {
		if _, err := parse(strings.Fields(cmd)); err == nil {
			t.Errorf("accepted %s", cmd)
		}
	}
	for _, cmd := range []string{"compile hello.c3 --use-stdlib=no --link-libc=no -o demo -Os --quiet", "compile-only test.c3 --single-module=yes -o test.o --lib lib --use-stdlib=no", portable} {
		p, err := parse(strings.Fields(cmd))
		if err != nil || p.Portable != (cmd == portable) {
			t.Fatal(p, err)
		}
	}
	a := Action{Args: strings.Fields(portable), Files: []store.File{{Path: "test.c3", Hash: store.Sum(nil)}}}
	p, err := a.Validate()
	if err != nil || p.Output != "obj/linux-x64/test.o" {
		t.Fatal(p, err)
	}
	a.Files[0].Path = "secret"
	if _, err := a.Validate(); err == nil {
		t.Fatal("undeclared input")
	}
	a.Epoch = "-1"
	if _, err := a.Validate(); err == nil {
		t.Fatal("bad epoch")
	}
}

func TestInputs(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "test.c3")
	write(t, filepath.Join(dir, "project.json"), projectJSON)
	write(t, src, "module test;")
	probe := func(want bool) string {
		t.Helper()
		p, _ := parse([]string{"build"})
		ok := p.project(dir) == nil && p.libraries(dir) == nil
		if ok != want {
			t.Fatalf("admission %v, want %v", ok, want)
		}
		return key(p.Action, dir)
	}
	before := probe(true)
	for _, bad := range []string{"$$TIME", "$$FILEPATH", "$$DATE", "$embed", "$exec", "$include", "asm", "@link", "env::PROJECT_PATH"} {
		write(t, src, bad)
		probe(false)
	}
	write(t, src, "module test2;")
	after := probe(true)
	if before == after {
		t.Fatal("stale source")
	}
	write(t, filepath.Join(dir, "src", "new.c3i"), "module new;")
	if after == probe(true) {
		t.Fatal("missed new source")
	}
	for _, field := range []string{`"exec":["x"]`, `"sources":["x"]`, `"version":"${HOME}"`, `"dependency-search-paths":["lib"]`} {
		write(t, filepath.Join(dir, "project.json"), "{"+field+","+projectJSON[1:])
		probe(false)
	}
	write(t, filepath.Join(dir, "project.json"), strings.Replace(projectJSON, "./**", "src/**", 1))
	after = probe(true)
	write(t, filepath.Join(dir, "sample.c3l", "manifest.json"), `{"provides":"sample"}`)
	write(t, filepath.Join(dir, "sample.c3l", "s.c3"), "module sample;")
	lib := probe(true)
	write(t, filepath.Join(dir, "sample.c3l", "s.c3"), "module sample; const ABC = 1;")
	if lib == after || lib == probe(true) {
		t.Fatal("stale library")
	}
	write(t, filepath.Join(dir, "sample.c3l", "manifest.json"), `{"provides":"sample","exec":["run"]}`)
	probe(false)
}

func TestOutputs(t *testing.T) {
	dir := t.TempDir()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p, _ := parse(strings.Fields(portable))
	elf := make([]byte, 64)
	copy(elf, "\x7fELF\x02\x01\x01")
	binary.LittleEndian.PutUint16(elf[16:], 1)
	elf[18] = 62
	path := filepath.Join(dir, p.Output)
	if _, err := p.Capture(s, dir, nil); err == nil {
		t.Fatal("absent object")
	}
	write(t, path, string(elf))
	if _, err := p.Capture(s, dir, nil); err == nil {
		t.Fatal("invalid message")
	}
	r, err := p.Capture(s, dir, []byte(p.Message))
	if err != nil {
		t.Fatal(err)
	}
	if err := p.destination(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Capture(s, dir, []byte(p.Message)); err == nil {
		t.Fatal("stale object")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if p.Restore(s, dir, r) == nil {
		t.Fatal("ignored output removal during work")
	}
	if err := p.destination(dir); err != nil {
		t.Fatal(err)
	}
	if err := p.Restore(s, dir, r); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); !bytes.Equal(data, elf) {
		t.Fatal("wrong object")
	}
	if err := p.destination(dir); err != nil {
		t.Fatal(err)
	}
	project := p
	project.Args = []string{"build"}
	write(t, filepath.Join(dir, "build"), "blocked")
	if project.Restore(s, dir, r) == nil {
		t.Fatal("blocked directory")
	}
	elf[29] = 1
	write(t, s.Blob(r.Files[0].Hash), string(elf))
	if err := p.Restore(s, dir, r); err == nil {
		t.Fatal("restored corrupt blob")
	}
	if err := os.Symlink(dir, filepath.Join(dir, "elsewhere")); err != nil {
		t.Fatal(err)
	}
	p.Output = "elsewhere"
	if err := p.destination(dir); err == nil {
		t.Fatal("symlink output")
	}
}

func TestC3LibrarySearchOrder(t *testing.T) {
	dir := t.TempDir()
	for _, id := range []string{"z", "a"} {
		write(t, filepath.Join(dir, id+".c3l", "manifest.json"), `{"provides":"`+id+`"}`)
	}
	var p Plan
	if err := p.libraries(dir); err != nil {
		t.Fatal(err)
	}
	d, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	entries, err := d.ReadDir(-1)
	if err != nil || len(entries) != 2 || len(p.Files) != len(entries) {
		t.Fatal(entries, err, p.Files)
	}
	for i, entry := range entries {
		if filepath.Dir(p.Files[i].Path) != entry.Name() {
			t.Fatalf("C3 search order %v, manifest %v", entries, p.Files)
		}
	}
	write(t, filepath.Join(dir, "z.c3l", "manifest.json"), `{"provides":"a"}`)
	if new(Plan).libraries(dir) == nil {
		t.Fatal("accepted two packages providing a")
	}
}

func TestRelease(t *testing.T) {
	exe, err := exec.LookPath("c3c")
	if err != nil {
		t.Skip("needs C3 0.8.7")
	}
	cache, dir := t.TempDir(), t.TempDir()
	if _, err := identify(cache, exe); err != nil {
		t.Skip("requires static release")
	}
	t.Setenv("C3C_LIB", "")
	t.Setenv("BUILD_PATH_PREFIX_MAP", "")
	t.Setenv("SOURCE_DATE_EPOCH", "42")
	write(t, filepath.Join(dir, "test.c3"), "module test;")
	args := strings.Fields(portable)
	p, err := Inspect(cache, dir, exe, args)
	if err != nil || !p.Portable || !p.Current(cache, dir, exe) {
		t.Fatal(p, err)
	}
	for _, edit := range [][]string{append(slices.Clone(args), "-O1"), args[:len(args)-2]} {
		q, err := Inspect(cache, dir, exe, edit)
		if err != nil || q.Key == p.Key {
			t.Fatal("stale options", err)
		}
	}
	t.Setenv("SOURCE_DATE_EPOCH", "43")
	if p.Current(cache, dir, exe) {
		t.Fatal("stale epoch")
	}
	t.Setenv("BUILD_PATH_PREFIX_MAP", "a=b")
	q, err := Inspect(cache, dir, exe, args)
	if err != nil || q.Portable || p.Key == q.Key {
		t.Fatal("prefix map", err)
	}
	write(t, filepath.Join(dir, "test.c3"), "module changed;")
	if q.Current(cache, dir, exe) {
		t.Fatal("stale source")
	}
	for _, bad := range [][]string{{"build"}, strings.Fields(strings.Replace(portable, "test.c3", "missing.c3", 1)), append(slices.Clone(args), "test.c3")} {
		if _, err := Inspect(cache, dir, exe, bad); err == nil {
			t.Fatal("accepted incomplete inputs")
		}
	}
}

func TestProjectRejections(t *testing.T) {
	for _, tc := range []struct{ field, replacement string }{
		{"./**", "src/**"}, {"./**", "../test.c3"}, {`["./**"]`, `[]`}, {"executable", "prepare"},
	} {
		dir := t.TempDir()
		write(t, filepath.Join(dir, "project.json"), strings.Replace(projectJSON, tc.field, tc.replacement, 1))
		if new(Plan).project(dir) == nil {
			t.Fatal("accepted", tc)
		}
	}
	for _, bad := range []string{"project.json5", "build", "build/obj/linux-x64/stale.o", "src/bad.c3"} {
		dir := t.TempDir()
		write(t, filepath.Join(dir, "project.json"), projectJSON)
		write(t, filepath.Join(dir, bad), "$$TIME")
		if new(Plan).project(dir) == nil {
			t.Fatal("accepted", bad)
		}
	}
	dir := t.TempDir()
	if new(Plan).project(dir) == nil {
		t.Fatal("missing project")
	}
	write(t, filepath.Join(dir, ".hidden.c3"), "$$TIME")
	if new(Plan).scan(dir, ".", true) != nil {
		t.Fatal("hidden file")
	}
	if err := os.Symlink(dir, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if new(Plan).scan(dir, ".", true) == nil || new(Plan).addSource(dir, "link/a.c3") == nil {
		t.Fatal("source link")
	}
	if new(Plan).scan(dir, "missing", true) == nil || new(Plan).libraries(filepath.Join(dir, "missing")) == nil || new(Plan).scan(dir, ".hidden.c3", true) == nil {
		t.Fatal("unreadable directory")
	}
	write(t, filepath.Join(dir, "sample.c3l", "manifest.json"), `{"provides":"sample"}`)
	write(t, filepath.Join(dir, "sample.c3l", "bad.c3"), "$$TIME")
	if new(Plan).libraries(dir) == nil {
		t.Fatal("volatile library")
	}
	dir = t.TempDir()
	write(t, filepath.Join(dir, "other.c3l"), "archive")
	if new(Plan).libraries(dir) == nil {
		t.Fatal("compressed library")
	}
}

func TestFailedCaptureAndTool(t *testing.T) {
	dir := t.TempDir()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p, _ := parse(strings.Fields(portable))
	if _, err := localKey(os.DirFS(dir), dir, "c3c", p.Action); err == nil {
		t.Fatal("missing host identity")
	}
	if runtime.GOOS == "linux" {
		if _, err := p.read("/proc", "self/status"); err != changed {
			t.Fatal("size changed during read", err)
		}
	}
	write(t, filepath.Join(dir, "test.c3"), "module test;")
	p.Files = []store.File{{Path: "test.c3", Hash: store.Sum(nil)}}
	if p.checkSources(dir) != changed {
		t.Fatal("stale source in staging")
	}
	write(t, filepath.Join(dir, "obj"), "x")
	if p.destination(dir) == nil || p.validELF(filepath.Join(dir, "missing")) || p.Restore(s, dir, store.Result{}) == nil {
		t.Fatal("invalid destination")
	}
	path := filepath.Join(dir, "c3c")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0755)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(Compiler().Size); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if _, err := identify(s.Dir, path); err == nil {
		t.Fatal("wrong compiler bytes")
	}
	if _, err := p.Compile(t.Context(), s, nil); err == nil {
		t.Fatal("missing tool")
	}
	if _, err := p.Compile(t.Context(), &store.Store{Dir: path}, nil); err == nil {
		t.Fatal("broken store")
	}
}
