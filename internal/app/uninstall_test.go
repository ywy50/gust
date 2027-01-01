package app

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"gust/internal/upgrade"
)

func TestUninstallOptions(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, args := range []string{"uninstall --yes --dry-run", "uninstall --yes --yes", "uninstall --yes=false", "uninstall --workers", "uninstall gust"} {
		if _, err := own(t.Context(), options{}, strings.Fields(args), "dev", "dev"); err == nil {
			t.Fatal("accepted", args)
		}
	}
	if _, err := own(t.Context(), options{names: "gust-test"}, []string{"uninstall"}, "dev", "dev"); err == nil {
		t.Fatal("allowed worker selection")
	}
	if _, err := own(t.Context(), options{}, []string{"uninstall", "--dry-run"}, "dev", "dev"); err == nil {
		t.Fatal("test binary accepted")
	}
}

func TestUninstallOutput(t *testing.T) {
	for _, removed := range []bool{false, true} {
		want := upgrade.Removal{Path: "/fixture/space here/gust", DryRun: !removed, Removed: removed}
		args := []string{"uninstall"}
		if removed {
			args = append(args, "--yes")
		}
		p, err := parse(args)
		if err != nil {
			t.Fatal(err)
		}
		remove := func(_ context.Context, confirm bool) (upgrade.Removal, error) {
			if confirm != removed {
				t.Fatal("wrong confirmation state")
			}
			return want, nil
		}
		var out bytes.Buffer
		if err := uninstall(t.Context(), options{}, p, &out, remove); err != nil || !strings.Contains(out.String(), want.Path) || strings.Contains(out.String(), "--yes") == removed {
			t.Fatalf("message %q, %v", out.String(), err)
		}
		out.Reset()
		p.json = true
		var got upgrade.Removal
		if err := uninstall(t.Context(), options{}, p, &out, remove); err != nil || json.Unmarshal(out.Bytes(), &got) != nil || got != want {
			t.Fatalf("%+v %v", got, err)
		}
	}
}

func TestUninstallInstalledBinary(t *testing.T) {
	if runtime.GOOS != "linux" || os.Getuid() == 0 {
		t.Skip("requires an ordinary Linux user")
	}
	root := t.TempDir()
	home := filepath.Join(root, "private home")
	bin := filepath.Join(home, ".local/bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(bin, "gust")
	src := filepath.Join(root, "usr/bin/gust")
	if err := os.MkdirAll(filepath.Dir(src), 0700); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-trimpath", "-o", src, "../../cmd/gust").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	config := filepath.Join(home, ".config/gust/workers.json")
	cache := filepath.Join(home, ".cache/gust")
	skill := filepath.Join(home, ".agents/skills/gust")
	env := []string{"PATH=" + bin + ":/usr/bin:/bin", "HOME=" + home, "BINDIR=" + bin, "GUST_BIN=" + src,
		"GUST_CONFIG=" + config, "GUST_CACHE_DIR=" + cache, "XDG_RUNTIME_DIR=" + root + "/runtime",
		"GOCOVERDIR=" + os.Getenv("GOCOVERDIR")}
	install := func() {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "../../scripts/install.sh", "binary")
		cmd.Env = env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("install: %v %s", err, out)
		}
	}
	invoke := func(path string, code int, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), path, args...)
		cmd.Env = env
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != code {
			t.Fatalf("args %q: %v %s %s", args, err, &stdout, &stderr)
		}
		if code == 0 && stderr.Len() == 0 {
			return stdout.String()
		}
		if code != 0 && stdout.Len() == 0 {
			return stderr.String()
		}
		t.Fatalf("wrong stream: %q %q", &stdout, &stderr)
		return ""
	}
	install()
	preserve := []string{config, cache + "/blobs/keep", root + "/runtime/gust/session", bin + "/another", root + "/skill/SKILL.md"}
	for _, path := range preserve {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(skill), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root+"/skill", skill); err != nil {
		t.Fatal(err)
	}
	if out := invoke(dst, 0, "help", "uninstall"); !strings.Contains(out, "--dry-run") {
		t.Fatal(out)
	}
	if out := invoke(dst, 0, "schema", "uninstall"); !strings.Contains(out, "dry_run") || !strings.Contains(out, "--yes") {
		t.Fatal(out)
	}
	if out := invoke(dst, 0, "uninstall"); !strings.Contains(out, "Would remove only") {
		t.Fatal(out)
	}
	if out := invoke(dst, 2, "uninstall", "--yes", "--dry-run", "--json"); !strings.Contains(out, `"kind":"usage"`) {
		t.Fatal(out)
	}
	if out := invoke(src, 1, "uninstall", "--yes", "--json"); !strings.Contains(out, `"kind":"verification"`) {
		t.Fatal(out)
	}
	alias := filepath.Join(home, "alias")
	if err := os.Symlink(dst, alias); err != nil {
		t.Fatal(err)
	}
	if out := invoke(alias, 1, "uninstall", "--yes"); !strings.Contains(out, "symlink") {
		t.Fatal(out)
	}
	for _, flag := range []string{"--dry-run", "--yes"} {
		out := invoke(dst, 0, "uninstall", flag, "--json")
		var r upgrade.Removal
		if json.Unmarshal([]byte(out), &r) != nil || r.Path != dst || r.DryRun != (flag == "--dry-run") || r.Removed != (flag == "--yes") {
			t.Fatal(out)
		}
	}
	if _, err := os.Lstat(dst); !os.IsNotExist(err) {
		t.Fatal("executable remains", err)
	}
	install()
	if out := invoke(dst, 0, "uninstall", "--yes"); !strings.Contains(out, "Removed ") {
		t.Fatal(out)
	}
	for _, path := range preserve {
		if b, err := os.ReadFile(path); err != nil || string(b) != "keep" {
			t.Fatalf("changed unrelated path %s", path)
		}
	}
	if names, err := os.ReadDir(bin); err != nil || len(names) != 1 {
		t.Fatalf("staging leftovers: %v %v", names, err)
	}
	if path, err := os.Readlink(skill); err != nil || path != root+"/skill" {
		t.Fatal("changed existing skill link")
	}
	// The default path can itself point at a package-managed executable.
	if err := os.Symlink(src, dst); err != nil {
		t.Fatal(err)
	}
	invoke(dst, 1, "uninstall", "--yes")
	if path, err := os.Readlink(dst); err != nil || path != src {
		t.Fatal("changed package link")
	}
	invoke(src, 0, "version")
}
