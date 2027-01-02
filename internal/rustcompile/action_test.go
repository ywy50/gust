package rustcompile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gust/internal/store"
)

func leafArgs() []string {
	return []string{"--crate-name", "leaf", "--edition=2021", "/src/leaf/lib.rs", "--crate-type", "lib",
		"--error-format=json", "--json=diagnostic-rendered-ansi,artifacts", "--emit=dep-info,metadata,link",
		"-C", "metadata=abc", "-C", "extra-filename=-abc", "--out-dir", "/target/deps"}
}

func TestLeafCompilerBoundary(t *testing.T) {
	p, err := Parse(leafArgs())
	if err != nil || !slices.Equal(p.outputNames(), []string{"leaf-abc.d", "libleaf-abc.rlib", "libleaf-abc.rmeta"}) {
		t.Fatalf("leaf invocation = %+v, %v", p, err)
	}
	for _, tc := range []struct {
		option []string
		reason string
	}{
		{[]string{"--extern", "derive=unresolved"}, "unsupported external crate"},
		{[]string{"-L", "all=/target/build"}, "unsupported library search path"},
		{[]string{"-C", "linker=/usr/bin/cc"}, "unsupported code generation option"},
		{[]string{"--crate-type", "proc-macro"}, "repeated compiler option"},
		{[]string{"--print", "file-names", "--crate-type", "proc-macro"}, "compiler query"},
	} {
		_, err := Parse(append(leafArgs(), tc.option...))
		if err == nil || err.Error() != tc.reason {
			t.Errorf("%v: got %v, want %s", tc.option, err, tc.reason)
		}
	}
	args := append(leafArgs(), "-C", "incremental=/target", "--extern", "dep=/target/libdep.rmeta",
		"--extern", "derive=/target/libderive.so", "-L", "dependency=/target")
	clean, removed := ForRemote(args)
	p, err = Parse(clean)
	if err != nil || !removed || p.incremental || len(p.externs) != 2 || len(p.deps) != 1 {
		t.Fatalf("remote invocation = %+v, %v", p, err)
	}
	if p.LocalCacheable() {
		t.Fatal("a procedural macro must not be probed for local caching")
	}
}

func TestMacroConsumerPermission(t *testing.T) {
	const setting = "GUST_RUST_HERMETIC_PACKAGES"
	p, err := Parse(append(leafArgs(), "--extern", "derive=/target/libderive.so", "-L", "dependency=/target"))
	if err != nil {
		t.Fatal(err)
	}
	// A crate-controlled compiler environment cannot authorize its own upload.
	env := []string{"CARGO_PKG_NAME=leaf", setting + "=leaf"}
	if _, err := Plan(t.Context(), Tool{}, "/src", p, env, nil, ""); err != errMacroInputs {
		t.Fatalf("expected rejection before dependency discovery, got %v", err)
	}
	for _, opt := range []string{"", "*", "other", "leaf-extra", "other, leaf ,last"} {
		parent := map[string]string{setting: opt}
		if hermeticConsumer(parent, "leaf") != (opt == "other, leaf ,last") || hermeticConsumer(parent, "") {
			t.Errorf("unexpected package permission for %q", opt)
		}
	}
	if err := (Tool{}).checkMacroLibraries([]string{"/missing/late.so"}, false); err != errMacroInputs {
		t.Fatalf("late dependency admission: %v", err)
	}
}

func TestOnlyMacroCacheKeysChange(t *testing.T) {
	for _, a := range []Action{{}, {PackageFiles: []string{"/src/Cargo.toml"}}} {
		data, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		old := store.Sum(append([]byte("gust-rust-v6\x00"), data...))
		if (a.Key() == old) != (len(a.PackageFiles) == 0) {
			t.Fatal("unexpected change to cache namespace")
		}
	}
}

func TestProcMacroOutput(t *testing.T) {
	args := append(leafArgs(), "-C", "prefer-dynamic", "--extern", "proc_macro")
	args[slices.Index(args, "--crate-type")+1] = "proc-macro"
	p, err := Parse(args)
	if err != nil || !p.isNativeLink() || !p.executableOutput("libleaf-abc.so") ||
		!slices.Contains(p.outputNames(), "libleaf-abc.so") {
		t.Fatalf("proc macro invocation = %+v, %v", p, err)
	}
}

