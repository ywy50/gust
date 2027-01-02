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
	args := append(leafArgs(), "-C", "incremental=/target/incremental", "--extern", "dep=/target/libdep.rmeta",
		"--extern", "derive=/target/libderive.so", "-L", "dependency=/target")
	p, err = Parse(args)
	if err != nil || !p.Incremental() || len(p.externs) != 2 || len(p.deps) != 1 {
		t.Fatalf("incremental invocation = %+v, %v", p, err)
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

func TestTestPrograms(t *testing.T) {
	base := slices.DeleteFunc(leafArgs(), func(a string) bool { return a == "--crate-type" || a == "lib" })
	emit := func(kinds string, args ...string) []string {
		out := slices.Clone(base)
		out[slices.Index(out, "--emit=dep-info,metadata,link")] = "--emit=dep-info," + kinds
		return append(out, args...)
	}
	link := func(args ...string) []string { return emit("link", args...) }
	for _, tc := range []struct {
		name    string
		args    []string
		outputs []string
		link    bool
		reason  string
	}{
		{"test harness", link("--test"), []string{"leaf-abc.d", "leaf-abc"}, true, ""},
		{"library tests", link("--test", "-Adead_code_pub_in_binary", "-Dwarnings"), []string{"leaf-abc.d", "leaf-abc"}, true, ""},
		{"unknown joined option", link("--test", "-Zunpretty"), nil, false, "unsupported compiler option"},
		{"own harness", link("--cfg", "test"), []string{"leaf-abc.d", "leaf-abc"}, true, ""},
		{"check", emit("metadata", "--test"), []string{"leaf-abc.d", "libleaf-abc.rmeta"}, false, ""},
		{"hardened", link("--test", "-C", "link-arg=-Wl,-z,relro,-z,now", "-C", "link-arg=-Wl,-z,max-page-size=4096"), nil, true, ""},
		{"macro tests", link("--test", "-C", "prefer-dynamic"), nil, false, "dynamic Rust program linking"},
		{"library named as a test", append(leafArgs(), "--test"), nil, false, "unsupported test crate type"},
		{"repeated", link("--test", "--test"), nil, false, "unsupported compiler option"},
		{"value", link("--test=yes"), nil, false, "unsupported compiler option"},
		{"map file", link("--test", "-C", "link-arg=-Wl,-Map=out.map"), nil, false, "linker arguments need the client"},
		{"path after a keyword", link("--test", "-C", "link-arg=-Wl,-z,now,/tmp/extra.o"), nil, false, "linker arguments need the client"},
		{"script", link("--test", "-C", "link-arg=-Wl,-T,link.ld"), nil, false, "linker arguments need the client"},
		{"response file", link("--test", "-C", "link-arg=@args"), nil, false, "linker arguments need the client"},
		{"several arguments", link("--test", "-C", "link-args=-Wl,-z,now"), nil, false, "linker arguments need the client"},
		{"joined", link("--test", "-Clink-arg=-Wl,-z,now"), nil, true, ""},
	} {
		p, err := Parse(tc.args)
		reason := ""
		if err != nil {
			reason = err.Error()
		}
		if reason != tc.reason || err == nil && (p.isNativeLink() != tc.link || tc.outputs != nil && !slices.Equal(p.outputNames(), tc.outputs)) {
			t.Errorf("%s: link %t, outputs %v, %q", tc.name, p.isNativeLink(), p.outputNames(), reason)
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
}

// RUSTFLAGS come after Cargo's own options, and rustc uses the last value.
func TestJoinedOptions(t *testing.T) {
	cargo := append(leafArgs(), "-C", "opt-level=3", "-C", "debuginfo=1", "-C", "strip=debuginfo")
	for option, want := range map[string]string{
		"-Cdebuginfo=2":       "",
		"-Copt-level=1":       "",
		"-Cstrip=none":        "",
		"-Ccodegen-units=1":   "",
		"-Cpanic=abort":       "",
		"-Coverflow-checks":   "",
		"-Clto=fat":           "",
		"-Clink-arg=-pie":     "",
		"-Clinker=/tmp/cc":    "unsupported code generation option",
		"-Ctarget-cpu=native": "unsupported code generation option",
		"-Csave-temps":        "unsupported code generation option",
		"-Cprefer-dynamic":    "dynamic Rust program linking",
		// These name files that Gust has to find.
		"-Cextra-filename=-def": "repeated compiler option",
		"-g":                    "unsupported compiler option",
	} {
		separate := []string{option}
		if rest, ok := strings.CutPrefix(option, "-C"); ok {
			separate = []string{"-C", rest}
		}
		for _, args := range [][]string{{option}, separate} {
			_, err := Parse(append(slices.Clone(cargo), args...))
			if err == nil && want != "" || err != nil && err.Error() != want {
				t.Errorf("%q: %v, want %q", args, err, want)
			}
		}
	}
	p, err := Parse(append(leafArgs(), "-Clto=fat"))
	if err != nil || !p.lto {
		t.Errorf("joined LTO option ignored: %v", err)
	}
	if (Action{Args: append(leafArgs(), "-Cdebuginfo=2")}).Key() == (Action{Args: append(leafArgs(), "-Cdebuginfo=1")}).Key() {
		t.Error("a joined option is not part of the key")
	}
}
