// Package rustcompile plans and verifies Rust compiler actions.
package rustcompile

import (
	"cmp"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"gust/internal/store"
)

const Host = "x86_64-unknown-linux-gnu"

type Invocation struct {
	Args                  []string
	Name, Source, OutDir  string
	externs, deps, native []string
	dynamic, static       []string
	kind, linker          string
	lto                   bool
	incremental           string
	emissions             []string
	suffix                string
	emit                  int
	paths                 []pathArg
	remaps                []string
}

var identifier = regexp.MustCompile(`^[a-zA-Z0-9_]+$`)
var suffix = regexp.MustCompile(`^-[a-f0-9]+$`)
var nativeName = regexp.MustCompile(`^[a-zA-Z0-9_+.-]+$`)

// hardening matches linker options that only set flags in the program, such as
// -Wl,-z,relro,-z,now. Any other option could name a file the worker lacks.
var hardening = regexp.MustCompile(`^-Wl(,-z,[a-z0-9-]+(=[a-z0-9]+)?)+$`)

// joinedLint matches a lint level without a space, such as -Dwarnings or the
// -Adead_code_pub_in_binary that Cargo passes for a library's unit tests.
var joinedLint = regexp.MustCompile(`^-[AWDF][a-zA-Z0-9_:-]+$`)

func dynamicLibrary(value string) (string, bool) {
	kind, name, qualified := strings.Cut(value, "=")
	if !qualified {
		return value, nativeName.MatchString(value)
	}
	return name, kind == "dylib" && nativeName.MatchString(name)
}

func absolute(path string) bool {
	return filepath.IsAbs(path) && path != "/" && filepath.Clean(path) == path &&
		!strings.ContainsAny(path, " \\:\t\r\n\x00")
}

func below(path, dir string) bool {
	return strings.HasPrefix(path, dir+"/")
}

func sandboxPath(path string) bool {
	if !absolute(path) {
		return false
	}
	for _, reserved := range []string{"/dev", "/proc", "/gust-runtime", "/gust-toolchain"} {
		if path == reserved || below(path, reserved) {
			return false
		}
	}
	return true
}

func privateInput(path string) bool {
	for part := range strings.SplitSeq(path, "/") {
		switch part {
		case ".git", ".hg", ".svn", ".ssh", ".aws", ".gnupg", ".netrc", ".npmrc", ".env",
			"id_rsa", "id_ed25519", "id_ecdsa", "id_ecdsa_sk", "id_dsa":
			return true
		}
		if strings.HasPrefix(part, ".env.") || strings.HasSuffix(part, ".pem") || strings.HasSuffix(part, ".key") {
			return true
		}
	}
	return false
}

