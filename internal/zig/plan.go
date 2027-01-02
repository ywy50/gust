package zig

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"unicode/utf8"

	"gust/internal/repro"
	"gust/internal/store"
)

// Action is the portable compile request sent to workers (local paths handled separately).
type Action struct {
	ToolID  string
	Version string
	Args    []string
	Files   []store.File
	// SourceDateEpoch is the client's validated setting, if any.
	SourceDateEpoch string `json:",omitempty"`
	// CLibrary identifies the full Zig distribution for portable C objects.
	CLibrary string `json:",omitempty"`
	// Dirs are empty directories that a "../" header name passes through.
	Dirs []string `json:",omitempty"`
	// EmbedConcat is set when the action uses concatenated @embedFile paths.
	// Omitempty keeps keys for ordinary literal paths unchanged.
	EmbedConcat bool `json:",omitempty"`
}

func (a Action) Key() string {
	data, _ := json.Marshal(a)
	if a.CLibrary != "" {
		// Earlier keys listed only the chosen headers, not every candidate.
		return store.Sum(append([]byte("gust-zig-c-v3\x00"), data...))
	}
	// Previous worker archives may contain absolute, per-job member paths.
	if len(a.Args) != 0 && a.Args[0] == "build-lib" {
		return store.Sum(append([]byte("gust-zig-lib-v5\x00"), data...))
	}
	// v4 includes validated SOURCE_DATE_EPOCH in the portable action contract.
	return store.Sum(append([]byte("gust-zig-v4\x00"), data...))
}

type Plan struct {
	Action
	Dir, Cache, Name string
	Listen           bool
	Output           string
	Run              bool
	RunArgs          []string
	// Script marks build.zig compilation (local-only, never dispatched to workers).
	Script bool
	// Foreign is set if the program uses C code or native libraries.
	Foreign *Foreign
	// ClientOnly says why a program with C code cannot run on a worker.
	ClientOnly string
	// Client-side include choices to recheck before accepting a result.
	cLookups []cLookup
}

// ErrScript leaves the build script to Zig, as on every system but Linux.
var ErrScript = errors.New("project build script")

// Build-script root lives in Zig's fingerprinted lib dir; ".." prefix is unmistakable
// because project paths never start with "..". Compile restores the real path.
const scriptRoot = "-Mroot=../compiler/configurer.zig"

func (t Tool) scriptRoot() string { return filepath.Join(t.Lib, "compiler", "configurer.zig") }

func abs(dir, name string) string {
	if filepath.IsAbs(name) {
		return filepath.Clean(name)
	}
	return filepath.Join(dir, name)
}

// LimitsJobs reports whether the user chose Zig's number of parallel steps.
func LimitsJobs(args []string) bool {
	for _, s := range args {
		if s == "--" {
			break
		}
		if strings.HasPrefix(s, "-j") {
			return true
		}
	}
	return false
}

// PlanCompile plans a single action. A build with several uses Sources.Plan.
func PlanCompile(t Tool, id, dir string, args []string, listen bool) (Plan, error) {
	return new(Sources).Plan(t, id, dir, args, listen)
}

// Plan describes one compiler call completely, or explains why it cannot.
func (shared *Sources) Plan(t Tool, id, dir string, args []string, listen bool) (Plan, error) {
	epoch, _, err := repro.LookupSourceDateEpoch()
	if err != nil {
		return Plan{}, err // The compiler explains what is wrong with it.
	}
	return shared.plan(t, id, dir, args, listen, epoch)
}

// PlanWorker replans a client action on a worker without reading worker SOURCE_DATE_EPOCH.
func PlanWorker(t Tool, a Action, dir string) (Plan, error) {
	if a.Translation() {
		return Plan{}, errors.New("translation requires the client header environment")
	}
	if err := repro.ValidateSourceDateEpoch(a.SourceDateEpoch); err != nil {
		return Plan{}, err
	}
	return new(Sources).plan(t, a.ToolID, dir, append(slices.Clone(a.Args), "--listen=-"), true, a.SourceDateEpoch)
}

