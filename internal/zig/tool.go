package zig

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"gust/internal/store"
)

//go:embed native.zig
var nativeSource []byte

type Tool struct {
	Exe, Lib, Global, Version string
	Target, CPU               string
	prefix                    *compilerPrefix
}

var zonField = regexp.MustCompile(`(?m)^    \.([a-z_]+) = ("(?:[^"\\]|\\.)*"),$`)
var versionPattern = regexp.MustCompile(`^0\.(16|17)\.[0-9]+$`)
var seedPattern = regexp.MustCompile(`^0x[0-9a-f]+$`)

func Discover(ctx context.Context, exe, cache string) (Tool, error) {
	path := directCompiler(exe)
	return discover(ctx, exe, path, startupKey(path), cache, nil)
}

// DirectTool skips CPU discovery for builds with an explicit target and CPU.
// A wrapper may change flags outside the action, so require the compiler itself.
func DirectTool(ctx context.Context, exe string) (Tool, error) {
	path := directCompiler(exe)
	if path != "" {
		if t, err := environment(ctx, path); err == nil && t.Exe == path {
			return t, nil
		}
	}
	return Tool{}, errors.New("a direct Zig executable is required")
}

// Preflight overlaps toolchain fingerprint and runner lookup after zig env,
// joining them and the parallel CPU query before building.
func Preflight(ctx context.Context, exe, cache, shim string, args []string) (Tool, string, *exec.Cmd, error) {
	var (
		work                      sync.WaitGroup
		id                        string
		prefix                    *compilerPrefix
		runner                    *exec.Cmd
		fingerprintErr, runnerErr error
	)
	path := directCompiler(exe)
	key := startupKey(path)
	resolved, targetErr := discover(ctx, exe, path, key, cache, func(tool Tool) {
		known := make(chan struct{})
		work.Go(func() {
			defer close(known)
			id, prefix, fingerprintErr = tool.fingerprint(cache, false)
		})
		if shim == "" {
			return
		}
		work.Go(func() {
			if key == "" || path != tool.Exe || strings.HasPrefix(tool.Version, "0.16.") {
				runner, runnerErr = tool.Runner(ctx, shim, cache, args)
				return
			}
			// A remembered runner is valid only for this exact library.
			if <-known; fingerprintErr != nil {
				return
			}
			runner, runnerErr = tool.findMaker(ctx, cache, key, id, shim, args)
		})
	})
	work.Wait()
	if err := errors.Join(targetErr, fingerprintErr, runnerErr); err != nil {
		return Tool{}, "", nil, err
	}
	resolved.prefix = prefix
	return resolved, id, runner, nil
}

func environment(ctx context.Context, exe string) (Tool, error) {
	var tool Tool
	out, err := exec.CommandContext(ctx, exe, "env").Output()
	if err != nil {
		return tool, err
	}
	fields := map[string]string{}
	for _, m := range zonField.FindAllSubmatch(out, -1) {
		val, err := strconv.Unquote(string(m[2]))
		if err != nil {
			return tool, err
		}
		fields[string(m[1])] = val
	}
	tool = Tool{Exe: fields["zig_exe"], Version: fields["version"]}
	if !versionPattern.MatchString(tool.Version) || !filepath.IsAbs(tool.Exe) || fields["lib_dir"] == "" || fields["global_cache_dir"] == "" {
		return tool, errors.New("unsupported zig env or compiler version")
	}
	// Zig shortens in-project paths (even absolute env overrides); resolve before chdir.
	tool.Lib, err = filepath.Abs(fields["lib_dir"])
	if err != nil {
		return Tool{}, err
	}
	tool.Global, err = filepath.Abs(fields["global_cache_dir"])
	if err != nil {
		return Tool{}, err
	}
	tool.Target = fields["target"]
	return tool, nil
}

func writeSource(cache, name string, data []byte) (string, error) {
	// Keep probe/runner inside caller cache; refuse symlinks or special files.
	dir, err := filepath.Abs(cache)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	for _, part := range []string{"support", store.Sum(data)} {
		dir = filepath.Join(dir, part)
		if err := os.Mkdir(dir, 0700); err != nil {
			st, statErr := os.Lstat(dir)
			if statErr != nil || !st.IsDir() {
				return "", errors.New("invalid Zig support directory")
			}
		}
	}
	path := filepath.Join(dir, name)
	if st, err := os.Lstat(path); err == nil {
		if !st.Mode().IsRegular() {
			return "", errors.New("invalid Zig support file")
		}
		if st.Size() == int64(len(data)) {
			if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
				return path, nil
			}
		}
	}
	return path, store.Atomic(path, 0600, func(w io.Writer) error { _, err := w.Write(data); return err })
}

// BuildSupported reports whether Gust can serve this zig build. The reason
// explains a build that stays with Zig. Commands that compile nothing in the
// project, such as --help, have no reason.
func BuildSupported(args []string) (ok bool, reason string) {
	for _, s := range args {
		if s == "--" {
			break
		}
		switch flag, _, _ := strings.Cut(s, "="); flag {
		case "--help", "-h", "--list-steps", "-l", "--fetch", "--print-configuration", "--print-configuration-path":
			return false, ""
		case "--time-report", "--build-runner", "--zig-lib", "--zig-lib-dir":
			if reason == "" {
				reason = flag + " stays with Zig"
			}
		}
	}
	if reason == "" && os.Getenv("ZIG_BUILD_RUNNER") != "" {
		reason = "ZIG_BUILD_RUNNER stays with Zig"
	}
	// Zig then keeps its compilers running between rebuilds.
	if mode := LongRunning(args); reason == "" && mode != "" && Incremental(args) {
		reason = "-fincremental with " + mode + " stays with Zig"
	}
	return reason == "", reason
}