// Parse accepts Cargo's supported compiler invocations. Reject
// unknown options so a new flag cannot silently add an undeclared input.
func Parse(args []string) (Invocation, error) {
	p := Invocation{Args: args, emit: -1}
	for _, arg := range args {
		key, _, _ := strings.Cut(arg, "=")
		switch key {
		case "--print", "-vV", "-V", "--version", "--help", "-":
			return p, errors.New("compiler query")
		}
	}
	var artifacts bool
	for i := 0; i < len(args); i++ {
		key, value, inline := strings.Cut(args[i], "=")
		if !inline && i+1 < len(args) {
			value = args[i+1]
		}
		switch {
		case key == "--crate-name":
			p.Name = value
		case key == "--json":
			artifacts = slices.Contains(strings.Split(value, ","), "artifacts")
		}
	}
	if !artifacts {
		return p, errors.New("compiler probe without Cargo artifact messages")
	}
	var jsonErrors bool
	var preferDynamic, test, linkArgs bool
	seen := map[string]bool{}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		key, value, inline := strings.Cut(arg, "=")
		// RUSTFLAGS can also use the joined form.
		if rest, ok := strings.CutPrefix(arg, "-Clink-arg"); ok {
			key, value, inline = "-C", "link-arg"+rest, true
		}
		if joinedLint.MatchString(arg) {
			continue
		}
		switch key {
		case "-":
			return p, errors.New("compiler query")
		case "--test":
			if arg != key || test {
				return p, errors.New("unsupported compiler option")
			}
			test = true
			continue
		case "--crate-name", "--crate-type", "--edition", "--out-dir", "--emit", "--error-format", "--json",
			"--cfg", "--check-cfg", "--cap-lints", "--force-warn", "--allow", "--warn", "--deny", "--forbid",
			"--remap-path-prefix", "--target", "-A", "-W", "-D", "-F", "-C", "-L", "-l", "--extern":
			if !inline {
				i++
				if i == len(args) {
					return p, errors.New("incomplete compiler argument")
				}
				value = args[i]
			}
		default:
			if strings.HasPrefix(arg, "-") || !strings.HasSuffix(arg, ".rs") || p.Source != "" {
				return p, errors.New("unsupported compiler option")
			}
			p.Source = arg
			p.markPath(i, arg)
			continue
		}
		switch key {
		case "--crate-name":
			p.Name = value
		case "--crate-type":
			p.kind = value
		case "--edition":
			if !slices.Contains([]string{"2015", "2018", "2021", "2024"}, value) {
				return p, errors.New("unsupported edition")
			}
		case "--target":
			if value != Host {
				return p, errors.New("unsupported Rust target")
			}
		case "--out-dir":
			p.OutDir = value
			p.markPath(i, value)
		case "--emit":
			p.emissions = strings.Split(value, ",")
			if !inline || len(p.emissions) == 0 {
				return p, errors.New("unsupported emission")
			}
			for i, emit := range p.emissions {
				if !slices.Contains([]string{"dep-info", "metadata", "link"}, emit) || slices.Contains(p.emissions[:i], emit) {
					return p, errors.New("unsupported emission")
				}
			}
			p.emit = i
		case "--error-format":
			jsonErrors = value == "json"
		case "--json":
			artifacts = slices.Contains(strings.Split(value, ","), "artifacts")
		case "--extern":
			// Cargo asks rustc to resolve its own proc_macro crate from the
			// sysroot. Binary dependency reporting records the selected file.
			if value == "proc_macro" {
				continue
			}
			name, path, ok := strings.Cut(value, "=")
			if !ok || !identifier.MatchString(name) || !sandboxPath(path) {
				return p, errors.New("unsupported external crate")
			}
			if !rustArtifact(path) {
				return p, errors.New("unsupported external crate artifact")
			}
			p.externs = append(p.externs, path)
			p.markPath(i, path)
			continue
		case "-L":
			kind, path, ok := strings.Cut(value, "=")
			if !ok || !sandboxPath(path) {
				return p, errors.New("unsupported library search path")
			}
			switch kind {
			case "dependency":
				p.deps = append(p.deps, path)
			case "native":
				p.native = append(p.native, path)
			default:
				return p, errors.New("unsupported library search path")
			}
			p.markPath(i, path)
			continue
		case "-l":
			if name, ok := dynamicLibrary(value); ok {
				p.dynamic = append(p.dynamic, name)
				continue
			}
			kind, name, _ := strings.Cut(value, "=")
			if !slices.Contains([]string{"static", "static:+bundle", "static:-bundle"}, kind) || !nativeName.MatchString(name) {
				return p, errors.New("unsupported native link option")
			}
			p.static = append(p.static, name)
			continue
		case "-C":
			option, value, _ := strings.Cut(value, "=")
			switch option {
			case "extra-filename":
				p.suffix = value
			case "metadata", "opt-level", "panic", "embed-bitcode", "strip", "debuginfo",
				"debug-assertions", "overflow-checks", "codegen-units", "linker-plugin-lto":
			case "lto":
				p.lto = value != "off" && value != "no"
			case "incremental":
				p.incremental = value
				if value == "" {
					return p, errors.New("unsupported incremental directory")
				}
			case "prefer-dynamic":
				preferDynamic = true
			case "linker":
				p.linker = value
			case "link-arg", "link-args":
				// Cargo passes these to every crate, and they can repeat.
				linkArgs = linkArgs || option == "link-args" || !hardening.MatchString(value)
				continue
			default:
				return p, errors.New("unsupported code generation option")
			}
			key += option
		case "--remap-path-prefix":
			p.markRemap(i, value)
			continue
		case "--cfg", "--check-cfg", "--cap-lints", "--force-warn", "--allow", "--warn", "--deny", "--forbid",
			"-A", "-W", "-D", "-F":
			continue
		}
		if seen[key] {
			return p, errors.New("repeated compiler option")
		}
		seen[key] = true
	}
	// Cargo names no crate type for a test. rustc then builds a program, with its
	// own test harness for --test.
	if test && p.kind != "" {
		return p, errors.New("unsupported test crate type")
	}
	p.kind = cmp.Or(p.kind, "bin")
	if !slices.Contains([]string{"lib", "rlib", "bin", "proc-macro"}, p.kind) {
		return p, errors.New("linking or unsupported crate type")
	}
	// Without a link, rustc ignores the linker's arguments.
	if linkArgs && p.isNativeLink() {
		return p, errors.New("linker arguments need the client")
	}
	if p.linker != "" && !p.isNativeLink() {
		return p, errors.New("unsupported code generation option")
	}
	if preferDynamic && p.kind != "proc-macro" {
		return p, errors.New("dynamic Rust program linking")
	}
	if !identifier.MatchString(p.Name) || p.Source == "" || !absolute(p.OutDir) || p.emit < 0 ||
		!jsonErrors || !artifacts || !slices.Contains(p.emissions, "dep-info") || len(p.emissions) < 2 ||
		!suffix.MatchString(p.suffix) && !(p.kind == "bin" && p.suffix == "") {
		return p, errors.New("unsupported Cargo compiler invocation")
	}
	// Cargo keeps this directory beside deps, build and examples. Any other
	// one comes from the user's own flags and stays on the client.
	if p.incremental != "" && (!sandboxPath(p.incremental) || filepath.Base(p.incremental) != "incremental" ||
		!below(p.OutDir, filepath.Dir(p.incremental)) || p.OutDir == p.incremental || below(p.OutDir, p.incremental)) {
		return p, errors.New("unsupported incremental directory")
	}
	return p, nil
}