// PlanCObject reuses the connection's verified library, never a previous job's sources.
func (shared *Sources) PlanCObject(t Tool, a Action, dir string) (Plan, error) {
	if a.CLibrary == "" {
		return Plan{}, errors.New("missing Zig C library identity")
	}
	if err := repro.ValidateSourceDateEpoch(a.SourceDateEpoch); err != nil {
		return Plan{}, err
	}
	if err := shared.CheckCLibrary(t, a); err != nil {
		return Plan{}, err
	}
	for _, name := range a.Dirs {
		if !safePath(name) {
			return Plan{}, errors.New("invalid C directory")
		}
		if err := os.MkdirAll(filepath.Join(dir, name), 0700); err != nil {
			return Plan{}, err
		}
	}
	job := &Sources{Cache: shared.Cache, worker: true}
	job.full.Do(func() { job.id = a.CLibrary })
	return job.plan(t, a.ToolID, dir, append(slices.Clone(a.Args), "--listen=-"), true, a.SourceDateEpoch)
}

func (shared *Sources) plan(t Tool, id, dir string, args []string, listen bool, epoch string) (Plan, error) {
	p := Plan{Action: Action{ToolID: id, Version: t.Version, SourceDateEpoch: epoch}, Dir: dir, Listen: listen}
	if len(args) == 0 || !(IsCompile(args) || args[0] == "run" || listen && args[0] == "translate-c") {
		return p, errors.New("not a compile")
	}
	for _, k := range []string{"ZIG_LIBC", "CPATH", "C_INCLUDE_PATH", "CPLUS_INCLUDE_PATH", "LIBRARY_PATH", "HOMEBREW_PREFIX", "NIX_CFLAGS_COMPILE", "NIX_CFLAGS_LINK", "NIX_LDFLAGS"} {
		if os.Getenv(k) != "" {
			return p, fmt.Errorf("local toolchain environment %s", k)
		}
	}
	if !listen && args[0] == "test-obj" {
		return p, errors.New("test-obj requires native test options")
	}
	args = slices.Clone(args)
	if listen {
		if args[len(args)-1] != "--listen=-" {
			return p, errors.New("not a one-shot compile")
		}
		args = args[:len(args)-1]
	} else if args[0] == "run" {
		p.Run = true
		if idx := slices.Index(args, "--"); idx >= 0 {
			p.RunArgs = args[idx+1:]
			args = args[:idx]
		}
		args[0] = "build-exe"
	} else if args[0] == "test" {
		p.Run = true
	}
	p.Cache = os.Getenv("ZIG_LOCAL_CACHE_DIR")
	if p.Cache == "" {
		p.Cache = ".zig-cache"
	}
	if args[0] == "translate-c" {
		return p.planTranslation(t, shared, args)
	}
	if isForeign(args[1:]) {
		if runtime.GOOS != "linux" {
			return p, errors.New("C code and native libraries are cached on Linux only")
		}
		p.Foreign = &Foreign{native: !slices.Contains(args, "-target")}
	}
	src := newSources(dir, shared)
	aliases := make(map[string]bool)
	p.Args = []string{args[0]}
	var hasTarget, nativeTarget, hasCPU, hasModule bool
	addTarget := func() {
		if p.Foreign != nil && (!hasTarget || nativeTarget) {
			// An explicit target would select Zig's own C library.
			p.Foreign.native = true
			return
		}
		if !hasTarget {
			p.Args = append(p.Args, "-target", t.Target)
		}
		// Last -target sets default CPU; explicit -mcpu may appear anywhere.
		if (!hasTarget || nativeTarget) && !hasCPU {
			p.Args = append(p.Args, "-mcpu", t.CPU)
		}
	}
	global, lib := t.Global, t.Lib
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if !utf8.ValidString(arg) {
			return p, errors.New("non-UTF-8 argument")
		}
		if p.Foreign != nil {
			n, err := p.foreignArg(args[i:])
			if err != nil {
				return p, err
			}
			if n > 0 {
				if p.Name == "" && foreignFile(arg) {
					p.Name = strings.TrimSuffix(filepath.Base(arg), filepath.Ext(arg))
				}
				p.Args = append(p.Args, args[i:i+n]...)
				i += n - 1
				continue
			}
		}
		switch arg {
		case "--cache-dir", "--global-cache-dir", "--zig-lib-dir", "--build-root", "--name", "--dep", "-O", "-target", "-mcpu", "--test-filter", "--test-runner", "--error-limit", "--color", "--version", "-mcmodel", "--subsystem", "--entry", "--export", "--stack", "--image-base", "--section-start":
			i++
			if i == len(args) {
				return p, fmt.Errorf("missing value for %s", arg)
			}
			val := args[i]
			if !utf8.ValidString(val) {
				return p, errors.New("non-UTF-8 option")
			}
			switch arg {
			case "--dep":
				alias, _, _ := strings.Cut(val, "=")
				aliases[alias] = true
			case "--cache-dir":
				p.Cache = val
				continue
			case "--global-cache-dir":
				global = abs(dir, val)
				continue
			case "--zig-lib-dir":
				lib = abs(dir, val)
				continue
			case "--build-root":
				if strings.HasPrefix(t.Version, "0.16.") {
					return p, errors.New("Zig 0.16 does not accept --build-root")
				}
				if abs(dir, val) != dir {
					return p, errors.New("separate build root")
				}
				continue
			case "--name":
				if !safePath(val) || strings.Contains(val, "/") {
					return p, errors.New("invalid output name")
				}
				p.Name = val
			case "-target":
				nativeTarget = val == "native"
				if p.Foreign != nil {
					nativeTarget = strings.Contains(val, "native")
				} else if nativeTarget {
					val = t.Target
				}
				if p.Foreign == nil && strings.Contains(val, "native") {
					return p, errors.New("partially native target")
				}
				hasTarget = true
			case "-mcpu":
				if p.Foreign != nil && strings.HasPrefix(val, "native") {
					p.Foreign.native = true
				} else if val == "native" {
					val = t.CPU
				} else if strings.HasPrefix(val, "native") {
					return p, errors.New("relative native CPU features")
				}
				hasCPU = true
			case "--test-runner":
				path, err := src.local(val)
				if err != nil {
					return p, err
				}
				if err := src.addModule(path, nil); err != nil {
					return p, err
				}
				val = path
			}
			// Zig names the modules of a package's build script after its path.
			if strings.ContainsAny(val, "/\\") && arg != "--test-runner" && !(p.Script && arg == "--dep") {
				return p, errors.New("path in compiler flag")
			}
			p.Args = append(p.Args, arg, val)
			continue
		case "--test-no-exec":
			if args[0] != "test" {
				return p, errors.New("unexpected test option")
			}
			p.Run = false
			continue
		case "-femit-bin":
			// A bare switch resets a previously selected filename.
			p.Output = ""
			continue
		case "-fincremental":
			// The compiler keeps state that no other build can use.
			return p, errors.New("incremental compilation stays with Zig")
		}
		switch {
		case strings.HasPrefix(arg, "-M"):
			name, path, ok := strings.Cut(arg, "=")
			if !ok && p.Foreign != nil && !strings.ContainsAny(name, "/\\") {
				// A module of a C library has no Zig file.
				clear(aliases)
				if p.Name == "" {
					p.Name = strings.TrimPrefix(name, "-M")
				}
				addTarget()
				hasModule, hasTarget, nativeTarget, hasCPU = true, false, false, false
				p.Args = append(p.Args, arg)
				continue
			}
			if !ok || path == "" || !strings.HasSuffix(path, ".zig") || (strings.ContainsAny(name, "/\\") && !p.Script) {
				return p, errors.New("non-Zig module")
			}
			if listen && name == "-Mroot" && abs(dir, path) == t.scriptRoot() {
				if runtime.GOOS != "linux" {
					return p, ErrScript
				}
				p.Script = true
				clear(aliases)
				addTarget()
				hasModule, hasTarget, nativeTarget, hasCPU = true, false, false, false
				p.Args = append(p.Args, scriptRoot)
				continue
			}
			local, err := src.local(path)
			if err != nil {
				return p, err
			}
			if err := src.addModule(local, aliases); err != nil {
				return p, err
			}
			clear(aliases)
			if p.Name == "" {
				p.Name = strings.TrimPrefix(name, "-M")
			}
			addTarget()
			hasModule, hasTarget, nativeTarget, hasCPU = true, false, false, false
			p.Args = append(p.Args, name+"="+local)
		case strings.HasPrefix(arg, "-femit-bin=") && !listen:
			if p.Output != "" || len(arg) == len("-femit-bin=") {
				return p, errors.New("invalid output option")
			}
			p.Output = strings.TrimPrefix(arg, "-femit-bin=")
		case !strings.HasPrefix(arg, "-") && strings.HasSuffix(arg, ".zig"):
			path, err := src.local(arg)
			if err != nil {
				return p, err
			}
			// Keep "./" on @file or -flag filenames so workers do not parse them as flags.
			if strings.HasPrefix(path, "@") || strings.HasPrefix(path, "-") {
				return p, errors.New("response file or option-like source name")
			}
			if err := src.addModule(path, aliases); err != nil {
				return p, err
			}
			if p.Name == "" {
				p.Name = baseName(path)
			}
			p.Args = append(p.Args, path)
		case strings.HasPrefix(arg, "-mcpu="):
			cpu := strings.TrimPrefix(arg, "-mcpu=")
			if p.Foreign != nil && strings.HasPrefix(cpu, "native") {
				p.Foreign.native = true
			} else if cpu == "native" {
				cpu = t.CPU
			} else if strings.HasPrefix(cpu, "native") {
				return p, errors.New("relative native CPU features")
			}
			if strings.ContainsAny(cpu, "/\\") {
				return p, errors.New("invalid CPU")
			}
			p.Args = append(p.Args, "-mcpu", cpu)
			hasCPU = true
		case portableFlag(arg):
			p.Args = append(p.Args, arg)
		default:
			return p, fmt.Errorf("unsupported argument %q", arg)
		}
	}
	if global != t.Global || lib != t.Lib {
		return p, errors.New("custom toolchain directories")
	}
	if !hasModule {
		addTarget()
	}
	if p.Name == "" {
		return p, errors.New("missing Zig source")
	}
	p.Cache = abs(dir, p.Cache)
	if p.Foreign != nil && (slices.Contains(p.Args, "-rpath") || slices.ContainsFunc(p.Foreign.Inputs, versionedSharedObject)) {
		if err := p.planShared(src); err != nil {
			return p, err
		}
	}
	var err error
	p.EmbedConcat = src.joined
	if p.Files, err = src.manifest(); p.Foreign != nil && len(src.files) == 0 {
		err = nil // A library can consist of C code only.
	}
	if err == nil && p.Foreign != nil {
		err = p.finishForeign(t, shared)
		if err == nil {
			if err := p.portable(t, id, src); err != nil {
				p.ClientOnly = err.Error()
			}
		}
	}
	if err == nil {
		err = p.prepareOutput(t.Version)
	}
	return p, err
}

