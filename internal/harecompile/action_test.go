package harecompile

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"gust/internal/store"
)

var testID = store.Sum([]byte("compiler"))

func write(t *testing.T, name, text string) string {
	t.Helper()
	if err := os.WriteFile(name, []byte(text), 0644); err != nil {
		t.Fatal(err)
	}
	return name
}

func testStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func tdef(t *testing.T, dir, name, text string) string {
	return "HARE_TD_" + name + "=" + write(t, dir+store.Sum([]byte(text))+".td", text)
}

func fixture(t *testing.T) ([]string, []string) {
	root := t.TempDir() + "/"
	return []string{"-a", "x86_64", "-N", "math::extra", "-M", root, "-o", root + "x.ssa.tmp", "-t", root + "x.ssa.td.tmp",
			write(t, root+"a.ha", "// use missing;\nuse alias = z::two; use one::*; export def a = 1;"),
			write(t, root+"b.ha", "use one::{a,b}; export def b = \"use missing;\";")},
		[]string{"SECRET=ignored", "HARE_TD_unrelated=/secret", tdef(t, root, "z::two", "use one;"), tdef(t, root, "one", "use three;"), tdef(t, root, "three", ""), "SOURCE_DATE_EPOCH=123"}
}

func plan(t *testing.T, s *store.Store, id, stage string, args, env []string) *Plan {
	t.Helper()
	var hash string
	if stage == "qbe" {
		data, err := os.ReadFile(args[4])
		if err != nil {
			t.Fatal(err)
		}
		hash = store.Sum(data)
	}
	p, err := Prepare(s, id, stage, args, env, hash)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestFrontend(t *testing.T) {
	s := testStore(t)
	args, env := fixture(t)
	makePlan := func() *Plan { return plan(t, s, testID, "harec", args, env) }
	p := makePlan()
	wire, err := json.Marshal(p.Action)
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, f := range p.Files {
		files = append(files, f.Path)
	}
	if bytes.Contains(wire, []byte(args[5])) || bytes.Contains(wire, []byte("secret")) ||
		!slices.Equal(files, []string{"src/a.ha", "src/b.ha", "td/z::two", "td/one", "td/three"}) {
		t.Fatal(string(wire), files)
	}
	slices.Reverse(env)
	if p.Key() != makePlan().Key() || p.Validate(testID) != nil {
		t.Fatal("unstable action")
	}
	change := func(why string) {
		t.Helper()
		next := makePlan()
		if next.Key() == p.Key() {
			t.Fatal("did not invalidate", why)
		}
		p = next
	}
	env[0] = "SOURCE_DATE_EPOCH=456"
	change("epoch")
	args[3] = "extra"
	change("namespace")
	args[10], args[11] = args[11], args[10]
	change("source order")
	env[1] = tdef(t, args[5], "three", "export def three = 1;")
	change("transitive typedef")
	env[2] = tdef(t, args[5], "one", "")
	change("direct typedef")
	write(t, args[10], "export def b = 2;")
	if p.Verify() == nil {
		t.Fatal("accepted source race")
	}
	change("module source")
	if p.Key() == plan(t, s, store.Sum([]byte("new compiler")), "harec", args, env).Key() {
		t.Fatal("stale compiler hit")
	}
}

func TestReject(t *testing.T) {
	s := testStore(t)
	args, env := fixture(t)
	reject := func(a, e []string) {
		t.Helper()
		if _, err := Prepare(s, testID, "harec", a, e, ""); err == nil {
			t.Fatal("accepted", a)
		}
	}
	for index, value := range map[int]string{0: "-B", 1: "arm64", 3: "...", 4: "-D", 5: "/invalid/", 7: "out", 8: "-x", 10: args[5] + "absent.ha"} {
		a := slices.Clone(args)
		a[index] = value
		reject(a, env)
	}
	reject(args, []string{"SOURCE_DATE_EPOCH="})
	reject(args, nil)
	reject(args, append(env, tdef(t, args[5], "one", "use ???;")))
	reject(args, append(env, "HARE_TD_one="+args[10]))
	write(t, args[10], "use a::b => ???;")
	reject(args, env)
	reject([]string{"-a", "x86_64", "-M", "/", "-o", "x.ssa.tmp", "-t", "x.ssa.td.tmp", args[11]}, env)
	a := Action{Stage: "harec", ToolID: testID, Files: []store.File{file("src/x.ha", nil), file("other", nil)}}
	if a.Validate(testID) == nil || a.Validate("bad") == nil {
		t.Fatal("invalid action accepted")
	}
}

func TestPortableOutputs(t *testing.T) {
	s := testStore(t)
	args, env := fixture(t)
	p := plan(t, s, testID, "harec", args, env)
	ssa := "dbgfile \"<unknown>\"\ndbgfile \"" + args[10] + "\"\ndata $text = { b \"/src/a.ha\" }\n"
	write(t, args[7], ssa)
	if _, err := p.Record(s); err == nil {
		t.Fatal("missing typedef")
	}
	write(t, args[9], "")
	r, err := p.Record(s)
	if err != nil {
		t.Fatal(err)
	}
	newArgs, newEnv := fixture(t)
	q := plan(t, s, testID, "harec", newArgs, newEnv)
	if p.Key() != q.Key() || q.Install(s, r) != nil {
		t.Fatal("cross-checkout restore")
	}
	got, err := os.ReadFile(newArgs[7])
	if err != nil || string(got) != strings.Replace(ssa, args[10], newArgs[10], 1) {
		t.Fatalf("%q, %v", got, err)
	}
	if p.SSA.Hash != store.Sum([]byte(ssa)) || q.SSA.Hash != store.Sum(got) || q.SSA.Hash == p.SSA.Hash {
		t.Fatal("SSA identity must include the exact restored debug paths")
	}
	if err := os.Rename(newArgs[7], q.SSA.Path); err != nil {
		t.Fatal(err)
	}
	backend := []string{"-t", "amd64_sysv", "-o", newArgs[5] + "x.s.tmp", q.SSA.Path}
	if _, err := Prepare(s, testID, "qbe", backend, nil, q.SSA.Hash); err != nil {
		t.Fatal(err)
	}
	replacement := string(got) + "# unrelated bytes\n"
	write(t, q.SSA.Path, replacement)
	if _, err := Prepare(s, testID, "qbe", backend, nil, q.SSA.Hash); err == nil || !strings.Contains(err.Error(), "changed after compilation") {
		t.Fatal("accepted replaced SSA", err)
	}
	if b, err := os.ReadFile(newArgs[9]); err != nil || len(b) != 0 {
		t.Fatal("empty typedef lost")
	}
	for _, bad := range []store.Result{{}, {Reply: []byte("message"), Files: r.Files}, {Files: slices.Repeat(r.Files[:1], 2)}, {Files: []store.File{r.Files[1], r.Files[0]}}} {
		if q.Install(s, bad) == nil {
			t.Fatal("invalid result installed")
		}
	}
	write(t, s.Blob(r.Files[1].Hash), "bad")
	if !errors.Is(q.Install(s, r), store.ErrContent) {
		t.Fatal("corrupt typedef")
	}
	if _, err := p.Record(&store.Store{Dir: args[7]}); err == nil {
		t.Fatal("unwritable store")
	}
	r, err = p.Record(s)
	if err != nil {
		t.Fatal(err)
	}
	q.debug = nil
	if q.Install(s, r) == nil {
		t.Fatal("unmapped debug path")
	}
	p.outputs[0] = args[10] + "/file"
	if p.Install(s, r) == nil {
		t.Fatal("output failure")
	}
	write(t, args[10], "edit")
	if err := p.Install(s, r); err == nil || !strings.Contains(err.Error(), "input changed") {
		t.Fatal(err)
	}
}

func TestBackend(t *testing.T) {
	s := testStore(t)
	dir := t.TempDir() + "/"
	input := write(t, dir+"x.ssa", "dbgfile \"/local/path\"\ndbgfile \"/local/path\"\ndbgfile \"/other/path\"\n")
	args := []string{"-t", "amd64_sysv", "-o", dir + "x.s.tmp", input}
	p := plan(t, s, testID, "qbe", args, nil)
	got, err := os.ReadFile("/" + p.Upload[0].Path)
	if err != nil || string(got) != "dbgfile \"/debug/0\"\ndbgfile \"/debug/0\"\ndbgfile \"/debug/1\"\n" {
		t.Fatal(string(got), err)
	}
	out := ".file 1 \"/other/path\"\n"
	write(t, args[3], out)
	r, err := p.Record(s)
	if err != nil || p.Install(s, r) != nil {
		t.Fatal(err)
	}
	if data, err := read(args[3]); err != nil || string(data) != out {
		t.Fatal("assembly changed")
	}
	write(t, input, "dbgfile \"/new/path\"\n")
	if p.Verify() == nil || p.Key() == plan(t, s, testID, "qbe", args, nil).Key() {
		t.Fatal("stale SSA hit")
	}
	for _, bad := range [][]string{args[:3], append(slices.Clone(args[:4]), "relative.ssa")} {
		if _, err := Prepare(s, testID, "qbe", bad, nil, ""); err == nil {
			t.Fatal("unsafe backend invocation")
		}
	}
	if _, err := Prepare(&store.Store{Dir: input}, testID, "qbe", args, nil, store.Sum([]byte("dbgfile \"/new/path\"\n"))); err == nil {
		t.Fatal("unwritable snapshot")
	}
	write(t, input, "dbgfile \"unterminated\n")
	if _, err := Prepare(s, testID, "qbe", args, nil, store.Sum([]byte("dbgfile \"unterminated\n"))); err == nil {
		t.Fatal("broken debug record")
	}
}