func (p Invocation) isNativeLink() bool {
	return (p.kind == "bin" || p.kind == "proc-macro") && slices.Contains(p.emissions, "link")
}

// LocalCacheable excludes obvious private inputs before running a dependency
// scan. Action.Local checks the complete dependency set after the scan.
func (p Invocation) LocalCacheable() bool {
	return !p.isNativeLink() && !p.hasSharedExtern()
}

func (p Invocation) hasSharedExtern() bool {
	return slices.ContainsFunc(p.externs, func(path string) bool { return strings.HasSuffix(path, ".so") })
}

func (p Invocation) WorkerSlots() int {
	if p.isNativeLink() && p.lto {
		return 2
	}
	return 1
}

func rustArtifact(path string) bool {
	name := filepath.Base(path)
	return strings.HasPrefix(name, "lib") && slices.Contains([]string{".rmeta", ".rlib", ".so"}, filepath.Ext(name))
}

func sourceAt(dir, name string) string {
	if filepath.IsAbs(name) {
		return name
	}
	return filepath.Join(dir, name)
}

type Variable struct {
	Name  string
	Value *string
}

type Library struct {
	Name, Path string
}

type Action struct {
	ToolID, Dir, Compiler, Interpreter string
	Args                               []string
	Files                              []store.File
	Env                                []Variable
	EnvReads                           []Variable
	SourceFiles                        []string
	PathDirs                           []string
	GeneratedDir                       string
	PackageDir                         string
	WorkspaceDir                       string `json:",omitempty"`
	PackageFiles                       []string
	Unsent                             []Unsent `json:",omitempty"`
	WorkspaceManifest                  string
	Link                               *NativeLink
	Toolchain                          *Bundle       `json:"-"`
	ProbeTime                          time.Duration `json:"-"`
}

// Key covers the incremental option. Entries from before workers received it
// have keys without the option and never match an incremental request.
func (a Action) Key() string {
	b, _ := json.Marshal(a)
	if len(a.PackageFiles) != 0 || len(a.Unsent) != 0 {
		// Macro consumers must not replay entries from before explicit opt-in.
		return store.Sum(append([]byte("gust-rust-macro-v7\x00"), b...))
	}
	return store.Sum(append([]byte("gust-rust-v6\x00"), b...))
}

