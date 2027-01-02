package rustcompile

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"time"

	"gust/internal/compiler"
	"gust/internal/store"
)

// ErrCompile is an ordinary error in the source. rustc leaves the state of the
// last successful compilation unchanged.
var ErrCompile = errors.New("worker Rust compile")

var ErrCPU = errors.New("worker CPU is incompatible with this Rust toolchain")

var linkerIllegalInstruction = regexp.MustCompile(`(?i)\bsignal\s*:?\s*4\b|\bSIGILL\b|\billegal instruction\b`)

type rustDiagnostic struct {
	Level, Message string
	Children       []struct{ Message string }
}

func illegalInstruction(err error, stderr string, nativeLink bool) bool {
	if compiler.SignalILL(err) {
		return true
	}
	if !nativeLink {
		return false
	}
	for line := range strings.SplitSeq(stderr, "\n") {
		var diagnostic rustDiagnostic
		if json.Unmarshal([]byte(line), &diagnostic) != nil || diagnostic.Level != "error" ||
			!strings.HasPrefix(diagnostic.Message, "linking with ") {
			continue
		}
		if linkerIllegalInstruction.MatchString(diagnostic.Message) {
			return true
		}
		for _, child := range diagnostic.Children {
			if linkerIllegalInstruction.MatchString(child.Message) {
				return true
			}
		}
	}
	return false
}

// Compile runs rustc inside an empty mount namespace exposing only declared inputs, toolchain, and outdir.
// An incremental compilation continues from state, or from nothing if it is empty.
func (a Action) Compile(ctx context.Context, t Tool, s *store.Store, state string, compilerTime *time.Duration) (store.Result, error) {
	var result store.Result
	p, err := a.Validate()
	if err != nil {
		return result, err
	}
	if err := a.CheckTool(t); err != nil {
		return result, err
	}
	work, err := os.MkdirTemp(filepath.Join(s.Dir, "tmp"), "rust-job-")
	if err != nil {
		return result, err
	}
	defer os.RemoveAll(work)
	root := filepath.Join(work, "root")
	out := filepath.Join(work, "out")
	inputs := t.Inputs(a.Files)
	if err := s.Stage(inputs, root); err != nil {
		return result, err
	}
	var mounts []string
	if len(inputs) != len(a.Files) {
		mounts, err = t.sysroot.mounts(root)
		if err != nil {
			return result, err
		}
	}
	originalOut := filepath.Join(root, p.OutDir)
	if err := os.Rename(originalOut, out); err != nil && !os.IsNotExist(err) {
		return result, err
	}
	for _, dir := range []string{out, filepath.Join(root, p.OutDir), filepath.Join(root, "gust-toolchain"),
		filepath.Join(root, "proc"), filepath.Join(root, "dev"), filepath.Join(root, "gust-runtime", "tmp"),
		filepath.Join(root, filepath.Dir(a.Interpreter)), filepath.Join(root, filepath.Dir(a.Compiler))} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return result, err
		}
	}
	dirs := append(slices.Clone(p.deps), p.native...)
	dirs = append(dirs, a.PathDirs...)
	for _, dir := range append(dirs, a.GeneratedDir) {
		if dir == "" {
			continue
		}
		path := filepath.Join(root, dir)
		if below(dir, p.OutDir) {
			path = filepath.Join(out, strings.TrimPrefix(dir, p.OutDir))
		}
		if err := os.MkdirAll(path, 0700); err != nil {
			return result, err
		}
	}
	for _, name := range p.outputNames() {
		if _, err := os.Lstat(filepath.Join(out, name)); !os.IsNotExist(err) {
			return result, errors.New("Rust input overlaps an output")
		}
	}
	if err := os.WriteFile(filepath.Join(root, a.Compiler), nil, 0700); err != nil {
		return result, err
	}
	if a.Link != nil {
		for _, alias := range a.Link.Aliases {
			if err := compiler.InstallAlias(root, alias.Path, alias.Target); err != nil {
				return result, err
			}
		}
		for _, lib := range a.Link.Runtime {
			if err := compiler.InstallAlias(root, filepath.Join("/gust-runtime", lib.Name), lib.Path); err != nil {
				return result, err
			}
		}
	}
	linked := make(map[string]bool, len(t.Runtime))
	for _, lib := range t.Runtime {
		if !linked[lib.Path] {
			path := filepath.Join(root, lib.Path)
			if _, err := os.Lstat(path); os.IsNotExist(err) {
				if err := compiler.InstallAlias(root, lib.Path, filepath.Join("/gust-toolchain", lib.Path)); err != nil {
					return result, err
				}
			} else if err != nil {
				return result, err
			}
			linked[lib.Path] = true
		}
		if err := compiler.InstallAlias(root, filepath.Join("/gust-runtime", lib.Name), lib.Path); err != nil {
			return result, err
		}
		if lib.Name == "ld-linux-x86-64.so.2" && lib.Path != a.Interpreter {
			if err := compiler.InstallAlias(root, a.Interpreter, lib.Path); err != nil {
				return result, err
			}
		}
	}
	args := []string{"--unshare-all", "--die-with-parent", "--ro-bind", root, "/",
		"--proc", "/proc", "--dev", "/dev", "--tmpfs", "/gust-runtime/tmp",
		"--ro-bind", t.Staged, "/gust-toolchain", "--ro-bind", filepath.Join(t.Staged, a.Compiler), a.Compiler,
		"--bind", out, p.OutDir, "--chdir", a.Dir}
	args = append(args, mounts...)
	if p.incremental != "" {
		// An empty directory gives the output of a clean Cargo build, and its
		// contents disappear with the job. State is never an output.
		state = cmp.Or(state, filepath.Join(work, "incremental"))
		for _, dir := range []string{state, filepath.Join(root, p.incremental)} {
			if err := os.MkdirAll(dir, 0700); err != nil {
				return result, err
			}
		}
		args = append(args, "--bind", state, p.incremental)
	}
	var env []string
	for _, v := range a.Env {
		if v.Value != nil {
			env = append(env, v.Name+"="+*v.Value)
		}
	}
	if a.Link != nil {
		env = append(env, "PATH=/usr/bin:/bin")
	}
	if len(t.assertions) != 0 {
		env = append(env, "RUSTC_BOOTSTRAP=1")
	}
	envFile, err := compiler.Environment(work, env)
	if err != nil {
		return result, err
	}
	defer envFile.Close()
	args = append(args, "--args", "3", "--", a.Compiler)
	// Force client's resolved sysroot so mounted rustc_driver location does not skew sysroot inference.
	args = append(args, "--sysroot", t.Root)
	args = append(args, p.Args...)
	args = append(args, t.assertions...)
	cmd := exec.CommandContext(ctx, "/usr/bin/bwrap", args...)
	cmd.Env = []string{"LC_ALL=C"}
	cmd.ExtraFiles = []*os.File{envFile}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	start := time.Now()
	err = cmd.Run()
	*compilerTime = time.Since(start)
	if err != nil {
		diagnostics := stderr.String()
		if illegalInstruction(err, diagnostics, a.Link != nil) {
			return result, ErrCPU
		}
		if line, _, _ := strings.Cut(diagnostics, "\n"); strings.HasPrefix(line, "bwrap:") {
			return result, fmt.Errorf("Rust isolation: %.240s", line)
		}
		for line := range strings.SplitSeq(diagnostics, "\n") {
			var diagnostic rustDiagnostic
			if json.Unmarshal([]byte(line), &diagnostic) == nil && diagnostic.Level == "error" {
				for _, child := range diagnostic.Children {
					for detail := range strings.SplitSeq(child.Message, "\n") {
						if strings.Contains(detail, "unable to find") || strings.Contains(detail, "cannot find") ||
							strings.Contains(detail, "cannot execute") || strings.Contains(detail, "cannot open") {
							return result, fmt.Errorf("worker Rust link: %.240s", strings.TrimSpace(detail))
						}
					}
				}
				message, _, _ := strings.Cut(diagnostic.Message, "\n")
				if cmd.ProcessState.ExitCode() == 1 {
					return result, fmt.Errorf("%w: %.240s", ErrCompile, message)
				}
				return result, fmt.Errorf("worker Rust compiler failure: %.240s", message)
			}
			if strings.Contains(line, "error while loading shared libraries") {
				return result, fmt.Errorf("worker Rust runtime: %.240s", line)
			}
		}
		return result, fmt.Errorf("worker Rust compile or isolation: %w", err)
	}
	return a.collect(s, p, out, Reply{Stdout: stdout.Bytes(), Stderr: stderr.Bytes()})
}

