package rustcompile

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"gust/internal/store"
)

func Plan(ctx context.Context, t Tool, dir string, p Invocation, env []string, parent map[string]string, workspace string) (Action, error) {
	a := Action{ToolID: t.ID, Dir: dir, Compiler: t.Exe, Interpreter: t.Interpreter, Args: p.Args, Toolchain: &t.Bundle}
	request := Environment(env)
	allowed := hermeticConsumer(parent, request["CARGO_PKG_NAME"])
	if !allowed && p.hasSharedExtern() {
		// Do not run an arbitrary expansion a second time for dependency discovery.
		return a, errMacroInputs
	}
	a.PackageDir = request["CARGO_MANIFEST_DIR"]
	a.WorkspaceDir = workspace
	if !a.insideWorkspace(a.PackageDir) {
		a.WorkspaceDir = ""
	}
	if !absolute(dir) || !sandboxPath(a.PackageDir) || !a.sourceInput(sourceAt(dir, p.Source)) {
		return a, errors.New("crate source outside working directory")
	}
	libs, err := t.libraries(ctx, env)
	if err != nil {
		return a, err
	}
	if !slices.Equal(libs, t.Runtime) {
		return a, errors.New("Cargo changes the Rust compiler runtime")
	}
	if err := t.VerifyRuntime(); err != nil {
		return a, err
	}
	tmp, err := os.MkdirTemp("", "gust-rust-deps-")
	if err != nil {
		return a, err
	}
	defer os.RemoveAll(tmp)
	path := filepath.Join(tmp, "inputs.d")
	args := slices.Clone(p.Args)
	args[p.emit] = "--emit=dep-info=" + path
	// The scan must not touch the client's incremental state.
	args = append(withoutIncremental(args), "-Zbinary-dep-depinfo")
	cmd := exec.CommandContext(ctx, t.Exe, args...)
	cmd.Dir = dir
	cmd.Env = append(slices.Clone(env), "RUSTC_BOOTSTRAP=1")
	probeStart := time.Now()
	err = cmd.Run()
	a.ProbeTime = time.Since(probeStart)
	if err != nil {
		return a, fmt.Errorf("Rust dependency scan failed: %w", err)
	}
	deps, err := readDependencies(path, dir)
	if err != nil {
		return a, err
	}
	a.EnvReads, err = compileEnvironment(deps.env, request, parent)
	if err != nil {
		return a, err
	}
	a.Env = a.EnvReads
	a.GeneratedDir = request["OUT_DIR"]
	if a.GeneratedDir != "" && (a.GeneratedDir == parent["OUT_DIR"] || !sandboxPath(a.GeneratedDir) ||
		filepath.Base(a.GeneratedDir) != "out") {
		return a, errors.New("unverified Cargo OUT_DIR")
	}
	a.PathDirs = deps.dirs
	for _, path := range a.PathDirs {
		if !validDirectory(path) {
			return a, errors.New("unverified Rust dependency directory")
		}
	}
	var files []string
	var macros []string
	sysroot := t.StdDir()
	for _, path := range deps.paths {
		switch {
		case below(path, sysroot) && rustArtifact(path):
			files = append(files, path)
		case p.binaryInput(path):
			files = append(files, path)
			if strings.HasSuffix(path, ".so") {
				macros = append(macros, path)
			}
		case a.sourceInput(path):
			a.SourceFiles = append(a.SourceFiles, path)
			files = append(files, path)
		default:
			return a, fmt.Errorf("unverified Rust dependency path (%s)", filepath.Ext(path))
		}
	}
	outsidePackage := func(path string) bool { return !sourcePath(path, a.PackageDir, a.GeneratedDir) }
	if !slices.ContainsFunc(a.SourceFiles, outsidePackage) && !slices.ContainsFunc(a.PathDirs, outsidePackage) {
		a.WorkspaceDir = ""
	}
	files = append(files, p.externs...)
	native := map[string]store.File{}
	if p.isNativeLink() {
		for _, path := range deps.paths {
			if !strings.HasSuffix(path, ".rmeta") || !p.binaryInput(path) && !below(path, sysroot) {
				continue
			}
			rlib := strings.TrimSuffix(path, ".rmeta") + ".rlib"
			if info, err := os.Lstat(rlib); err == nil && info.Mode().IsRegular() {
				files = append(files, rlib)
			}
		}
		a.Link, err = planNativeLink(ctx, t, p, env, deps.paths)
		if err != nil {
			return a, err
		}
		for _, f := range a.Link.Files {
			path := "/" + f.Path
			native[path] = f
			files = append(files, path)
		}
	}
	for _, path := range p.externs {
		if strings.HasSuffix(path, ".so") {
			macros = append(macros, path)
		}
	}
	if len(macros) != 0 {
		if err := t.checkMacroLibraries(macros, allowed); err != nil {
			return a, err
		}
		a.Env = macroEnvironment(a.EnvReads, request, parent)
		a.PackageFiles, a.WorkspaceManifest, err = macroPackage(ctx, a.PackageDir)
		if err != nil {
			return a, err
		}
	}
	archives, err := p.nativeArchives(a.PackageDir, a.GeneratedDir)
	if err != nil {
		return a, err
	}
	files = append(files, archives...)
	a.PackageFiles, a.Unsent, err = withhold(a.PackageFiles, files, a.PackageDir, p.OutDir)
	if err != nil {
		return a, err
	}
	files = append(files, a.PackageFiles...)
	slices.Sort(files)
	files = slices.Compact(files)
	if err := checkInputs(a.PackageDir, files, native, t.standard); err != nil {
		return a, err
	}
	root, err := os.OpenRoot("/")
	if err != nil {
		return a, err
	}
	defer root.Close()
	for _, path := range files {
		if f, ok := native[path]; ok {
			a.Files = append(a.Files, f)
			continue
		}
		if f, ok := t.standard[path]; ok {
			if !t.unchanged(path) {
				return a, errors.New("Rust standard library changed")
			}
			a.Files = append(a.Files, f)
			continue
		}
		name := strings.TrimPrefix(path, "/")
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil || resolved != path {
			return a, errors.New("Rust input uses a symbolic link")
		}
		info, err := root.Lstat(name)
		if err != nil || !info.Mode().IsRegular() {
			return a, errors.New("Rust input is not a regular file")
		}
		f, err := store.Describe(path, name)
		if err != nil {
			return a, err
		}
		a.Files = append(a.Files, f)
	}
	if _, err := a.Validate(); err != nil {
		return a, err
	}
	return a, a.CheckTool(t)
}