// Validate is also called by the worker before staging any data.
func (a Action) Validate() (Invocation, error) {
	p, err := Parse(a.Args)
	if err != nil {
		return p, err
	}
	root := filepath.Dir(filepath.Dir(a.Compiler))
	source := sourceAt(a.Dir, p.Source)
	if !sandboxPath(a.Dir) || !sandboxPath(root) || !strings.HasSuffix(a.Compiler, "/bin/rustc") ||
		p.holdsState(a.Dir) || !sandboxPath(a.PackageDir) || !sandboxPath(p.OutDir) || !a.sourceInput(source) ||
		below(a.Dir, p.OutDir) || a.Dir == p.OutDir ||
		below(a.Compiler, p.OutDir) || p.OutDir == root ||
		!slices.Contains([]string{"/lib64/ld-linux-x86-64.so.2", "/lib/ld-linux-x86-64.so.2"}, a.Interpreter) ||
		!store.ValidHash(a.ToolID) || store.Validate(a.Files) != nil {
		return p, errors.New("invalid Rust action")
	}
	if a.GeneratedDir != "" && (!sandboxPath(a.GeneratedDir) || filepath.Base(a.GeneratedDir) != "out") {
		return p, errors.New("invalid Rust generated directory")
	}
	if a.WorkspaceDir != "" && !a.insideWorkspace(a.PackageDir) {
		return p, errors.New("invalid Rust workspace directory")
	}
	linkFiles := map[string]bool{}
	if p.isNativeLink() {
		if a.Link == nil || a.Link.validate(a.Files, Bundle{Exe: a.Compiler}) != nil {
			return p, errors.New("invalid Rust native link manifest")
		}
		for _, f := range a.Link.Files {
			linkFiles["/"+f.Path] = true
		}
	} else if a.Link != nil {
		return p, errors.New("unexpected native link inputs")
	}
	for _, path := range a.PathDirs {
		if !a.sourceInput(path) {
			return p, errors.New("invalid Rust dependency directory")
		}
	}
	std := (Bundle{Exe: a.Compiler}).StdDir()
	sources := make(map[string]bool, len(a.SourceFiles))
	for _, path := range a.SourceFiles {
		if !a.sourceInput(path) || sources[path] {
			return p, errors.New("invalid Rust source manifest")
		}
		sources[path] = true
	}
	packageFiles := make(map[string]bool, len(a.PackageFiles))
	for _, path := range a.PackageFiles {
		if !sandboxPath(path) || !below(path, a.PackageDir) && path != a.WorkspaceManifest || packageFiles[path] {
			return p, errors.New("invalid Rust macro package input")
		}
		packageFiles[path] = true
	}
	if a.WorkspaceManifest != "" && (!sandboxPath(a.WorkspaceManifest) || filepath.Base(a.WorkspaceManifest) != "Cargo.toml" ||
		!below(a.PackageDir, filepath.Dir(a.WorkspaceManifest))) {
		return p, errors.New("invalid Rust workspace manifest")
	}
	if !a.validUnsent(p) {
		return p, errors.New("invalid unsent Rust package file")
	}
	externs := make(map[string]bool, len(p.externs))
	for _, path := range p.externs {
		externs[path] = true
	}
	hasSource := sources[source]
	for _, f := range a.Files {
		path := "/" + f.Path
		if privateInput(path) {
			return p, errors.New("private Rust input")
		}
		if p.holdsState(path) {
			return p, errors.New("Rust input inside the incremental directory")
		}
		switch {
		case sources[path] || packageFiles[path]:
			delete(sources, path)
			delete(packageFiles, path)
		case below(path, std) && rustArtifact(path):
		case p.binaryInput(path):
			delete(externs, path)
		case p.nativeInput(path, a.PackageDir, a.GeneratedDir):
		case linkFiles[path]:
		default:
			return p, errors.New("undeclared Rust input path")
		}
	}
	if !hasSource || len(sources) != 0 || len(externs) != 0 || len(packageFiles) != 0 {
		return p, errors.New("missing Rust action inputs")
	}
	for _, values := range [][]Variable{a.Env, a.EnvReads} {
		last := ""
		for _, v := range values {
			if !validVariable(v) || v.Name <= last {
				return p, errors.New("invalid Rust compile-time environment")
			}
			last = v.Name
		}
	}
	return p, nil
}

func sourcePath(path, dir, generated string) bool {
	return sandboxPath(path) && (below(path, dir) || generated != "" && below(path, generated))
}

func (a Action) insideWorkspace(path string) bool {
	return sandboxPath(a.WorkspaceDir) && sourcePath(path, a.WorkspaceDir, "")
}

