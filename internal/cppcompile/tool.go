package cppcompile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"

	"gust/internal/compiler"
	"gust/internal/store"
)

type Bundle struct {
	Exe, Frontend, Assembler, Objcopy string
	Loader                            string
	Runtime                           []compiler.Library
	Files                             []store.File
	Clang                             bool `json:",omitempty"`
	FilC                              bool `json:",omitempty"`
}

type Tool struct {
	Bundle
	native func() (Native, error)
	state  map[string]fs.FileInfo
}

func (b Bundle) Key() string {
	data, _ := json.Marshal(b)
	if b.FilC {
		return store.Sum(append([]byte("gust-filc-tool-v1\x00"), data...))
	}
	if b.Clang {
		return store.Sum(append([]byte("gust-clang-tool-v1\x00"), data...))
	}
	return store.Sum(append([]byte("gust-gcc-tool-v1\x00"), data...))
}

func (b Bundle) programs() []string {
	if b.Clang {
		return []string{b.Frontend}
	}
	return []string{b.Exe, b.Frontend, b.Assembler, b.Objcopy}
}

func (b Bundle) compilerName() string {
	if b.FilC {
		return "Fil-C"
	}
	if b.Clang {
		return "Clang"
	}
	return "GCC"
}

var libraryName = regexp.MustCompile(`^[A-Za-z0-9_+.-]+$`)

func systemProgram(path string) bool {
	// Ubuntu 24.04 keeps cc1 and cc1plus in libexec.
	return absolute(path) && (within(path, "/usr/bin") || within(path, "/bin") || within(path, "/usr/lib/gcc") || within(path, "/usr/libexec/gcc"))
}

var crossTargets = []string{"aarch64-linux-gnu", "mipsel-linux-gnu"}

// CrossDrivers lists the exact bare names eligible for automatic PATH shims.
func CrossDrivers() []string {
	var names []string
	for _, target := range crossTargets {
		names = append(names, target+"-gcc", target+"-g++")
	}
	return names
}

func (b Bundle) crossTarget() string {
	driver := filepath.Base(b.Exe)
	for _, target := range crossTargets {
		if driver == target+"-gcc" || driver == target+"-g++" {
			return target
		}
	}
	return ""
}

func (b Bundle) cross() bool { return b.crossTarget() != "" }

func (b Bundle) binutil(path string) bool {
	target := b.crossTarget()
	if target == "" {
		return systemProgram(path)
	}
	for _, name := range []string{"as", "objcopy"} {
		if path == "/usr/"+target+"/bin/"+name || path == "/usr/bin/"+target+"-"+name {
			return true
		}
	}
	return false
}

func (b Bundle) supportsTarget(target string) bool {
	if prefix := b.crossTarget(); prefix != "" {
		return target == prefix
	}
	return strings.HasPrefix(target, "x86_64-") && strings.HasSuffix(target, "-linux-gnu")
}

// Cross GCC often reports a path through several parent directories. Only
// collapse those components if the kernel resolves both names to one file.
func (b Bundle) programPath(name, path string, valid func(string) bool) (string, error) {
	if path == name && !b.cross() {
		path = "/usr/bin/" + name
	}
	if b.cross() && filepath.IsAbs(path) {
		if clean := filepath.Clean(path); clean != path {
			actual, err := os.Stat(path)
			normalized, cleanErr := os.Stat(clean)
			if err != nil || cleanErr != nil || !os.SameFile(actual, normalized) {
				return "", errors.New("ambiguous GCC subprogram path")
			}
			path = clean
		}
	}
	if !valid(path) {
		return "", errors.New("unverified GCC subprogram")
	}
	return path, nil
}

const loader = "/lib64/ld-linux-x86-64.so.2"

// locale gives messages the same quotation marks as a UTF-8 terminal. The C
// library does not contain this data.
const locale = "/usr/lib/locale/C.utf8/LC_CTYPE"

func (b Bundle) Check() error {
	if b.Loader != loader || store.Validate(b.Files) != nil {
		return errors.New("invalid C toolchain manifest")
	}
	required := map[string]bool{locale: false}
	if b.FilC {
		if !b.filcLayout() {
			return errors.New("invalid Fil-C toolchain")
		}
		for _, path := range b.filcRuntime() {
			required[path] = false
		}
	} else if b.Clang {
		if !IsClang(b.Exe) || !IsClang(b.Frontend) || b.Assembler != "" || b.Objcopy != "" {
			return errors.New("invalid integrated Clang toolchain")
		}
	} else if !systemProgram(b.Exe) || !systemProgram(b.Frontend) || !b.binutil(b.Assembler) || !b.binutil(b.Objcopy) {
		return errors.New("invalid GCC toolchain manifest")
	}
	for _, program := range b.programs() {
		required[program] = true
	}
	names := make(map[string]bool)
	for _, lib := range b.Runtime {
		if names[lib.Name] || !libraryName.MatchString(lib.Name) || !strings.Contains(lib.Name, ".so") ||
			lib.Name != filepath.Base(lib.Name) || !absolute(lib.Path) || !within(lib.Path, "/usr/lib") {
			return errors.New("invalid GCC runtime library")
		}
		names[lib.Name] = true
		if _, ok := required[lib.Path]; !ok {
			required[lib.Path] = false
		}
	}
	if !names[filepath.Base(loader)] {
		return errors.New("missing GCC runtime loader")
	}
	for _, f := range b.Files {
		if b.FilC && (f.Size == 0 || "/"+f.Path == b.Frontend && f.Hash != filcDigest) {
			return errors.New("invalid Fil-C toolchain content")
		}
		wantExec, ok := required["/"+f.Path]
		if !ok || wantExec && !f.Exec {
			return errors.New("unverified GCC toolchain file")
		}
		delete(required, "/"+f.Path)
	}
	if len(required) != 0 {
		return errors.New("incomplete GCC toolchain")
	}
	return nil
}

