package linker

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRustBundleRejection(t *testing.T) {
	t.Setenv("GUST_LINKER", "lld")
	var trace bytes.Buffer
	opts := Options{Rust: true, RustLLD: "-B/missing", TraceJSON: true, TraceWriter: &trace}
	if _, handled := Run(t.Context(), "/absent/gcc", nil, opts); handled || !strings.Contains(trace.String(), "default") {
		t.Fatalf("unsupported driver should keep its original arguments: %s", &trace)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if code, handled := Run(ctx, "/absent/gcc", nil, opts); !handled || code != 130 {
		t.Fatalf("cancelled bundle selection: code=%d handled=%t", code, handled)
	}
}

func TestRustLLDSearchAndInvalidation(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("native x86-64 Linux bundle")
	}
	gcc, err := exec.LookPath("gcc")
	if err != nil {
		t.Skip("requires GCC")
	}
	lld, err := exec.LookPath("ld.lld")
	if err != nil || !native(lld) {
		t.Skip("requires native LLD")
	}
	if _, err := exec.LookPath("g++"); err != nil {
		t.Skip("requires a C++ compiler")
	}
	root := t.TempDir()
	t.Setenv("GUST_CACHE_DIR", root)
	t.Setenv("GUST_LINKER", "auto")
	dir := filepath.Join(root, "gcc-ld")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	prefix := "-B" + dir
	if err := probeRustLLD(t.Context(), gcc, prefix); err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("missing bundle picked a system linker: %v", err)
	}
	// Exercise separate native shim and linker identities on distributions
	// that ship only a system LLD.
	shim, target := filepath.Join(dir, "ld.lld"), filepath.Join(root, "rust-lld")
	cmd := exec.CommandContext(t.Context(), gcc, "-x", "c", "-", "-o", shim)
	cmd.Stdin = strings.NewReader(`#include <stdlib.h>
#include <unistd.h>
int main(int argc, char **argv) { execv(getenv("TEST_LLD"),argv); return 77; }
`)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile shim: %v %s", err, out)
	}
	t.Setenv("TEST_LLD", target)
	if err := os.Symlink(lld, target); err != nil {
		t.Fatal(err)
	}
	if err := probeRustLLD(t.Context(), gcc, prefix+"/./"); err == nil || !strings.Contains(err.Error(), "did not resolve") {
		t.Fatalf("accepted mismatched driver lookup: %v", err)
	}
	src, out := filepath.Join(root, "main.c"), filepath.Join(root, "program")
	if err := os.WriteFile(src, []byte("int main(void){return 0;}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var trace bytes.Buffer
	opts := Options{Rust: true, RustLLD: prefix, TraceWriter: &trace, TraceJSON: true}
	if code, handled := Run(t.Context(), gcc, []string{src, "-o", out}, opts); code != 0 || !handled ||
		!strings.Contains(trace.String(), "Rust sysroot") || !strings.Contains(trace.String(), "selected") || !native(out) {
		t.Fatalf("bundled LLD failed: code=%d handled=%t %s", code, handled, &trace)
	}
	if err := probeRustLLD(t.Context(), gcc, prefix); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/bin/false", target); err != nil {
		t.Fatal(err)
	}
	if err := probeRustLLD(t.Context(), gcc, prefix); err == nil || !strings.Contains(err.Error(), "link probe failed") {
		t.Fatalf("reused successful probe after rust-lld changed: %v", err)
	}
}