func (a Action) sourceInput(path string) bool {
	return sourcePath(path, a.PackageDir, a.GeneratedDir) || a.insideWorkspace(path)
}

func (p Invocation) binaryInput(path string) bool {
	return sandboxPath(path) && rustArtifact(path) &&
		(slices.Contains(p.externs, path) || slices.Contains(p.deps, filepath.Dir(path)))
}

func (p Invocation) nativeInput(path, dir, generated string) bool {
	return sandboxPath(path) && strings.HasPrefix(filepath.Base(path), "lib") && strings.HasSuffix(path, ".a") &&
		slices.Contains(p.native, filepath.Dir(path)) &&
		(below(path, dir) || generated != "" && below(path, generated) || p.cargoArchive(path) || systemPath(path))
}

func (p Invocation) cargoArchive(path string) bool {
	build := p.cargoBuildDir()
	return build != "" && below(path, build) && filepath.Base(filepath.Dir(path)) == "out"
}

func (p Invocation) cargoBuildDir() string {
	for parent := p.OutDir; parent != "/"; parent = filepath.Dir(parent) {
		switch filepath.Base(parent) {
		case "deps", "build":
			return filepath.Join(filepath.Dir(parent), "build")
		}
	}
	return ""
}

func (a Action) CheckTool(t Tool) error {
	if a.ToolID != t.ID || a.Compiler != t.Exe || a.Interpreter != t.Interpreter {
		return errors.New("different Rust toolchain")
	}
	std := t.StdDir()
	linkerPaths := t.bundledLinkerPaths()
	for _, f := range a.Files {
		path := "/" + f.Path
		if below(path, std) && !slices.Contains(t.Standard, f) {
			return errors.New("Rust sysroot input differs from compiler manifest")
		}
		if slices.Contains(linkerPaths[:], path) && !slices.Contains(t.LinkTools, f) {
			return errors.New("Rust linker input differs from compiler manifest")
		}
		for _, runtime := range t.Files {
			if runtime.Path == f.Path && runtime != f {
				return errors.New("Rust runtime input differs from compiler manifest")
			}
		}
	}
	return nil
}

func runtimeFile(name, path string) bool {
	base := filepath.Base(path)
	return base == name || strings.HasPrefix(base, name+".")
}

func systemPath(path string) bool {
	return below(path, "/usr/lib") || below(path, "/usr/lib64") || below(path, "/lib") || below(path, "/lib64")
}

func validVariable(v Variable) bool {
	return identifier.MatchString(v.Name) && !reservedEnvironment(v.Name) &&
		(v.Value == nil || len(*v.Value) <= 64<<10 && !strings.ContainsRune(*v.Value, 0))
}

func (p Invocation) outputNames() []string {
	names := []string{p.Name + p.suffix + ".d"}
	if slices.Contains(p.emissions, "link") {
		switch p.kind {
		case "bin":
			names = append(names, p.Name+p.suffix)
		case "proc-macro":
			names = append(names, "lib"+p.Name+p.suffix+".so")
		default:
			names = append(names, "lib"+p.Name+p.suffix+".rlib")
		}
	}
	if slices.Contains(p.emissions, "metadata") {
		names = append(names, "lib"+p.Name+p.suffix+".rmeta")
	}
	return names
}

func (p Invocation) executableOutput(name string) bool {
	return p.kind == "bin" && name == p.Name+p.suffix ||
		p.kind == "proc-macro" && name == "lib"+p.Name+p.suffix+".so"
}

type Reply struct {
	Stdout, Stderr []byte
}

func (a Action) CheckResult(result store.Result) (Reply, error) {
	p, err := a.Validate()
	if err != nil {
		return Reply{}, err
	}
	var reply Reply
	if err := json.Unmarshal(result.Reply, &reply); err != nil {
		return reply, err
	}
	if err := store.Validate(result.Files); err != nil {
		return reply, err
	}
	names := p.outputNames()
	for _, f := range result.Files {
		if !fs.ValidPath(f.Path) || !slices.Contains(names, f.Path) ||
			f.Exec != p.executableOutput(f.Path) || f.Size == 0 && !(p.kind == "bin" && strings.HasSuffix(f.Path, ".rmeta")) {
			return reply, errors.New("unexpected Rust output")
		}
	}
	if len(result.Files) != len(names) {
		return reply, errors.New("missing Rust outputs")
	}
	return reply, nil
}