func compilerCommand(ctx context.Context, exe string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/bin:/bin"}
	return cmd
}

func Inspect(ctx context.Context, exe, language string) (*Tool, error) {
	t := &Tool{Bundle: Bundle{Exe: exe, Loader: loader}, state: make(map[string]fs.FileInfo)}
	t.native = sync.OnceValues(func() (Native, error) { return t.detectNative(ctx) })
	if runtime.GOOS == "linux" && runtime.GOARCH == "amd64" && IsFilC(exe) {
		return t.inspectFilC(ctx)
	}
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" || !systemProgram(exe) && !IsClang(exe) {
		return nil, errors.New("C workers require a system compiler on Linux x86-64")
	}
	if IsClang(exe) {
		return t.inspectClang(ctx)
	}
	version, err := compilerCommand(ctx, exe, "--version").Output()
	if err != nil || !strings.Contains(string(version), "Free Software Foundation") {
		return nil, errors.New("native C worker currently requires GCC")
	}
	target, err := compilerCommand(ctx, exe, "-dumpmachine").Output()
	if err != nil || !t.supportsTarget(strings.TrimSpace(string(target))) {
		return nil, errors.New("unverified GCC target")
	}
	frontend := "cc1"
	if language != "c++" {
		language = "c"
	} else {
		frontend = "cc1plus"
	}
	program := func(name string, valid func(string) bool) (string, error) {
		out, err := compilerCommand(ctx, exe, "-print-prog-name="+name).Output()
		if err != nil {
			return "", err
		}
		return t.programPath(name, strings.TrimSpace(string(out)), valid)
	}
	if t.Frontend, err = program(frontend, systemProgram); err != nil {
		return nil, err
	}
	if t.Assembler, err = program("as", t.binutil); err != nil {
		return nil, err
	}
	if t.Objcopy, err = program("objcopy", t.binutil); err != nil {
		return nil, err
	}
	return t.inspectGCC(ctx, language)
}

func (t *Tool) inspectGCC(ctx context.Context, language string) (*Tool, error) {
	exe := t.Exe
	probe := compilerCommand(ctx, exe, "-E", "-v", "-x", language, "/dev/null")
	var diagnostic strings.Builder
	probe.Stderr = &diagnostic
	if err := probe.Run(); err != nil || !strings.HasPrefix(diagnostic.String(), "Using built-in specs.\n") {
		return nil, errors.New("unverified GCC specs")
	}
	if specs, err := compilerCommand(ctx, exe, "-print-file-name=specs").Output(); err != nil || strings.TrimSpace(string(specs)) != "specs" {
		return nil, errors.New("external GCC specs are not verified")
	}
	return t.inspectPrograms(ctx)
}

// Recheck symlink targets using only the selected toolchain's rules.
func (b Bundle) validProgram(path, real string) bool {
	switch {
	case b.FilC:
		return real == b.Frontend
	case b.Clang:
		return IsClang(real)
	case path == b.Assembler || path == b.Objcopy:
		return b.binutil(real)
	default:
		return systemProgram(real)
	}
}

func (t *Tool) inspectPrograms(ctx context.Context) (*Tool, error) {
	programs := t.programs()
	paths := append(slices.Clone(programs), locale)
	if t.FilC {
		paths = []string{locale} // The pinned frontend is already in the manifest.
	}
	libs := make(map[string]string)
	for _, p := range programs {
		real, err := filepath.EvalSymlinks(p)
		if err != nil || !t.validProgram(p, real) {
			return nil, errors.New("unverified C compiler executable path")
		}
		interp, err := compiler.Interpreter(real)
		if err != nil || interp != loader {
			return nil, errors.New("unverified GCC ELF interpreter")
		}
		data, err := compilerCommand(ctx, "/usr/bin/ldd", real).Output()
		if err != nil {
			return nil, errors.New("could not resolve GCC runtime libraries")
		}
		resolved, err := compiler.ParseLibraries(data)
		if err != nil {
			return nil, err
		}
		for _, lib := range resolved {
			if prev := libs[lib.Name]; prev != "" && prev != lib.Path {
				return nil, errors.New("GCC runtime library name collision")
			}
			if !within(lib.Path, "/usr/lib") {
				return nil, errors.New("unverified GCC runtime library path")
			}
			libs[lib.Name] = lib.Path
			paths = append(paths, lib.Path)
		}
	}
	for name, path := range libs {
		t.Runtime = append(t.Runtime, compiler.Library{Name: name, Path: path})
	}
	slices.SortFunc(t.Runtime, func(a, b compiler.Library) int { return strings.Compare(a.Name, b.Name) })
	slices.Sort(paths)
	for _, path := range slices.Compact(paths) {
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return nil, errors.New("invalid GCC tool file")
		}
		t.state[path] = info
		f, err := store.Describe(path, strings.TrimPrefix(path, "/"))
		if err != nil {
			return nil, err
		}
		t.Files = append(t.Files, f)
	}
	if t.Clang {
		t.state[t.Exe] = t.state[t.Frontend]
	}
	if _, err := os.Stat("/etc/ld.so.preload"); !os.IsNotExist(err) {
		return nil, errors.New("system dynamic loader preload")
	}
	if err := t.Check(); err != nil {
		return nil, err
	}
	return t, nil
}

func (t *Tool) Verify() error {
	for path, before := range t.state {
		now, err := os.Stat(path)
		if err != nil || !compiler.SameFile(before, now) {
			return fmt.Errorf("GCC toolchain file changed: %s", filepath.Base(path))
		}
	}
	return nil
}