func baseName(s string) string { return strings.TrimSuffix(filepath.Base(s), ".zig") }

func portableFlag(arg string) bool {
	if strings.ContainsAny(arg, "/\\") {
		return false
	}
	// Exact flag allowlist (open "-f" prefix would match arg-taking -framework).
	switch arg {
	case "--build-id=uuid":
		return false
	case "-Odebug", "-Osafe", "-Ofast", "-Osmall", "-ODebug", "-OReleaseSafe", "-OReleaseFast", "-OReleaseSmall",
		"-dynamic", "-static", "-shared", "-rdynamic", "-pie", "-no-pie", "-r", "-s", "-ObjC",
		"-gdwarf32", "-gdwarf64", "-mred-zone", "-mno-red-zone", "-municode",
		"-fno-incremental", "-fno-fuzz", "-fno-emit-asm", "-fno-emit-docs", "-fno-emit-h",
		"-fno-emit-implib", "-fno-emit-llvm-bc", "-fno-emit-llvm-ir", "--build-id",
		"--gc-sections", "--no-gc-sections", "--export-dynamic", "--no-entry", "--import-memory",
		"--export-memory", "--import-table", "--export-table", "--shared-memory", "--no-gc-sections-for-debug":
		return true
	}
	if opt, value, ok := strings.Cut(arg, "="); ok && value != "" {
		switch opt {
		case "-ofmt", "-mcmodel", "-mexec-model", "-fentry", "-fsoname", "-freference-trace",
			"-fsanitize-c", "-fpatchable-function-entry", "--build-id", "--compress-debug-sections",
			"--initial-memory", "--max-memory", "--global-base", "--export", "--entry":
			return true
		}
	}
	if jobs, ok := strings.CutPrefix(arg, "-j"); ok {
		return jobs != "" && strings.Trim(jobs, "0123456789") == ""
	}
	if opt, ok := strings.CutPrefix(arg, "-f"); ok {
		switch strings.TrimPrefix(opt, "no-") {
		case "PIC", "PIE", "allow-shlib-undefined", "allow-so-scripts", "async-unwind-tables",
			"builtin", "clang", "compiler-rt", "data-sections", "dll-export-fns", "each-lib-rpath",
			"entry", "error-tracing", "formatted-panics", "function-sections", "libllvm", "lld",
			"llvm", "lto", "omit-frame-pointer", "reference-trace", "sanitize-c", "sanitize-thread",
			"single-threaded", "soname", "stack-check", "stack-protector", "strip", "structured-cfg",
			"ubsan-rt", "unwind-tables", "valgrind":
			return true
		}
	}
	return false
}

