package zig

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"syscall"
)

const makerProbe = "--gust-find-maker"
const bootstrapName = "gust-maker"

func (t Tool) findMaker(ctx context.Context, cache, key, id, shim string, args []string) (*exec.Cmd, error) {
	if maker := t.recallRunner(cache, key, id); maker != "" {
		return t.runnerCommand(ctx, maker, newSeed(), shim, args), nil
	}
	if t.canBootstrap(args) {
		maker := t.bootstrapMaker(ctx)
		if after, err := t.Fingerprint(cache); err != nil || after != id || startupKey(t.Exe) != key {
			return nil, errors.Join(errToolchainChanged, err)
		}
		if maker != "" {
			rememberRunner(cache, key, id, maker)
			return t.runnerCommand(ctx, maker, newSeed(), shim, args), nil
		}
	}
	runner, err := t.Runner(ctx, shim, cache, args)
	if err == nil {
		rememberRunner(cache, key, id, runner.Path)
	}
	return runner, err
}

// A native CPU query can create one object directory concurrently with
// discovery. Bound the check even for a global cache with millions of jobs.
func (t Tool) canBootstrap(args []string) bool {
	if ok, _ := BuildSupported(args); !ok || !compactNative || t.Version != "0.17.1" || !ownLibrary(t.Exe, t.Lib) {
		return false
	}
	for _, name := range []string{"ZIG_DEBUG_CMD", "ZIG_LIB_DIR", "ZIG_BUILD_RUNNER"} {
		if _, set := os.LookupEnv(name); set {
			return false
		}
	}
	if info, err := os.Lstat(filepath.Join(t.Lib, "compiler", "Maker.zig")); err != nil || !info.Mode().IsRegular() {
		return false
	}
	dir := filepath.Join(t.Global, "o")
	d, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return os.IsNotExist(err)
	}
	defer d.Close()
	names, err := d.Readdirnames(2)
	if err == io.EOF {
		return true
	}
	if err != nil || len(names) != 1 || !digestDir(names[0]) {
		return false
	}
	obj, err := os.OpenFile(filepath.Join(dir, names[0]), os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return false
	}
	defer obj.Close()
	files, err := obj.Readdirnames(3)
	return (err == nil || err == io.EOF) && !slices.ContainsFunc(files, func(name string) bool {
		return name != "native" && name != "native_zcu.o"
	})
}

// Compile only Zig's own Maker with its self-hosted backend. Project
// compiles receive the same arguments as with the stock discovery probe.
func (t Tool) bootstrapMaker(ctx context.Context) string {
	a := Action{Version: t.Version, Args: []string{
		"build-exe", "-OReleaseSafe", "-fstrip", "-fno-llvm", "-j" + strconv.Itoa(runtime.GOMAXPROCS(0)),
		"-Mroot=" + filepath.Join(t.Lib, "compiler", "Maker.zig"), "--name", bootstrapName,
	}}
	_, report, log, err := a.run(ctx, t, t.Lib, t.Global, nil, nil)
	if err != nil || len(log) != 0 || report.Hit || !slices.Contains(report.Inputs, "\x02compiler/Maker.zig") ||
		a.CheckInputs(report, t.Lib, t.Global) != nil {
		return ""
	}
	maker := filepath.Join(t.Global, "o", report.Digest, bootstrapName)
	info, err := os.Lstat(maker)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0 {
		return ""
	}
	cmd := t.runnerCommand(ctx, maker, newSeed(), t.Exe, []string{makerProbe})
	out, err := cmd.CombinedOutput()
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 ||
		!bytes.Contains(out, []byte("unrecognized argument: "+makerProbe)) {
		return ""
	}
	return maker
}
