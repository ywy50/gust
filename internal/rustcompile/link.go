package rustcompile

import (
	"bufio"
	"bytes"
	"context"
	"debug/elf"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gust/internal/store"
)

type LinkAlias struct{ Path, Target string }

type NativeLink struct {
	Files   []store.File
	Aliases []LinkAlias
	Runtime []Library
}

var linkerScriptPath = regexp.MustCompile(`/[^[:space:](),]+\.(?:a|so(?:\.[A-Za-z0-9_.-]+)?)(?:[[:space:](),]|$)`)

func linkerPath(path string) bool {
	// Debian and Ubuntu keep GCC's own programs in libexec.
	return sandboxPath(path) && (below(path, "/usr/bin") || below(path, "/usr/libexec/gcc") || systemPath(path))
}

func (n NativeLink) validate(manifest []store.File, b Bundle) error {
	if store.Validate(n.Files) != nil {
		return errors.New("invalid Rust linker manifest")
	}
	declared := make(map[string]store.File, len(manifest))
	for _, f := range manifest {
		declared[f.Path] = f
	}
	linkFiles := make(map[string]bool, len(n.Files))
	linkTools := b.bundledLinkerPaths()
	for _, f := range n.Files {
		path := "/" + f.Path
		if (!linkerPath(path) && !slices.Contains(linkTools[:], path)) || declared[f.Path] != f {
			return errors.New("undeclared Rust linker input")
		}
		linkFiles[path] = true
	}
	for _, alias := range n.Aliases {
		if !linkerPath(alias.Path) && alias.Path != "/lib64/ld-linux-x86-64.so.2" ||
			!linkFiles[alias.Target] || alias.Path == alias.Target {
			return errors.New("invalid Rust linker alias")
		}
	}
	for _, lib := range n.Runtime {
		if !linkFiles[lib.Path] || !libraryName.MatchString(lib.Name) || !runtimeFile(lib.Name, lib.Path) {
			return errors.New("invalid Rust linker runtime")
		}
	}
	return nil
}

type linkerManifest struct {
	files   map[string]bool
	aliases map[string]string
	runtime map[string]Library
	bundled []store.File
}

func (m *linkerManifest) add(path string) (string, error) {
	path = filepath.Clean(path)
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	bundled := real == path && slices.ContainsFunc(m.bundled, func(f store.File) bool { return "/"+f.Path == real })
	if !bundled && (!linkerPath(real) || !linkerPath(path) && path != "/lib64/ld-linux-x86-64.so.2") {
		return "", errors.New("native linker input outside the supported system directories")
	}
	if path != real {
		m.aliases[path] = real
	}
	if m.files[real] {
		return real, nil
	}
	m.files[real] = true
	// lld omits some linker-script members from traces; hash script and follow absolute inputs.
	if strings.HasSuffix(real, ".so") {
		info, err := os.Stat(real)
		if err != nil {
			return "", err
		}
		if info.Size() <= 64<<10 {
			data, err := os.ReadFile(real)
			if err != nil {
				return "", err
			}
			if bytes.HasPrefix(data, []byte("/* GNU ld script")) {
				for _, match := range linkerScriptPath.FindAll(data, -1) {
					dependency := strings.TrimRight(string(match), " \t\n\r(),")
					if _, err := m.add(dependency); err != nil {
						return "", err
					}
				}
			}
		}
	}
	return real, nil
}

func (m *linkerManifest) dynamic(ctx context.Context, path string, t Tool, env []string) error {
	program := Tool{Bundle: Bundle{Exe: path}, Root: t.Root}
	libs, err := program.libraries(ctx, env)
	if err != nil {
		return err
	}
	for _, lib := range libs {
		if slices.Contains(t.Runtime, lib) {
			continue
		}
		if previous, ok := m.runtime[lib.Name]; ok && previous.Path != lib.Path {
			return errors.New("native tools resolve different versions of a runtime library")
		}
		if _, err := m.add(lib.Path); err != nil {
			return err
		}
		m.runtime[lib.Name] = lib
	}
	return nil
}