// LongRunning returns the flag that makes zig build wait for changes or
// requests. Without -fincremental, each rebuild starts ordinary compilers.
func LongRunning(args []string) string {
	for _, s := range args {
		if s == "--" {
			break
		}
		if flag, _, _ := strings.Cut(s, "="); slices.Contains([]string{"--watch", "--webui", "--fuzz", "--listen"}, flag) {
			return flag
		}
	}
	return ""
}

// Incremental reports whether zig build -fincremental covers every step that
// does not choose for itself in build.zig.
func Incremental(args []string) (on bool) {
	for _, s := range args {
		switch s {
		case "--":
			return on
		case "-fincremental":
			on = true
		case "-fno-incremental":
			on = false
		}
	}
	return on
}

// Runner swaps only the compiler path, keeping graph, packages, install, and execution local.
func (t Tool) Runner(ctx context.Context, shim, cache string, args []string) (*exec.Cmd, error) {
	if strings.HasPrefix(t.Version, "0.16.") {
		// Zig 0.16: patch a private copy of the stdlib runner only if exact assignment matches.
		data, err := os.ReadFile(filepath.Join(t.Lib, "compiler", "build_runner.zig"))
		if err != nil {
			return nil, err
		}
		needle := []byte(".zig_exe = zig_exe,")
		if bytes.Count(data, needle) != 1 {
			return nil, errors.New("unsupported Zig build runner")
		}
		replacement := []byte(".zig_exe = val: { _ = zig_exe; break :val " + strconv.Quote(shim) + "; },")
		path, err := writeSource(cache, "build_runner.zig", bytes.Replace(data, needle, replacement, 1))
		if err != nil {
			return nil, err
		}
		return exec.CommandContext(ctx, t.Exe, append([]string{"build", "--build-runner", path}, args...)...), nil
	}

	// Deliberately unknown flag makes Zig locate/build Maker without running build.zig.
	cmd := exec.CommandContext(ctx, t.Exe, "build", makerProbe)
	cmd.Env = append(os.Environ(), "ZIG_VERBOSE_CMD=1")
	out, _ := cmd.CombinedOutput()
	maker, seed, err := t.makerLine(string(out))
	if err != nil {
		return nil, err
	}
	return t.runnerCommand(ctx, maker, seed, shim, args), nil
}

func (t Tool) runnerCommand(ctx context.Context, maker, seed, shim string, args []string) *exec.Cmd {
	argv := []string{"build", "--zig-lib=" + t.Lib, "--zig=" + shim, "--global-cache=" + t.Global, "--seed=" + seed}
	return exec.CommandContext(ctx, maker, append(argv, args...)...)
}

func (t Tool) makerLine(out string) (string, string, error) {
	for line := range strings.SplitSeq(out, "\n") {
		line, ok := strings.CutPrefix(line, "info: ")
		if !ok {
			continue
		}
		// Validate all three cwd-resolved paths against the selected toolchain.
		maker, rest := makerArg(line)
		build, rest := makerArg(rest)
		libArg, rest := makerArg(rest)
		exeArg, rest := makerArg(rest)
		globalArg, rest := makerArg(rest)
		lib, foundLib := strings.CutPrefix(libArg, "--zig-lib=")
		global, foundGlobal := strings.CutPrefix(globalArg, "--global-cache=")
		if build != "build" || exeArg != "--zig="+t.Exe || !foundLib || !foundGlobal || maker == "" || lib == "" || global == "" {
			continue
		}
		maker, makerErr := filepath.Abs(maker)
		lib, libErr := filepath.Abs(lib)
		global, globalErr := filepath.Abs(global)
		if makerErr != nil || libErr != nil || globalErr != nil || lib != t.Lib || global != t.Global {
			continue
		}
		seedArg, _ := makerArg(rest)
		seed, ok := strings.CutPrefix(seedArg, "--seed=")
		dir := filepath.Dir(maker)
		if !ok || !seedPattern.MatchString(seed) || filepath.Base(maker) != "maker" || filepath.Dir(dir) != filepath.Join(t.Global, "o") || !digestDir(filepath.Base(dir)) {
			continue
		}
		return maker, seed, nil
	}
	return "", "", errors.New("cannot locate the matching Zig Maker")
}

// Parse plain and double-quoted Zig args without evaluating shell syntax.
func makerArg(line string) (string, string) {
	if tail, quoted := strings.CutPrefix(line, `"`); quoted {
		arg, rest, ok := strings.Cut(tail, `" `)
		if !ok || strings.Contains(arg, `"`) {
			return "", ""
		}
		return arg, rest
	}
	arg, rest, _ := strings.Cut(line, " ")
	return arg, rest
}

func digestDir(name string) bool {
	return len(name) == 32 && strings.Trim(name, "0123456789abcdef") == ""
}

func IsCompile(args []string) bool {
	return len(args) > 0 && slices.Contains([]string{"build-exe", "build-lib", "build-obj", "test", "test-obj"}, args[0])
}

func SupportedVersion(version string) bool { return versionPattern.MatchString(version) }
