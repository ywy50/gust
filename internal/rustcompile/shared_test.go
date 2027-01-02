package rustcompile

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"gust/internal/store"
)

// sharedAction describes one library in a checkout at root.
func sharedAction(root string, flags ...string) Action {
	value := "1.0"
	hash := strings.Repeat("a", 64)
	in := func(path string) store.File { return store.File{Path: path[1:], Hash: hash, Size: 1} }
	a := Action{
		ToolID: hash, Dir: root, Compiler: "/opt/rust/bin/rustc", Interpreter: "/lib64/ld-linux-x86-64.so.2",
		Args: append([]string{"--crate-name", "leaf", "--edition=2021", "leaf/lib.rs", "--crate-type", "lib",
			"--error-format=json", "--json=artifacts", "--emit=dep-info,metadata,link", "-C", "metadata=abc",
			"-C", "extra-filename=-abc", "--out-dir", root + "/target/deps", "-L", "dependency=" + root + "/target/deps",
			"-L", "native=" + root + "/target/build/sys/out", "--extern", "dep=" + root + "/target/deps/libdep-1.rmeta"}, flags...),
		Files:       []store.File{in("/opt/rust/lib/libstd.rlib"), in(root + "/leaf/lib.rs"), in(root + "/target/deps/libdep-1.rmeta")},
		EnvReads:    []Variable{{"CARGO_PKG_VERSION", &value}},
		SourceFiles: []string{root + "/leaf/lib.rs"}, PackageDir: root + "/leaf",
	}
	a.Env = a.EnvReads
	return a
}

func remap(from, to string) string { return "--remap-path-prefix=" + from + "=" + to }

func TestSharedKey(t *testing.T) {
	// The folders sort before and after the compiler's.
	const one, two = "/build/a", "/work/longer/b"
	key := func(a Action, workspace string) string {
		s, ok := a.Shared(workspace)
		if !ok {
			return ""
		}
		return s.Key
	}
	base := key(sharedAction(one, remap(one, "/name")), one)
	if base == "" || base != key(sharedAction(two, remap(two, "/name")), two) {
		t.Fatal("equal code in two remapped folders has different keys")
	}
	if base == sharedAction(one, remap(one, "/name")).Key() {
		t.Fatal("the shared key has no namespace of its own")
	}
	for _, flags := range [][2][]string{
		{{"--remap-path-prefix", one + "=/name"}, {"--remap-path-prefix", two + "=/name"}},
		{{remap(one, "/a=b")}, {remap(two, "/a=b")}}, // not a folder rustc would match
		{{remap(one+"/", "")}, {remap(two+"/", "")}},
		{{remap("/home/cargo", "/cargo"), remap(one, "/name")}, {remap("/home/cargo", "/cargo"), remap(two, "/name")}},
		{{remap(one, "/name"), remap(one+"/leaf", "/leaf")}, {remap(two, "/name"), remap(two+"/leaf", "/leaf")}},
	} {
		first, second := key(sharedAction(one, flags[0]...), one), key(sharedAction(two, flags[1]...), two)
		if strings.Contains(flags[0][0], "a=b") {
			if first != "" || second != "" {
				t.Errorf("%v: a remap of another folder gave a shared key", flags[0])
			}
			continue
		}
		if first == "" || first != second || first == base {
			t.Errorf("%v: keys %q and %q, plain remap %q", flags[0], first, second, base)
		}
	}
	// A workspace in a subfolder of the remapped checkout.
	if got := key(sharedAction(one, remap(one, "/name")), one+"/rust"); got != base {
		t.Errorf("workspace below the remapped folder: %q", got)
	}

	// Each change must lead to another key than the base or to none.
	edit := func(change func(*Action)) Action {
		a := sharedAction(two, remap(two, "/name"))
		change(&a)
		return a
	}
	folderValue, other := two+"/leaf", "2.0"
	for name, a := range map[string]Action{
		"target name":   sharedAction(two, remap(two, "/other")),
		"remap count":   sharedAction(two, remap(two, "/name"), remap(two, "/name")),
		"remap order":   sharedAction(two, remap(two+"/leaf", "/leaf"), remap(two, "/name")),
		"other folder":  sharedAction(two, remap("/home/x", "/x"), remap(two, "/name")),
		"compiler flag": sharedAction(two, remap(two, "/name"), "-C", "debuginfo=2"),
		"cfg names it":  sharedAction(two, remap(two, "/name"), "--cfg", `at="`+two+`"`),
		"source":        edit(func(a *Action) { a.Files[1].Hash = strings.Repeat("b", 64) }),
		"dependency":    edit(func(a *Action) { a.Files[2].Hash = strings.Repeat("b", 64) }),
		"compiler":      edit(func(a *Action) { a.ToolID = strings.Repeat("b", 64) }),
		"variable":      edit(func(a *Action) { a.EnvReads = []Variable{{"CARGO_PKG_VERSION", &other}} }),
		"folder read":   edit(func(a *Action) { a.EnvReads = []Variable{{"CARGO_MANIFEST_DIR", &folderValue}} }),
		"other input":   edit(func(a *Action) { a.Files[1].Path = "elsewhere/lib.rs" }),
	} {
		if got := key(a, two); got == "" || got == base {
			t.Errorf("%s: key %q", name, got)
		}
	}
	for name, a := range map[string]Action{
		"no remap":                 sharedAction(two),
		"later remap above":        sharedAction(two, remap(two, "/name"), remap("/work", "/w")),
		"remap of a part":          sharedAction(two, remap(two+"/leaf", "/leaf")),
		"relative remap":           sharedAction(two, remap(two, "/name"), remap("leaf", "/leaf")),
		"empty remap":              sharedAction(two, remap(two, "/name"), remap("", "/x")),
		"remap without equals":     sharedAction(two, remap(two, "/name"), "--remap-path-prefix=x"),
		"incremental":              sharedAction(two, remap(two, "/name"), "-C", "incremental="+two+"/target/incremental"),
		"macro":                    edit(func(a *Action) { a.Files[2].Path = two[1:] + "/target/deps/libdep-1.so" }),
		"folder needs JSON quotes": sharedAction(`/work/"b`, remap(`/work/"b`, "/name")),
	} {
		root := two
		if name == "folder needs JSON quotes" {
			root = `/work/"b`
		}
		if got := key(a, root); got != "" {
			t.Errorf("%s: unexpected shared key", name)
		}
	}
	// A package outside the checkout needs no remap.
	outside := func(root string) Action {
		a := sharedAction(root)
		a.Dir, a.PackageDir, a.SourceFiles = "/registry/leaf", "/registry/leaf", []string{"/registry/leaf/lib.rs"}
		a.Files[1].Path = "registry/leaf/lib.rs"
		a.Args[3] = "/registry/leaf/lib.rs"
		slices.SortFunc(a.Files, func(x, y store.File) int { return strings.Compare(x.Path, y.Path) })
		return a
	}
	if got := key(outside(one), one); got == "" || got != key(outside(two), two) {
		t.Error("a package outside both checkouts has different keys")
	}
}