func (p Invocation) nativeArchives(dir, generated string) ([]string, error) {
	var archives, systemDirs []string
	names := make(map[string]bool)
	for _, name := range p.static {
		names["lib"+name+".a"] = true
	}
	for _, search := range p.native {
		if systemPath(search + "/") {
			systemDirs = append(systemDirs, search)
			continue
		}
		entries, err := os.ReadDir(search)
		if err != nil {
			return nil, fmt.Errorf("could not inspect Rust native library directory: %w", err)
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasPrefix(entry.Name(), "lib") || !strings.HasSuffix(entry.Name(), ".a") {
				continue
			}
			path := filepath.Join(search, entry.Name())
			if !entry.Type().IsRegular() || !p.nativeInput(path, dir, generated) {
				return nil, errors.New("unverified Rust native archive")
			}
			archives = append(archives, path)
			names[entry.Name()] = true
		}
	}
	// A system search directory may contain thousands of unrelated archives.
	// Include only named static inputs and files that could shadow a staged archive.
	for _, search := range systemDirs {
		for name := range names {
			path := filepath.Join(search, name)
			info, err := os.Lstat(path)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil || !info.Mode().IsRegular() {
				return nil, errors.New("unverified Rust system archive")
			}
			archives = append(archives, path)
		}
	}
	slices.Sort(archives)
	return slices.Compact(archives), nil
}

func Environment(env []string) map[string]string {
	values := make(map[string]string, len(env))
	for _, item := range env {
		name, value, ok := strings.Cut(item, "=")
		if ok {
			values[name] = value
		}
	}
	return values
}

func reservedEnvironment(name string) bool {
	return strings.HasPrefix(name, "LD_") || strings.HasPrefix(name, "RUSTC_") ||
		strings.HasPrefix(name, "CARGO_REGISTRIES_") || strings.HasPrefix(name, "CARGO_REGISTRY_") ||
		strings.HasPrefix(name, "CARGO_BUILD_") || name == "CARGO_TARGET_DIR" ||
		strings.HasPrefix(name, "GUST_INTERNAL_") || name == "TMPDIR" || name == "LC_ALL" ||
		name == "GLIBC_TUNABLES"
}

func credentialEnvironment(name string) bool {
	name = strings.ToUpper(name)
	for _, part := range []string{"TOKEN", "PASSWORD", "SECRET", "API_KEY", "PRIVATE_KEY", "CREDENTIAL"} {
		if strings.Contains(name, part) {
			return true
		}
	}
	return false
}

func compileEnvironment(deps []Variable, request, parent map[string]string) ([]Variable, error) {
	for _, v := range deps {
		value, set := request[v.Name]
		if !validVariable(v) || (v.Value != nil) != set || set && *v.Value != value {
			return nil, fmt.Errorf("compile-time environment %s is unsupported", v.Name)
		}
		if !set {
			continue
		}
		if initial, ok := parent[v.Name]; ok && initial == value || credentialEnvironment(v.Name) {
			return nil, fmt.Errorf("compile-time environment %s is private", v.Name)
		}
		for name, initial := range parent {
			if value != "" && initial == value && credentialEnvironment(name) {
				return nil, fmt.Errorf("compile-time environment %s is private", v.Name)
			}
		}
	}
	return deps, nil
}

type dependencies struct {
	paths, dirs []string
	env         []Variable
}

