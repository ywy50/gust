package rustcompile

import (
	"context"

	"encoding/json"
	"errors"

	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	compilerhost "gust/internal/compiler"
	"gust/internal/store"
)

// Version identifies the Rust toolchain exchange, independently of rustc's release.
const Version = "bundle-v4"

type Bundle struct {
	Exe, Interpreter string
	Runtime          []Library
	Files, Standard  []store.File
	LinkTools        []store.File `json:",omitempty"`
}

type Tool struct {
	Bundle
	Root, ID, Staged string
	version          string
	state            map[string]fs.FileInfo
	standard         map[string]store.File
	sysroot          *mountedSysroot
	assertions       []string // rustc's own checks of incremental reuse, for tests
}

func (b Bundle) Key() string {
	data, _ := json.Marshal(b)
	return store.Sum(append([]byte("gust-rust-tool-v1\x00"), data...))
}

func (b Bundle) Root() string { return filepath.Dir(filepath.Dir(b.Exe)) }

func (b Bundle) StdDir() string {
	return filepath.Join(b.Root(), "lib", "rustlib", Host, "lib")
}

func (b Bundle) bundledLinkerPaths() [2]string {
	dir := filepath.Join(filepath.Dir(b.StdDir()), "bin")
	return [2]string{filepath.Join(dir, "gcc-ld", "ld.lld"), filepath.Join(dir, "rust-lld")}
}

// Check constrains the manifest to the toolchain's known paths. The runtime
// is installed once, while individual actions select sysroot files and
// bundled linker tools from their manifests.
func (b Bundle) Check() error {
	if !sandboxPath(b.Exe) || !strings.HasSuffix(b.Exe, "/bin/rustc") || !sandboxPath(b.Root()) ||
		!slices.Contains([]string{"/lib64/ld-linux-x86-64.so.2", "/lib/ld-linux-x86-64.so.2"}, b.Interpreter) ||
		store.Validate(b.Files) != nil || store.Validate(b.Standard) != nil {
		return errors.New("invalid Rust toolchain manifest")
	}
	needed := map[string]bool{b.Exe: true}
	names := map[string]bool{}
	for _, lib := range b.Runtime {
		if !sandboxPath(lib.Path) || !libraryName.MatchString(lib.Name) || !runtimeFile(lib.Name, lib.Path) ||
			names[lib.Name] || !systemPath(lib.Path) && !below(lib.Path, filepath.Join(b.Root(), "lib")) {
			return errors.New("invalid Rust compiler library")
		}
		needed[lib.Path], names[lib.Name] = true, true
	}
	if !names["ld-linux-x86-64.so.2"] {
		return errors.New("missing Rust runtime loader")
	}
	for _, f := range b.Files {
		if path := "/" + f.Path; !needed[path] {
			return errors.New("undeclared Rust toolchain file")
		} else {
			delete(needed, path)
		}
	}
	if len(needed) != 0 {
		return errors.New("incomplete Rust toolchain manifest")
	}
	for _, f := range b.Standard {
		if !below("/"+f.Path, b.StdDir()) {
			return errors.New("invalid Rust sysroot file")
		}
	}
	if len(b.LinkTools) != 0 {
		paths := b.bundledLinkerPaths()
		if len(b.LinkTools) != len(paths) || store.Validate(b.LinkTools) != nil {
			return errors.New("invalid bundled Rust linker manifest")
		}
		for i, f := range b.LinkTools {
			if "/"+f.Path != paths[i] || !f.Exec {
				return errors.New("unverified bundled Rust linker tool")
			}
		}
	}
	return nil
}

var libraryName = regexp.MustCompile(`^[A-Za-z0-9_+-]+(?:\.[A-Za-z0-9_+-]+)*\.so(?:\.[A-Za-z0-9_+-]+)*$`)

