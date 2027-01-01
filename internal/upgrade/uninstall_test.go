package upgrade

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"gust/internal/report"
)

func mustUninstall(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func userBinary(t *testing.T) (target, string) {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	mustUninstall(t, err)
	dir := filepath.Join(home, ".local/bin")
	mustUninstall(t, os.MkdirAll(dir, 0700))
	path := filepath.Join(dir, "gust")
	put(t, path, []byte("fixture"), 0755)
	x, err := inspect(path)
	mustUninstall(t, err)
	return x, home
}

func TestUserBinaryRemoval(t *testing.T) {
	x, home := userBinary(t)
	dir := filepath.Dir(x.path)
	t.Setenv("PATH", dir)
	put(t, dir+"/keep", []byte("unrelated"), 0600)
	for _, confirm := range []bool{false, true} {
		got, err := x.uninstall(t.Context(), home, "gust", confirm)
		mustUninstall(t, err)
		if got.Path != x.path || got.DryRun == confirm || got.Removed != confirm {
			t.Fatalf("unexpected removal result %+v", got)
		}
		files, err := os.ReadDir(dir)
		mustUninstall(t, err)
		if confirm && (len(files) != 1 || files[0].Name() != "keep") || !confirm && (len(files) != 2 || files[0].Name() != "gust") {
			t.Fatal("wrong directory contents", files)
		}
	}
}

func TestRefuseUnverifiedRemoval(t *testing.T) {
	for _, scenario := range []string{"system", "custom", "missing", "alias", "hard-link", "linked-parent", "shared-home", "shared-binary", "changed", "busy", "cancelled", "wrong-home"} {
		t.Run(scenario, func(t *testing.T) {
			x, home := userBinary(t)
			path := x.path
			called := path
			ctx := t.Context()
			want := "fixture"
			switch scenario {
			case "system":
				// Simulate an installation outside the user's bin directory.
				x.path = filepath.Join(home, "usr/bin/gust")
			case "custom":
				called = filepath.Join(t.TempDir(), "gust")
				mustUninstall(t, os.Rename(path, called))
				x.path, path = called, called
			case "missing":
				called = filepath.Join(home, "missing")
			case "alias":
				called = filepath.Join(home, "alias")
				mustUninstall(t, os.Symlink(path, called))
			case "hard-link":
				mustUninstall(t, os.Link(path, filepath.Join(home, "second")))
				var err error
				x, err = inspect(path)
				mustUninstall(t, err)
			case "linked-parent":
				parent := filepath.Dir(path)
				mustUninstall(t, os.Rename(parent, parent+".original"))
				mustUninstall(t, os.Symlink(parent+".original", parent))
			case "shared-home":
				mustUninstall(t, os.Chmod(home, 0777))
			case "shared-binary":
				mustUninstall(t, os.Chmod(path, 0777))
			case "changed":
				want = "another executable"
				put(t, path+".new", []byte(want), 0755)
				mustUninstall(t, os.Rename(path+".new", path))
			case "busy":
				f, err := os.Open(path)
				mustUninstall(t, err)
				defer f.Close()
				mustUninstall(t, syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
			case "cancelled":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			case "wrong-home":
				home = ""
			}
			r, err := x.uninstall(ctx, home, called, true)
			if err == nil || r.Removed {
				t.Fatalf("unexpected result %+v %v", r, err)
			}
			if scenario == "busy" {
				var issue *report.Error
				if !errors.As(err, &issue) || issue.Kind != "busy" {
					t.Fatal(err)
				}
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != want {
				t.Fatalf("lost existing file: %q %v", data, err)
			}
		})
	}
}

func TestUninstallStagedReplacement(t *testing.T) {
	for _, kind := range []string{"file", "symlink", "directory", "missing", "closed"} {
		t.Run(kind, func(t *testing.T) {
			x, _ := userBinary(t)
			dir, err := os.OpenRoot(filepath.Dir(x.path))
			mustUninstall(t, err)
			defer dir.Close()
			mustUninstall(t, dir.Rename("gust", "saved"))
			switch kind {
			case "file":
				put(t, x.path, []byte("new"), 0755)
			case "symlink":
				mustUninstall(t, dir.Symlink("saved", "gust"))
			case "directory":
				mustUninstall(t, dir.Mkdir("gust", 0700))
			case "closed":
				mustUninstall(t, dir.Close())
			}
			err = x.removeChecked(dir)
			if err == nil {
				t.Fatal("removed replacement")
			}
			switch kind {
			case "file":
				if b, err := dir.ReadFile("gust"); err != nil || string(b) != "new" {
					t.Fatal("lost replacement")
				}
			case "symlink":
				if link, err := dir.Readlink("gust"); err != nil || link != "saved" {
					t.Fatal("lost symlink")
				}
			case "directory":
				matches, _ := filepath.Glob(filepath.Join(filepath.Dir(x.path), ".gust-uninstall-*", "gust"))
				if len(matches) != 1 || !strings.Contains(err.Error(), matches[0]) {
					t.Fatalf("missing recovery path: %v", err)
				}
			}
			if b, err := os.ReadFile(filepath.Join(filepath.Dir(x.path), "saved")); err != nil || string(b) != "fixture" {
				t.Fatal("deleted unrelated file")
			}
		})
	}
}

func TestRunningTestExecutableCannotUninstall(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if _, err := removeInstallation(t.Context(), true, false, nil); err == nil {
		t.Fatal("unsupported user or platform accepted")
	}
	if _, err := removeInstallation(t.Context(), true, true, func() (target, error) { return target{}, errChanged }); !errors.Is(err, errChanged) {
		t.Fatal("running-file check bypassed", err)
	}
	if _, err := Uninstall(t.Context(), false); err == nil {
		t.Fatalf("accepted test executable on %s", runtime.GOOS)
	}
}

func TestUninstallPermissionsAndLateLink(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root ignores user permission checks")
	}
	for _, tc := range []string{"directory unreadable", "directory read-only", "file unreadable", "late hard link"} {
		t.Run(tc, func(t *testing.T) {
			x, home := userBinary(t)
			dir := filepath.Dir(x.path)
			defer os.Chmod(dir, 0700)
			switch tc {
			case "directory unreadable":
				mustUninstall(t, os.Chmod(dir, 0300))
			case "directory read-only":
				mustUninstall(t, os.Chmod(dir, 0500))
			case "file unreadable":
				mustUninstall(t, os.Chmod(x.path, 0100))
			case "late hard link":
				mustUninstall(t, os.Link(x.path, dir+"/second"))
			}
			if _, err := x.uninstall(t.Context(), home, x.path, true); err == nil {
				t.Fatal("removed unsafe installation")
			}
			if _, err := os.Stat(x.path); err != nil {
				t.Fatal(err)
			}
		})
	}
}