// Read the make rules and env-dep comments together. Paths with make
// escaping are currently ineligible because their spelling is ambiguous.
func readDependencies(path, dir string) (dependencies, error) {
	var d dependencies
	in, err := os.Open(path)
	if err != nil {
		return d, err
	}
	defer in.Close()
	data, err := io.ReadAll(io.LimitReader(in, store.MaxRecord+1))
	if err != nil {
		return d, errors.New("invalid Rust dependency file")
	}
	if len(data) > store.MaxRecord {
		return d, fmt.Errorf("Rust dependency file exceeds the limit of %d MiB", store.MaxRecord>>20)
	}
	var phony []string
	var haveRules bool
	for line := range strings.SplitSeq(string(data), "\n") {
		if line == "" {
			continue
		}
		if entry, ok := strings.CutPrefix(line, "# env-dep:"); ok {
			name, value, set := strings.Cut(entry, "=")
			if !identifier.MatchString(name) {
				return d, errors.New("invalid Rust environment dependency")
			}
			v := Variable{Name: name}
			if set {
				value = strings.NewReplacer(`\\`, `\`, `\n`, "\n", `\r`, "\r").Replace(value)
				v.Value = &value
			}
			d.env = append(d.env, v)
			continue
		}
		target, inputs, ok := strings.Cut(line, ":")
		if !ok || strings.Contains(target, "\\") || strings.Contains(inputs, "\\") {
			return d, errors.New("unsupported Rust dependency rule")
		}
		paths := strings.Fields(inputs)
		if len(paths) == 0 {
			paths = []string{target}
		} else {
			haveRules = true
		}
		for _, name := range paths {
			if strings.ContainsAny(name, "$#") {
				return d, errors.New("unsupported Rust dependency path")
			}
			if !filepath.IsAbs(name) {
				name = dir + "/" + name
			}
			d.dirs = append(d.dirs, traversedDirs(name)...)
			name = filepath.Clean(name)
			if !sandboxPath(name) {
				return d, errors.New("invalid Rust dependency path")
			}
			if inputs == "" {
				phony = append(phony, name)
			} else {
				d.paths = append(d.paths, name)
			}
		}
	}
	slices.Sort(d.paths)
	d.paths = slices.Compact(d.paths)
	slices.Sort(d.dirs)
	d.dirs = slices.Compact(d.dirs)
	slices.Sort(phony)
	if !haveRules || len(d.paths) == 0 || !slices.Equal(d.paths, slices.Compact(phony)) {
		return d, errors.New("incomplete Rust dependency report")
	}
	slices.SortFunc(d.env, func(a, b Variable) int { return strings.Compare(a.Name, b.Name) })
	return d, nil
}

func traversedDirs(name string) []string {
	if !strings.Contains(name, "/../") {
		return nil
	}
	var dirs []string
	parent := "/"
	for part := range strings.SplitSeq(name, "/") {
		if part == ".." {
			dirs = append(dirs, parent)
		}
		parent = filepath.Join(parent, part)
	}
	return dirs
}

func validDirectory(path string) bool {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != path {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func (a Action) VerifyInputs(t Tool) error {
	p, err := Parse(a.Args)
	if err != nil {
		return err
	}
	archives, err := p.nativeArchives(a.PackageDir, a.GeneratedDir)
	if err != nil {
		return err
	}
	for _, path := range archives {
		name := strings.TrimPrefix(path, "/")
		if _, found := slices.BinarySearchFunc(a.Files, name, func(file store.File, path string) int {
			return strings.Compare(file.Path, path)
		}); !found {
			return errors.New("Rust native archive search changed")
		}
	}
	if err := a.verifyUnsent(); err != nil {
		return err
	}
	if a.Link != nil {
		for _, alias := range a.Link.Aliases {
			path, err := filepath.EvalSymlinks(alias.Path)
			if err != nil || path != alias.Target {
				return errors.New("native linker input alias changed")
			}
		}
	}
	for _, path := range a.PathDirs {
		if !validDirectory(path) {
			return errors.New("Rust dependency directory changed")
		}
	}
	for _, f := range a.Files {
		path := "/" + f.Path
		if expected, ok := t.standard[path]; ok {
			if expected != f || !t.unchanged(path) {
				return errors.New("Rust standard library changed")
			}
			continue
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil || resolved != path {
			return errors.New("Rust input path changed")
		}
		got, err := store.Describe(path, f.Path)
		if err != nil || got != f {
			return errors.New("Rust input contents changed")
		}
	}
	return nil
}

func (a Action) checkDependencies(path string) error {
	d, err := readDependencies(path, a.Dir)
	if err != nil {
		return err
	}
	if !slices.Equal(d.paths, a.SourceFiles) || !slices.Equal(d.dirs, a.PathDirs) || !reflect.DeepEqual(d.env, a.EnvReads) {
		return errors.New("worker Rust dependencies differ from the client scan")
	}
	return nil
}