func TestWorkspaceSourceBoundary(t *testing.T) {
	a := Action{PackageDir: "/project/member", WorkspaceDir: "/project", GeneratedDir: "/target/build/out"}
	for path, want := range map[string]bool{
		"/project/shared.data": true, "/project/member/data": true, "/target/build/out/item": true,
		"/other-project/data": false, "/project-neighbor/data": false,
	} {
		if a.sourceInput(path) != want {
			t.Errorf("source input eligibility for %s should be %t", path, want)
		}
	}
}

func TestRustDependencyReport(t *testing.T) {
	report := "/target/leaf.d: lib.rs /src/leaf/sub.rs\n\nlib.rs:\n/src/leaf/sub.rs:\n\n" +
		"# env-dep:GITHUB_SHA\n# env-dep:CARGO_PKG_NAME=leaf\n"
	file := filepath.Join(t.TempDir(), "leaf.d")
	if err := os.WriteFile(file, []byte(report), 0600); err != nil {
		t.Fatal(err)
	}
	d, err := readDependencies(file, "/src/leaf")
	if err != nil || !slices.Equal(d.paths, []string{"/src/leaf/lib.rs", "/src/leaf/sub.rs"}) ||
		len(d.env) != 2 || d.env[0].Name != "CARGO_PKG_NAME" || d.env[0].Value == nil || *d.env[0].Value != "leaf" ||
		d.env[1].Name != "GITHUB_SHA" || d.env[1].Value != nil {
		t.Fatalf("dependency report %+v, %v", d, err)
	}

	a := Action{Env: d.env}
	unsetKey := a.Key()
	revision := strings.Repeat("a", 40)
	a.Env[1].Value = &revision
	if a.Key() == unsetKey {
		t.Fatal("setting a previously absent revision must change the key")
	}
	credential := "fixture-secret"
	if _, err := compileEnvironment([]Variable{{Name: "GITHUB_TOKEN", Value: &credential}}, map[string]string{"GITHUB_TOKEN": credential}, nil); err == nil {
		t.Fatal("compile-time credentials must stay local")
	}
	a.Files = []store.File{{Path: "src/leaf/lib.rs", Hash: store.Sum([]byte("old"))}}
	before := a.Key()
	a.Files[0].Hash = store.Sum([]byte("new"))
	if a.Key() == before {
		t.Fatal("editing a source must change the key")
	}

	for _, changed := range []string{
		strings.ReplaceAll(report, "/src/leaf/sub.rs", "/proc/sub.rs"),
		strings.ReplaceAll(report, "sub.rs", "sub\\ file.rs"),
		strings.Replace(report, "\n/src/leaf/sub.rs:\n", "\n", 1),
	} {
		if err := os.WriteFile(file, []byte(changed), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readDependencies(file, "/src/leaf"); err == nil {
			t.Errorf("accepted invalid dependency report %q", changed)
		}
	}
}

// Cargo passes RUSTFLAGS to every crate. Linker arguments matter only where
// rustc links.
func TestLinkerArguments(t *testing.T) {
	flags := []string{"-C", "link-arg=-Wl,-z,relro,-z,now", "-C", "link-arg=-Wl,-z,noexecstack", "-Clink-arg=-pie", "-C", "link-args=-a -b", "-Clink-args=-c"}
	args := func(kind, emit string) []string {
		args := append(leafArgs(), flags...)
		args[slices.Index(args, "lib")] = kind
		args[slices.Index(args, "--emit=dep-info,metadata,link")] = "--emit=" + emit
		return args
	}
	for _, tc := range []struct {
		kind, emit, want string
	}{
		{"lib", "dep-info,metadata,link", ""},
		{"rlib", "dep-info,link", ""},
		{"lib", "dep-info,metadata", ""},
		{"bin", "dep-info,metadata", ""}, // cargo check
		{"bin", "dep-info,link", "linker arguments need the client"},
		{"proc-macro", "dep-info,link", "linker arguments need the client"},
	} {
		p, err := Parse(args(tc.kind, tc.emit))
		if got := ""; err != nil && err.Error() != tc.want || err == nil && tc.want != got {
			t.Errorf("%s with %s: %v, want %q", tc.kind, tc.emit, err, tc.want)
		}
		if err == nil && !slices.Contains(p.Args, "link-arg=-Wl,-z,relro,-z,now") {
			t.Errorf("%s: the action lost the option", tc.kind)
		}
	}
	if _, err := Parse(append(leafArgs(), "-Clinker=/tmp/cc")); err == nil {
		t.Error("accepted another joined option")
	}
}