// planNativeLink probes the local driver with a minimal link to discover real
// startup files, libraries, and linker-script targets (e.g., libc.so).
func planNativeLink(ctx context.Context, t Tool, p Invocation, env []string, deps []string) (*NativeLink, error) {
	request := Environment(env)
	for _, key := range []string{"GCC_EXEC_PREFIX", "COMPILER_PATH", "LIBRARY_PATH", "LD_RUN_PATH", "GNUTARGET"} {
		if request[key] != "" {
			return nil, errors.New("custom native linker environment")
		}
	}
	specCmd := exec.CommandContext(ctx, t.Exe, "-Zunstable-options", "--print", "target-spec-json", "--target", Host)
	specCmd.Env = []string{"LC_ALL=C", "RUSTC_BOOTSTRAP=1"}
	output, err := specCmd.Output()
	var spec struct {
		Linker        string
		Flavor        string          `json:"linker-flavor"`
		SelfContained json.RawMessage `json:"link-self-contained"`
	}
	if err != nil {
		return nil, fmt.Errorf("unable to identify the Rust linker driver: %w", err)
	}
	if json.Unmarshal(output, &spec) != nil {
		return nil, errors.New("unable to identify the Rust linker driver")
	}
	if spec.Linker == "" {
		spec.Linker = "cc"
	}
	if spec.Flavor != "gnu-cc" && spec.Flavor != "gnu-lld-cc" {
		return nil, errors.New("unsupported Rust linker flavor")
	}
	var bundled []store.File
	if len(spec.SelfContained) != 0 && string(spec.SelfContained) != "false" {
		var components map[string][]string
		if spec.Flavor != "gnu-lld-cc" || json.Unmarshal(spec.SelfContained, &components) != nil ||
			len(components) != 1 || !slices.Equal(components["components"], []string{"linker"}) || len(t.LinkTools) == 0 {
			return nil, errors.New("unsupported self-contained Rust linker")
		}
		bundled = t.LinkTools
	}
	if p.linker != "" {
		spec.Linker = p.linker
	}
	var flags []string
	for _, search := range p.native {
		if systemPath(search + "/") {
			flags = append(flags, "-L"+search)
			continue
		}
		entries, err := os.ReadDir(search)
		if err != nil {
			return nil, fmt.Errorf("could not inspect Rust native library directory: %w", err)
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), "lib") && strings.HasSuffix(entry.Name(), ".so") {
				return nil, errors.New("additional shared library search path")
			}
		}
	}
	driver, err := findLinkProgram(spec.Linker, request["PATH"])
	if err != nil {
		return nil, err
	}
	linker := "ld"
	if spec.Flavor == "gnu-lld-cc" {
		linker = "ld.lld"
		flags = append(flags, "-fuse-ld=lld")
	}
	tool := func(args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, driver, args...)
		cmd.Env = []string{"LC_ALL=C", "PATH=" + request["PATH"]}
		return cmd
	}
	get := func(name string) (string, error) {
		out, err := tool("-print-prog-name=" + name).Output()
		if err != nil {
			return "", err
		}
		value := strings.TrimSpace(string(out))
		return findLinkProgram(value, request["PATH"])
	}
	collect, err := get("collect2")
	if err != nil {
		// Clang has none. Its own libraries would be a large upload for a link.
		return nil, errors.New("unsupported native linker driver")
	}
	programs := []string{driver, collect}
	if len(bundled) != 0 {
		for _, f := range bundled {
			programs = append(programs, "/"+f.Path)
		}
		flags = append(flags, "-B"+filepath.Dir("/"+bundled[0].Path)+"/")
	} else {
		ld, err := get(linker)
		if err != nil {
			return nil, err
		}
		programs = append(programs, ld)
	}
	m := linkerManifest{files: map[string]bool{}, aliases: map[string]string{}, runtime: map[string]Library{}, bundled: bundled}
	for _, path := range programs {
		real, err := m.add(path)
		if err != nil {
			return nil, err
		}
		if err := m.dynamic(ctx, real, t, nil); err != nil {
			return nil, err
		}
	}
	for _, name := range []string{"liblto_plugin.so", "libgcc.a", "libgcc_s.so", "lto-wrapper"} {
		for _, ask := range []string{"-print-file-name=", "-print-prog-name="} {
			out, err := tool(ask + name).Output()
			if err != nil {
				return nil, err
			}
			if path := strings.TrimSpace(string(out)); filepath.IsAbs(path) {
				if _, err := m.add(path); err != nil {
					return nil, err
				}
			}
		}
	}
	work, err := os.MkdirTemp("", "gust-native-link-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(work)
	object := filepath.Join(work, "input.o")
	cc := tool("-x", "c", "-c", "-o", object, "-")
	cc.Stdin = strings.NewReader("int main(void) { return 0; }\n")
	if err := cc.Run(); err != nil {
		return nil, fmt.Errorf("could not prepare native linker probe: %w", err)
	}
	// Rust passes these libc compatibility libraries to the default GNU driver.
	names := append([]string{"gcc_s", "util", "rt", "pthread", "m", "dl", "c"}, p.dynamic...)
	libs, err := cargoLinkLibraries(p, deps)
	if err != nil {
		return nil, err
	}
	names = append(names, libs...)
	slices.Sort(names)
	flags = append(flags, "-Wl,-t", "-Wl,--no-as-needed", "-o", filepath.Join(work, "output"), object)
	if p.kind == "proc-macro" {
		flags = append(flags, "-shared")
	}
	for _, name := range slices.Compact(names) {
		// Linker traces omit empty compatibility archives even though they are opened.
		for _, ext := range []string{".so", ".a"} {
			out, err := tool("-print-file-name=lib" + name + ext).Output()
			if err != nil {
				return nil, err
			}
			path := strings.TrimSpace(string(out))
			if !filepath.IsAbs(path) {
				continue
			}
			if _, err := m.add(path); err != nil {
				return nil, err
			}
			break
		}
		flags = append(flags, "-l"+name)
	}
	link := tool(flags...)
	output, err = link.Output()
	if err != nil {
		return nil, fmt.Errorf("could not resolve native link libraries: %w", err)
	}
	for line := range strings.SplitSeq(string(output), "\n") {
		path, _, _ := strings.Cut(strings.TrimSpace(line), "(")
		if !filepath.IsAbs(path) || below(path, work) {
			continue
		}
		real, err := m.add(path)
		if err != nil {
			return nil, err
		}
		if f, err := elf.Open(real); err == nil {
			libs, err := f.ImportedLibraries()
			f.Close()
			if err == nil && len(libs) != 0 {
				if err := m.dynamic(ctx, real, t, nil); err != nil {
					return nil, err
				}
			}
		}
	}
	n := &NativeLink{}
	for path := range m.files {
		if i := slices.IndexFunc(bundled, func(f store.File) bool { return "/"+f.Path == path }); i >= 0 {
			if !t.unchanged(path) {
				return nil, errors.New("bundled Rust linker changed")
			}
			n.Files = append(n.Files, bundled[i])
			continue
		}
		f, err := store.Describe(path, strings.TrimPrefix(path, "/"))
		if err != nil {
			return nil, err
		}
		n.Files = append(n.Files, f)
	}
	for path, target := range m.aliases {
		n.Aliases = append(n.Aliases, LinkAlias{Path: path, Target: target})
	}
	for _, lib := range m.runtime {
		if slices.ContainsFunc(t.Runtime, func(other Library) bool { return other.Name == lib.Name && other.Path != lib.Path }) {
			return nil, errors.New("native linker and Rust compiler resolve different runtime libraries")
		}
		n.Runtime = append(n.Runtime, lib)
	}
	slices.SortFunc(n.Files, func(a, b store.File) int { return strings.Compare(a.Path, b.Path) })
	slices.SortFunc(n.Aliases, func(a, b LinkAlias) int { return strings.Compare(a.Path, b.Path) })
	slices.SortFunc(n.Runtime, func(a, b Library) int { return strings.Compare(a.Name, b.Name) })
	return n, nil
}