// Local reports whether an unsandboxed compile is safe to cache (excludes proc macros and links).
func (a Action) Local() bool {
	return a.Link == nil && !slices.ContainsFunc(a.Files, func(f store.File) bool { return strings.HasSuffix(f.Path, ".so") })
}

// Collect stores the outputs of a compilation that ran on this machine.
func (a Action) Collect(s *store.Store, reply Reply) (store.Result, error) {
	p, err := a.Validate()
	if err != nil {
		return store.Result{}, err
	}
	if !a.Local() {
		return store.Result{}, errors.New("the compilation could read unknown files")
	}
	return a.collect(s, p, p.OutDir, reply)
}

func (a Action) collect(s *store.Store, p Invocation, out string, reply Reply) (store.Result, error) {
	var result store.Result
	names := p.outputNames()
	if err := a.checkDependencies(filepath.Join(out, names[0])); err != nil {
		return result, err
	}
	var err error
	if result.Reply, err = json.Marshal(reply); err != nil {
		return result, err
	}
	slices.Sort(names)
	for _, name := range names {
		path := filepath.Join(out, name)
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			return result, errors.New("missing or invalid Rust output")
		}
		f, err := store.Describe(path, name)
		if err != nil {
			return result, err
		}
		if err := s.Import(f, path); err != nil {
			return result, err
		}
		result.Files = append(result.Files, f)
	}
	_, err = a.CheckResult(result)
	return result, err
}
