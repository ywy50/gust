package upgrade

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"gust/internal/report"
)

// Removal describes the one binary checked by uninstall.
type Removal struct {
	Path    string `json:"path"`
	DryRun  bool   `json:"dry_run"`
	Removed bool   `json:"removed"`
}

const uninstallHint = "Use the directly installed ~/.local/bin/gust as its owner. For packaged installs use your package manager"

var errRemovalChanged = errors.New("installation changed during uninstall")

// Uninstall never accepts a caller-supplied destination. On Linux executable
// verifies the current inode against /proc/self/exe, even after replacement.
func Uninstall(ctx context.Context, confirm bool) (Removal, error) {
	allowed := runtime.GOOS == "linux" && os.Getuid() != 0 && os.Getuid() == os.Geteuid() && os.Getgid() == os.Getegid()
	return removeInstallation(ctx, confirm, allowed, executable)
}

func removeInstallation(ctx context.Context, confirm, allowed bool, locate func() (target, error)) (Removal, error) {
	if !allowed {
		return Removal{}, report.New("verification", uninstallHint, "automatic uninstall requires an unprivileged Linux user")
	}
	t, err := locate()
	if err != nil {
		return Removal{}, report.As("verification", uninstallHint, err)
	}
	result, err := t.uninstall(ctx, os.Getenv("HOME"), os.Args[0], confirm)
	return result, report.As("verification", uninstallHint, err)
}

func owned(st os.FileInfo) bool {
	return st.Sys().(*syscall.Stat_t).Uid == uint32(os.Getuid()) && st.Mode().Perm()&0022 == 0
}

func removable(st os.FileInfo) bool {
	return owned(st) && st.Mode().IsRegular() && st.Mode()&(os.ModeSetuid|os.ModeSetgid) == 0 &&
		st.Mode().Perm()&0100 != 0 && st.Sys().(*syscall.Stat_t).Nlink == 1
}

func (t target) uninstall(ctx context.Context, home, arg string, confirm bool) (Removal, error) {
	var r Removal
	if !filepath.IsAbs(home) || home == "/" || filepath.Clean(home) != home || t.path != filepath.Join(home, ".local/bin/gust") {
		return r, errors.New("refusing to uninstall outside the default user location ~/.local/bin/gust")
	}
	called, err := exec.LookPath(arg)
	if err != nil || strings.Contains("/"+called+"/", "/../") {
		return r, errors.New("cannot verify how Gust was invoked")
	}
	called, err = filepath.Abs(called)
	if err != nil || called != t.path {
		return r, errors.New("refusing to uninstall through an alias or symlink")
	}
	parent := filepath.Dir(t.path)
	if real, err := filepath.EvalSymlinks(parent); err != nil || real != parent {
		return r, errors.New("installation directory contains a symlink or is unavailable")
	}
	for _, path := range []string{home, filepath.Dir(parent), parent} {
		st, err := os.Lstat(path)
		if err != nil || !st.IsDir() || !owned(st) {
			return r, errors.New("expected user-owned directories without group or other write access")
		}
	}
	if !removable(t.original) {
		return r, errors.New("expected a single-link user-owned executable without elevated permissions or shared write access")
	}
	dir, err := os.OpenRoot(parent)
	if err != nil {
		return r, err
	}
	defer dir.Close()
	file, err := dir.OpenFile("gust", os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return r, err
	}
	defer file.Close()
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return r, report.New("busy", "Wait for the other update or uninstall to finish", "cannot lock the installed executable: %w", err)
	}
	locked, err := file.Stat()
	if err != nil || !removable(locked) || !os.SameFile(t.original, locked) || !unchanged(t.original, func() (os.FileInfo, error) { return os.Lstat(t.path) }) ||
		!unchanged(t.original, func() (os.FileInfo, error) { return dir.Lstat("gust") }) {
		return r, errRemovalChanged
	}
	if err := ctx.Err(); err != nil {
		return r, err
	}
	if confirm {
		if err := t.removeChecked(dir); err != nil {
			return r, err
		}
	}
	return Removal{Path: t.path, DryRun: !confirm, Removed: confirm}, nil
}

// A non-cooperating installer can replace the name despite the advisory lock.
// Isolate the selected entry, then check the actual file we would unlink.
func (t target) removeChecked(dir *os.Root) error {
	stage := ".gust-uninstall-" + rand.Text()
	if err := dir.Mkdir(stage, 0700); err != nil {
		return err
	}
	defer dir.Remove(stage)
	saved := filepath.Join(stage, "gust")
	if err := dir.Rename("gust", saved); err != nil {
		return err
	}
	st, err := dir.Lstat(saved)
	if err == nil && removable(st) && unchanged(t.original, func() (os.FileInfo, error) { return st, nil }) {
		if err = dir.Remove(saved); err == nil {
			return nil
		}
	} else {
		err = errRemovalChanged
	}
	// Restore only to a vacant name, never overwrite a concurrent install.
	if restore := dir.Link(saved, "gust"); restore != nil {
		return report.New("internal", "Inspect both paths before moving the retained file", "%v. Kept %q because %q could not be restored: %w", err, filepath.Join(dir.Name(), saved), t.path, restore)
	}
	return errors.Join(err, dir.Remove(saved))
}