func findLinkProgram(name, search string) (string, error) {
	if filepath.IsAbs(name) {
		name = filepath.Clean(name)
		if info, err := os.Stat(name); err == nil && info.Mode().IsRegular() && info.Mode()&0111 != 0 {
			return name, nil
		}
	} else if nativeName.MatchString(name) {
		for _, dir := range filepath.SplitList(search) {
			if !filepath.IsAbs(dir) {
				continue
			}
			path := filepath.Join(dir, name)
			if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Mode()&0111 != 0 {
				return path, nil
			}
		}
	}
	return "", fmt.Errorf("native link program %q unavailable", filepath.Base(name))
}

// Read Cargo build-script directives only for packages in rustc's reachable deps.
func cargoLinkLibraries(p Invocation, deps []string) ([]string, error) {
	build := p.cargoBuildDir()
	if build == "" {
		return nil, nil
	}
	packages := map[string]bool{p.Name: true}
	for _, path := range deps {
		base := strings.TrimPrefix(filepath.Base(path), "lib")
		name, _, _ := strings.Cut(base, "-")
		packages[name] = true
	}
	dir, err := os.Open(build)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("could not inspect Cargo build scripts: %w", err)
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return nil, fmt.Errorf("could not inspect Cargo build scripts: %w", err)
	}
	var names []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := strings.ReplaceAll(entry.Name(), "-", "_")
		parent := filepath.Join(build, entry.Name())
		if packages[name] {
			children, err := os.ReadDir(parent)
			if err != nil {
				return nil, fmt.Errorf("could not inspect Cargo build scripts: %w", err)
			}
			for _, child := range children {
				if child.IsDir() {
					libs, err := buildScriptLinks(filepath.Join(parent, child.Name(), "run", "stdout"))
					if err != nil {
						return nil, err
					}
					names = append(names, libs...)
				}
			}
		} else if i := strings.LastIndex(name, "_"); i > 0 && packages[name[:i]] {
			libs, err := buildScriptLinks(filepath.Join(parent, "output"))
			if err != nil {
				return nil, err
			}
			names = append(names, libs...)
		}
	}
	return names, nil
}

func buildScriptLinks(path string) ([]string, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("could not read Cargo build script output: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil, nil
	}
	in, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("could not read Cargo build script output: %w", err)
	}
	defer in.Close()
	var libs []string
	scanner := bufio.NewScanner(in)
	for scanner.Scan() {
		line, ok := strings.CutPrefix(scanner.Text(), "cargo:")
		if !ok {
			continue
		}
		value, ok := strings.CutPrefix(strings.TrimPrefix(line, ":"), "rustc-link-lib=")
		if ok {
			if name, dynamic := dynamicLibrary(value); dynamic {
				libs = append(libs, name)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("could not read Cargo build script output: %w", err)
	}
	return libs, nil
}
