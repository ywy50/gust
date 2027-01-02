package rustcompile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCargoLinkLibrariesReadsReachableScripts(t *testing.T) {
	root := t.TempDir()
	out := filepath.Join(root, "debug", "deps")
	build := filepath.Join(root, "debug", "build")
	script := filepath.Join(build, "native-lib-abc")
	if err := os.MkdirAll(script, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(script, "output"), []byte("cargo:rustc-link-lib=z\ncargo:rustc-link-lib=static=skip\n"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := cargoLinkLibraries(Invocation{Name: "native_lib", OutDir: out}, nil)
	if err != nil || len(got) != 1 || got[0] != "z" {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestCargoLinkLibrariesReportsUnreadableBuildDir(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read a mode 000 directory")
	}
	root := t.TempDir()
	out := filepath.Join(root, "debug", "deps")
	build := filepath.Join(root, "debug", "build")
	if err := os.MkdirAll(build, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(build, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(build, 0700) })
	if _, err := cargoLinkLibraries(Invocation{Name: "demo", OutDir: out}, nil); err == nil {
		t.Fatal("unreadable Cargo build directory returned no error")
	}
}

func TestCargoLinkLibrariesReportsTruncatedScriptOutput(t *testing.T) {
	root := t.TempDir()
	out := filepath.Join(root, "debug", "deps")
	script := filepath.Join(root, "debug", "build", "native-lib-abc")
	if err := os.MkdirAll(script, 0700); err != nil {
		t.Fatal(err)
	}
	body := strings.Repeat("x", 70<<10) + "\ncargo:rustc-link-lib=z\n"
	if err := os.WriteFile(filepath.Join(script, "output"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := cargoLinkLibraries(Invocation{Name: "native_lib", OutDir: out}, nil); err == nil {
		t.Fatal("overlong Cargo build script line returned no error")
	}
}
