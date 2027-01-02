package zig

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"gust/internal/store"
)

func (a Action) Compile(ctx context.Context, t Tool, dir, cache string, s *store.Store) (store.Result, error) {
	result, report, diagnostics, err := a.run(ctx, t, dir, cache, nil, nil)
	if err == nil && len(diagnostics) != 0 {
		err = fmt.Errorf("compiler diagnostics: %.300s", diagnostics)
	}
	if err == nil {
		err = a.CheckInputs(report, dir, cache)
	}
	if err == nil && a.CLibrary != "" {
		result.Reply, err = relativeCInputs(result.Reply, dir)
	}
	if err != nil {
		return store.Result{}, err
	}
	result.Files, err = captureOutputs(s, filepath.Join(cache, "o", report.Digest))
	return result, err
}

// captureOutputs collects digest-dir artifacts, skipping LLVM *_zcu.o/*_zcu.obj scratch beside primary outputs.
func captureOutputs(s *store.Store, dir string) ([]store.File, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	stems := make(map[string]bool, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasSuffix(name, "_zcu.o") || strings.HasSuffix(name, "_zcu.obj") {
			continue
		}
		stems[name] = true
		if ext := filepath.Ext(name); ext != "" {
			stem := strings.TrimSuffix(name, ext)
			stems[stem] = true
			if after, ok := strings.CutPrefix(stem, "lib"); ok && after != "" {
				stems[after] = true
			}
		}
	}
	return s.CaptureFiltered(dir, func(rel string) bool {
		if strings.Contains(rel, "/") {
			return false
		}
		for _, suffix := range []string{"_zcu.o", "_zcu.obj"} {
			if stem, ok := strings.CutSuffix(rel, suffix); ok && stems[stem] {
				return true
			}
		}
		return false
	})
}

// CompileForeign compiles a program with C code or native libraries. The
// result is valid even if doubt is set. Then it must not be stored.
func (p Plan) CompileForeign(ctx context.Context, t Tool, s *store.Store) (result store.Result, facts []Fact, doubt, err error) {
	if p.Translation() {
		return p.compileTranslation(ctx, t, s)
	}
	before := p.Before(s)
	started := time.Now()
	var env []string
	if cc := os.Getenv("CC"); cc != "" {
		env = append(env, "CC="+cc)
	}
	result, report, log, err := p.run(ctx, t, p.Dir, p.Cache, []string{"--verbose-link", "--verbose-cc"}, env)
	if err != nil {
		return result, nil, nil, err
	}
	for line := range strings.Lines(string(log)) {
		if !commandLine(t, line) {
			return result, nil, nil, fmt.Errorf("compiler diagnostics: %.300s", line)
		}
	}
	facts, doubt = p.Observe(t, report, log, started, before)
	dir := filepath.Join(p.Cache, "o", report.Digest)
	if p.Cache != p.Foreign.projectCache && bytes.Contains(result.Reply, []byte(filepath.Base(p.Cache))) {
		return result, nil, nil, errors.New("the compiler reply names Gust's private cache")
	}
	if err := p.publicNames(dir); err != nil {
		return result, nil, nil, err
	}
	result.Files, err = s.Capture(dir)
	return result, facts, doubt, err
}

// commandLine recognizes what Zig prints about the programs it calls.
func commandLine(t Tool, line string) bool {
	for _, prefix := range []string{t.Exe + " ", "zig ", "ld.lld ", "wasm-ld ", "lld-link ", "ld64.lld ", "ar rcs "} {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return strings.TrimSpace(line) == ""
}

type cpuCount struct{}

// CountCPU adds the CPU time of every compiler run under ctx to total,
// including one that is stopped early. Runs under ctx must not overlap.
func CountCPU(ctx context.Context, total *time.Duration) context.Context {
	return context.WithValue(ctx, cpuCount{}, total)
}

func (a Action) run(ctx context.Context, t Tool, dir, cache string, extra, env []string) (store.Result, Report, []byte, error) {
	args := append([]string(nil), a.Args...)
	if i := slices.Index(args, scriptRoot); i >= 0 {
		args[i] = "-Mroot=" + t.scriptRoot()
	}
	args = append(args, "--cache-dir", cache, "--global-cache-dir", t.Global, "--zig-lib-dir", t.Lib)
	if strings.HasPrefix(t.Version, "0.17.") {
		args = append(args, "--build-root", ".")
	}
	args = append(append(args, extra...), "--listen=-")
	cmd := exec.CommandContext(ctx, t.Exe, args...)
	cmd.Dir = dir
	cmd.Stdin = bytes.NewReader(UpdateExit[:])
	isolateCompiler(cmd)
	// Never forward worker or launcher credentials to the compiler.
	cmd.Env = compilerEnv(env)
	if a.SourceDateEpoch != "" {
		cmd.Env = append(cmd.Env, "SOURCE_DATE_EPOCH="+a.SourceDateEpoch)
	}
	var reply, diagnostics bytes.Buffer
	cmd.Stdout = &reply
	cmd.Stderr = &diagnostics
	err := cmd.Run()
	if total, ok := ctx.Value(cpuCount{}).(*time.Duration); ok && cmd.ProcessState != nil {
		*total += cmd.ProcessState.UserTime() + cmd.ProcessState.SystemTime()
	}
	if err != nil {
		return store.Result{}, Report{}, nil, fmt.Errorf("zig %s: %w: %.300s", args[0], err, diagnostics.String())
	}
	report, err := parse(reply.Bytes(), a.Version, a.Translation())
	return store.Result{Reply: reply.Bytes()}, report, diagnostics.Bytes(), err
}

// isolateCompiler lets a cancelled compile kill Zig and the linkers it started.
// A terminal stdin keeps Zig in the foreground group so Ctrl-C still reaches it.
func isolateCompiler(cmd *exec.Cmd) {
	var size [4]uint16
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, os.Stdin.Fd(), syscall.TIOCGWINSZ, uintptr(unsafe.Pointer(&size))); errno == 0 {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}

// compilerEnv keeps PATH, HOME and LC_ALL, and preserves TZ when the caller
// set it. Zig's C frontend formats __DATE__ and __TIME__ in that zone.
func compilerEnv(extra []string) []string {
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LC_ALL=C"}
	if tz, ok := os.LookupEnv("TZ"); ok {
		env = append(env, "TZ="+tz)
	}
	return append(env, extra...)
}