func TestSharedResultNamesTheFolder(t *testing.T) {
	const one, two = "/build/a", "/work/longer/b"
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	result := func(root, library, diagnostics string) store.Result {
		t.Helper()
		out := root + "/target/deps/"
		deps := "leaf/lib.rs"
		text := out + "leaf-abc.d: " + deps + "\n\n" + out + "libleaf-abc.rlib: " + deps + "\n\n" + deps + ":\n\n# env-dep:CARGO_PKG_VERSION=1.0\n"
		reply, _ := json.Marshal(Reply{Stderr: []byte(diagnostics + `{"$message_type":"artifact","artifact":"` + out + `libleaf-abc.rlib","emit":"link"}` + "\n")})
		r := store.Result{Reply: reply}
		for _, f := range []struct{ name, text string }{{"leaf-abc.d", text}, {"libleaf-abc.rlib", library}, {"libleaf-abc.rmeta", "metadata"}} {
			file, err := putText(s, f.name, f.text)
			if err != nil {
				t.Fatal(err)
			}
			r.Files = append(r.Files, file)
		}
		return r
	}
	shared := func(root string) Shared {
		v, ok := sharedAction(root, remap(root, "/name")).Shared(root)
		if !ok {
			t.Fatal("no shared key")
		}
		return v
	}
	packed, err := shared(one).Pack(s, result(one, "library", "{}\n"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := shared(two).Unpack(s, packed)
	if err != nil {
		t.Fatal(err)
	}
	want := result(two, "library", "{}\n")
	if string(got.Reply) != string(want.Reply) || !slices.Equal(got.Files, want.Files) {
		t.Fatalf("restored %s %v, want %s %v", got.Reply, got.Files, want.Reply, want.Files)
	}
	for name, r := range map[string]store.Result{
		"library": result(one, "x"+one+"/leaf", ""),
		"warning": result(one, "library", `{"message":"see `+one+`/leaf/lib.rs"}`+"\n"),
	} {
		if _, err := shared(one).Pack(s, r); err != errFolder {
			t.Errorf("%s names the folder: %v", name, err)
		}
	}
	// The scan in this folder decides which dependencies the entry may have.
	other := shared(two)
	other.action.SourceFiles = append(other.action.SourceFiles, two+"/leaf/more.rs")
	packed, err = shared(one).Pack(s, result(one, "library", ""))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Unpack(s, packed); err == nil {
		t.Error("accepted an entry with other dependencies")
	}
	if err := os.WriteFile(s.Blob(packed.Files[0].Hash), []byte("damaged"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := shared(two).Unpack(s, packed); err == nil {
		t.Error("accepted a damaged dependency file")
	}
}