// Inspect fingerprints the resolved native compiler and associated files once
// per Cargo invocation. Neither a version string nor a compiler's package
// name establishes interchangeability.
func Inspect(ctx context.Context, compiler string) (Tool, error) {
	var t Tool
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" || !sandboxPath(compiler) || filepath.Base(compiler) != "rustc" {
		return t, errors.New("unsupported Rust compiler host")
	}
	exe, err := filepath.EvalSymlinks(compiler)
	if err != nil || exe != compiler {
		return t, errors.New("Rust compiler uses an indirection")
	}
	cmd := exec.CommandContext(ctx, exe, "-vV")
	cmd.Env = []string{"LC_ALL=C"}
	v, err := cmd.Output()
	if err != nil || !slices.Contains(strings.Split(string(v), "\n"), "host: "+Host) {
		return t, errors.New("unsupported native Rust compiler")
	}
	first, _, _ := strings.Cut(string(v), "\n")
	t.version = strings.TrimPrefix(first, "rustc ")
	t.Exe = exe
	t.Root = t.Bundle.Root()
	cmd = exec.CommandContext(ctx, exe, "--print", "sysroot")
	cmd.Env = []string{"LC_ALL=C"}
	path, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(path)) != t.Root {
		return t, errors.New("Rust compiler uses an unsupported sysroot layout")
	}
	t.Interpreter, err = compilerhost.Interpreter(exe)
	if err != nil {
		return t, err
	}
	t.Runtime, err = t.libraries(ctx, nil)
	if err != nil {
		return t, err
	}
	t.state = make(map[string]fs.FileInfo)
	t.standard = make(map[string]store.File)
	describe := func(path string) (store.File, error) {
		st, err := os.Lstat(path)
		if err != nil {
			return store.File{}, err
		}
		if !st.Mode().IsRegular() {
			return store.File{}, errors.New("Rust toolchain contains a special file")
		}
		t.state[path] = st
		return store.Describe(path, strings.TrimPrefix(path, "/"))
	}
	paths := []string{exe}
	for _, lib := range t.Runtime {
		paths = append(paths, lib.Path)
	}
	slices.Sort(paths)
	for _, path := range slices.Compact(paths) {
		f, err := describe(path)
		if err != nil {
			return t, err
		}
		t.Files = append(t.Files, f)
	}
	var linkTools []store.File
	for _, path := range t.bundledLinkerPaths() {
		if resolved, err := filepath.EvalSymlinks(path); err != nil || resolved != path {
			break
		}
		f, err := describe(path)
		if err != nil || !f.Exec {
			break
		}
		linkTools = append(linkTools, f)
	}
	if len(linkTools) == len(t.bundledLinkerPaths()) {
		t.LinkTools = linkTools
		for _, f := range linkTools {
			t.standard["/"+f.Path] = f
		}
	}
	if err := filepath.WalkDir(t.StdDir(), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !rustArtifact(path) && !strings.HasSuffix(path, ".a") && !strings.HasSuffix(path, ".o") && !strings.HasSuffix(path, ".so") {
			return nil
		}
		f, err := describe(path)
		if err == nil {
			t.Standard = append(t.Standard, f)
			t.standard[path] = f
		}
		return err
	}); err != nil {
		return t, err
	}
	if err := t.Bundle.Check(); err != nil {
		return t, err
	}
	if err := t.VerifyRuntime(); err != nil {
		return t, err
	}
	t.ID = t.Bundle.Key()
	return t, nil
}

func (t Tool) VerifyRuntime() error {
	for _, f := range t.Files {
		if !t.unchanged("/" + f.Path) {
			return errors.New("Rust compiler or runtime changed")
		}
	}
	return nil
}

func (t Tool) unchanged(path string) bool {
	before := t.state[path]
	now, err := os.Lstat(path)
	return err == nil && before != nil && compilerhost.SameFile(before, now)
}

func (t Tool) libraries(ctx context.Context, env []string) ([]Library, error) {
	cmd := exec.CommandContext(ctx, "/usr/bin/ldd", t.Exe)
	cmd.Env = []string{"LC_ALL=C"}
	for _, item := range env {
		name, _, _ := strings.Cut(item, "=")
		switch {
		case name == "LD_LIBRARY_PATH":
			cmd.Env = append(cmd.Env, item)
		case strings.HasPrefix(name, "LD_"), name == "GLIBC_TUNABLES", name == "RUSTC_BOOTSTRAP",
			name == "RUSTC_LOG", name == "RUSTC_FORCE_INCREMENTAL", name == "LLVM_PROFILE_FILE",
			name == "RUSTFLAGS_BOOTSTRAP", name == "RUSTC_OVERRIDE_VERSION_STRING":
			return nil, errors.New("compiler runtime environment override")
		}
	}
	if _, err := os.Stat("/etc/ld.so.preload"); !os.IsNotExist(err) {
		return nil, errors.New("system dynamic loader preload")
	}
	data, err := cmd.Output()
	if err != nil {
		return nil, errors.New("could not resolve Rust compiler runtime")
	}
	resolved, err := compilerhost.ParseLibraries(data)
	if err != nil {
		return nil, err
	}
	var libs []Library
	for _, lib := range resolved {
		if !libraryName.MatchString(lib.Name) || !runtimeFile(lib.Name, lib.Path) ||
			!systemPath(lib.Path) && !below(lib.Path, filepath.Join(t.Root, "lib")) {
			return nil, errors.New("unverified Rust runtime library")
		}
		libs = append(libs, Library(lib))
	}
	slices.SortFunc(libs, func(a, b Library) int { return strings.Compare(a.Name, b.Name) })
	return libs, nil
}
