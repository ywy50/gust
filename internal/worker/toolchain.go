package worker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"gust/internal/store"
	"gust/internal/zig"
)

// Official Linux x86-64 archives. Changing this list requires a fingerprint
// comparison with the corresponding local distribution in the live test.
var pinned = map[string]string{
	"0.16.0": "70e49664a74374b48b51e6f3fdfbf437f6395d42509050588bd49abe52ba3d00",
	"0.17.0": "1cbe9df9f27e6b78d14ccbca43b6703a404ef79ef1c463de901d7f088d4e2026",
	"0.17.1": "3581863e3cbcfd0fce0efc682ce7e9e93da96668a977791d356a26d2a7e9b17a",
}

func resolveTool(ctx context.Context, s *store.Store, h Hello) (zig.Tool, error) {
	var zero zig.Tool
	if !zig.SupportedVersion(h.Version) {
		return zero, errors.New("unsupported Zig version")
	}
	verify := func(exe string) (zig.Tool, error) {
		path, err := filepath.EvalSymlinks(exe)
		if err != nil {
			return zero, err
		}
		output, err := exec.CommandContext(ctx, path, "version").Output()
		if err != nil {
			return zero, fmt.Errorf("zig version: %w", err)
		}
		if strings.TrimSpace(string(output)) != h.Version {
			return zero, errors.New("wrong Zig version")
		}
		t := zig.Tool{Exe: path, Lib: filepath.Join(filepath.Dir(path), "lib"), Version: h.Version, Global: filepath.Join(s.Dir, "zig", h.ToolID)}
		if err := os.MkdirAll(t.Global, 0700); err != nil {
			return zero, err
		}
		id, err := t.Fingerprint(s.Dir)
		if err != nil {
			return zero, err
		}
		if id != h.ToolID {
			return zero, errors.New("different compiler or standard library")
		}
		return t, nil
	}
	dir := filepath.Join(s.Dir, "tools", h.Version)
	installed := filepath.Join(dir, "zig")
	if _, err := os.Stat(installed); err == nil {
		if t, err := verify(installed); err == nil {
			return t, nil
		}
	}
	if exe, err := exec.LookPath("zig"); err == nil {
		if t, err := verify(exe); err == nil {
			return t, nil
		}
	}
	if _, err := os.Stat(installed); err == nil {
		return verify(installed)
	}
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" || pinned[h.Version] == "" {
		return zero, errors.New("no matching worker Zig, automatic install unavailable")
	}
	if err := download(ctx, dir, h.Version); err != nil {
		return zero, err
	}
	return verify(installed)
}

func download(ctx context.Context, dir, version string) error {
	checksum, ok := pinned[version]
	if !ok {
		return errors.New("Zig version has no pinned archive")
	}
	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(parent, ".zig-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	archive := filepath.Join(stage, "compiler.tar.xz")
	out := filepath.Join(stage, "dist")
	if err := os.Mkdir(out, 0700); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	url := "https://ziglang.org/download/" + version + "/zig-x86_64-linux-" + version + ".tar.xz"
	cmd := exec.CommandContext(ctx, "curl", "-q", "--proto", "=https", "--fail", "--silent", "--show-error", "--connect-timeout", "15", "--max-filesize", "100000000", "--retry", "2", "--output", archive, url)
	if b, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("download Zig %s: %w: %.240s", version, err, b)
	}
	f, err := store.Describe(archive, "compiler.tar.xz")
	if err != nil {
		return err
	}
	if f.Hash != checksum {
		return errors.New("worker Zig archive checksum mismatch")
	}
	cmd = exec.CommandContext(ctx, "tar", "-xJf", archive, "--strip-components=1", "-C", out)
	if b, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("extract Zig: %w: %.240s", err, b)
	}
	if err := os.Rename(out, dir); err != nil {
		if _, other := os.Stat(filepath.Join(dir, "zig")); other != nil {
			return err
		}
	}
	return nil
}
