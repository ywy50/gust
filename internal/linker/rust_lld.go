package linker

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// A self-contained Rust toolchain can have its own LLD even when there is
// no ld.lld on PATH. Ask the original driver where it will resolve the shim.
func probeRustLLD(ctx context.Context, driver, prefix string) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if clang, err := driverKind(ctx, driver); err != nil || clang {
		return errors.New("bundled Rust LLD requires a native GCC driver")
	}
	dir := strings.TrimPrefix(prefix, "-B")
	shim := filepath.Join(dir, "ld.lld")
	lld := filepath.Join(filepath.Dir(filepath.Clean(dir)), "rust-lld")
	for _, path := range []string{shim, lld} {
		if _, err := exec.LookPath(path); err != nil || !native(path) {
			return errors.New("unavailable native Rust LLD bundle")
		}
	}
	cmd := exec.CommandContext(ctx, driver, prefix, "-print-prog-name=ld.lld")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil || strings.TrimSuffix(string(out), "\n") != shim {
		return errors.New("driver did not resolve the Rust LLD shim")
	}
	_, err = qualify(ctx, driver, "lld", "-fuse-ld=lld", probeMarker(driver, shim, lld), prefix)
	return err
}