// HasGenerated checks that Zig's global-cache generated files for this script still exist.
func (r Report) HasGenerated(t Tool) error {
	for _, input := range r.Inputs {
		if input[0] == 4 {
			if _, err := os.Stat(filepath.Join(t.Global, input[1:])); err != nil {
				return err
			}
		}
	}
	return nil
}

// CheckInputs verifies Zig's reported project reads are a subset of the staged manifest.
func (a Action) CheckInputs(r Report, dir, cache string) error {
	known := make(map[string]bool, len(a.Files))
	for _, f := range a.Files {
		known[f.Path] = true
	}
	for _, input := range r.Inputs {
		path := input[1:]
		switch input[0] {
		case 2:
			if !inToolchain(path) && !a.cHeader(path) {
				return fmt.Errorf("unverified Zig library input %q", path)
			}
			continue
		case 3:
			path = abs(cache, path)
		case 4:
			if strings.HasPrefix(path, "b/") && strings.HasSuffix(path, "/builtin.zig") {
				continue
			}
			return fmt.Errorf("unstaged global input %q", path)
		}
		rel, err := filepath.Rel(dir, abs(dir, path))
		if err != nil || !known[filepath.ToSlash(rel)] {
			return fmt.Errorf("unstaged compiler input %q", path)
		}
	}
	if len(r.Inputs) == 0 {
		return errors.New("missing file input report")
	}
	return nil
}

// Primary selects the requested artifact (skipping LLVM scratch like app_zcu.o).
func (p Plan) Primary(files []store.File) (store.File, error) {
	name := p.Name
	var candidates []string
	switch p.Args[0] {
	case "test":
		if !slices.Contains(p.Args, "--name") {
			name = "test"
		}
		fallthrough
	case "build-exe":
		candidates = []string{name, name + ".exe", name + ".wasm", name + ".c"}
	case "build-obj", "test-obj":
		candidates = []string{name + ".o", name + ".obj", name + ".c"}
	case "build-lib":
		candidates = []string{"lib" + name + ".a", "lib" + name + ".so", "lib" + name + ".dylib", name + ".dll", name + ".lib", name + ".a", name + ".wasm"}
	}
	for _, want := range candidates {
		for _, f := range files {
			if f.Path == want && safePath(f.Path) && filepath.Base(f.Path) == f.Path {
				return f, nil
			}
		}
	}
	return store.File{}, errors.New("unrecognized primary output")
}
