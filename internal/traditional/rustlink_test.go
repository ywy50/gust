package traditional

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"gust/internal/linker"
)

func TestRustLinkSetup(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("Linux x86-64 driver aliases")
	}
	f := setup(t)
	t.Chdir(f.dir)
	t.Setenv("CARGO_HOME", f.tmp)
	for _, k := range []string{"RUSTC_WRAPPER", "RUSTC_WORKSPACE_WRAPPER", "CARGO_BUILD_RUSTC_WRAPPER", "CARGO_BUILD_RUSTC_WORKSPACE_WRAPPER"} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
	t.Setenv("GUST_LINKER", "auto")
	t.Setenv("TMPDIR", f.tmp)
	cmd := &exec.Cmd{Env: []string{"RUSTC_WRAPPER=/automatic", "PATH=/tools"}}
	t.Run("disabled", func(t *testing.T) {
		t.Setenv("GUST_LINKER", "default")
		if prepareRustLink(cmd, "cargo", nil, Options{}) != nil {
			t.Fatal("modified default link")
		}
	})
	done := prepareRustLink(cmd, "cargo", nil, Options{TraceJSON: true})
	if done == nil || !slices.Contains(cmd.Env, rustNext+"=/automatic") || !slices.Contains(cmd.Env, rustTrace+"=json") ||
		!strings.HasSuffix(cmd.Env[len(cmd.Env)-1], "/"+RustLinkWrapper) {
		t.Fatalf("lost wrapper or trace: %q", cmd.Env)
	}
	done()
	t.Setenv("RUSTC_WRAPPER", "")
	if prepareRustLink(cmd, "cargo", nil, Options{}) != nil {
		t.Fatal("ignored explicitly disabled wrapper")
	}
	if _, err := installRustAliases(f.tmp, false); err != nil {
		t.Fatal(err)
	}
	if _, err := installRustAliases(f.tmp, false); err == nil {
		t.Fatal("overwrote aliases")
	}
	for _, tmp := range []string{filepath.Join(f.dir, "missing"), filepath.Join(f.dir, "has:colon")} {
		if strings.Contains(tmp, ":") {
			if err := os.Mkdir(tmp, 0700); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("TMPDIR", tmp)
		if prepareRustLink(cmd, "rustc", []string{"main.rs"}, Options{}) != nil {
			t.Fatal("accepted unsafe directory")
		}
	}
}

func TestRustLinkRoutes(t *testing.T) {
	f := rustFixture(t)
	f.env = append(f.env, "GUST_LINKER=invalid")
	if _, diag := f.run(2, "cargo", "build"); !strings.Contains(diag, "GUST_LINKER") {
		t.Fatalf("missing setting diagnostic: %q", diag)
	}
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("Linux x86-64 rust link routes")
	}
	f.env = append(f.env, "GUST_LINKER=auto")
	f.script("rustc", `printf 'compiler'
case "$PATH" in "$TMPDIR"/gust-rust-link-*) printf ' aliases';; esac`)
	if out, _ := f.run(0, "rustc", "main.rs"); out != "compiler aliases" {
		t.Fatalf("missing aliases: %q", out)
	}
	if out, _ := f.run(0, "rustc", "-Clinker=cc", "main.rs"); out != "sccache[1] compiler" {
		t.Fatalf("lost automatic wrapper: %q", out)
	}
	f.script("cargo", `printf '%s' "${RUSTC_WRAPPER##*/}"`)
	if out, _ := f.run(0, "cargo", "build"); out != RustLinkWrapper {
		t.Fatalf("missing Rust link wrapper: %q", out)
	}
	f.env = append(f.env, "BYPASS=1")
	if out, _ := f.run(0, "rustc", "main.rs"); out != "compiler" {
		t.Fatalf("wrapped --no-cache: %q", out)
	}
}

func TestRustLinkDispatchErrors(t *testing.T) {
	dir, tools := t.TempDir(), t.TempDir()
	t.Setenv(RustLinkDir, dir)
	t.Setenv(rustTrace, "text")
	t.Setenv(rustNext, "/missing-wrapper")
	t.Setenv("RUSTC_WRAPPER", "previous")
	t.Setenv("GUST_INTERNAL_RUST_SOCKET", "")
	t.Setenv("PATH", tools)
	t.Setenv("GUST_LINKER", "invalid")
	if err := os.WriteFile(filepath.Join(dir, "events"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if code, ok := RustLink(t.Context(), RustLinkWrapper, nil); !ok || code != 2 {
		t.Fatal(code, ok)
	}
	if code := rustCompiler(dir, []string{"rustc", "-Clinker=cc", "a.rs"}, linker.Options{}); code != 127 ||
		os.Getenv("RUSTC_WRAPPER") != "/missing-wrapper" || os.Getenv(RustLinkDir) != "" {
		t.Fatal("lost automatic wrapper or retained internal settings")
	}
	if code := rustCompiler(dir, []string{"missing", "a.rs"}, linker.Options{}); code != 127 || !strings.HasPrefix(os.Getenv("PATH"), dir+":") {
		t.Fatal("did not activate aliases")
	}
	for _, name := range []string{"rustc", "cc"} {
		if err := os.WriteFile(filepath.Join(tools, name), []byte("invalid"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if code := rustCompiler(dir, []string{"rustc", "-vV"}, linker.Options{}); code != 126 {
		t.Fatal(code)
	}
	for _, tc := range []struct {
		driver string
		args   []string
		code   int
	}{
		{"gcc", nil, 127}, {"cc", []string{"-c"}, 126},
		{"cc", []string{"-m64", "file.o", "-nodefaultlibs", "-L", "/rustlib/x86_64-unknown-linux-gnu/lib", "-o", filepath.Join(tools, "a")}, 2},
	} {
		t.Setenv(RustLinkDir, dir)
		t.Setenv("PATH", dir+":"+tools)
		if code, ok := RustLink(t.Context(), tc.driver, tc.args); !ok || code != tc.code || os.Getenv("PATH") != tools {
			t.Fatal(tc.driver, code, ok)
		}
	}
	if _, ok := RustLink(t.Context(), "gust", nil); ok {
		t.Fatal("intercepted a normal invocation")
	}
}
