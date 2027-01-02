package cosmo

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gust/internal/store"
)

// Invocation holds a parsed, eligible Cosmopolitan compile-only command.
type Invocation struct {
	Driver       Driver
	Dir          string
	Args         []string
	Source       string // resolved absolute source path
	SourceArg    string // original source argument
	PrimaryObj   string // absolute primary object path
	CompanionObj string // absolute .aarch64 companion object path (fat drivers only)
	PrimaryDep   string // absolute primary dependency file path (empty if none)
	CompanionDep string // absolute .aarch64 companion depfile path (fat drivers only)
	DepRequired  bool   // whether PrimaryDep is guaranteed to be written on success
	Mode         string // effective MODE: "", "dbg", "tiny", "sysv", "optlinux", "tinylinux"
	Opt          string // last accepted optimization flag
	CXX          bool   // effective language (C++ if true, C if false)
	UseClang     bool   // true when -mclang is active (fat drivers only)
	MCosmo       bool   // true when -mcosmo is active
	Cosmos       string // COSMOS environment value (cosmocross only)
	Env          map[string]string
	// Preprocessor arguments forwarded to per-leg -M dependency probes.
	PrepFlags    []string
	X86PrepFlags []string
	ArmPrepFlags []string
}

// envKeyNames lists environment variables that affect Cosmopolitan compilation.
var envKeyNames = []string{
	"MODE",
	"COSMOS",
	"SOURCE_DATE_EPOCH",
	"CPATH",
	"C_INCLUDE_PATH",
	"CPLUS_INCLUDE_PATH",
	"GCC_EXEC_PREFIX",
	"COMPILER_PATH",
	"LANG",
	"LC_ALL",
	"LC_CTYPE",
	"LC_MESSAGES",
	"LANGUAGE",
	"GCC_COLORS",
	"CCC_OVERRIDE_OPTIONS",
}

// Parse validates a cacheable single-source -c Cosmopolitan call (unsupported flags error for pass-through).
func Parse(driver Driver, dir string, args []string, env []string) (Invocation, error) {
	em := envMap(env)
	for _, blocked := range []string{"BUILDLOG", "DEPENDENCIES_OUTPUT", "SUNPRO_DEPENDENCIES"} {
		if em[blocked] != "" {
			return Invocation{}, fmt.Errorf("%s is set", blocked)
		}
	}
	inv := Invocation{
		Driver: driver,
		Dir:    dir,
		Args:   slices.Clone(args),
		Mode:   em["MODE"],
		CXX:    driver.CXX,
		Cosmos: em["COSMOS"],
		Env:    make(map[string]string, len(envKeyNames)),
	}
	for _, k := range envKeyNames {
		if v, ok := em[k]; ok {
			inv.Env[k] = v
		}
	}
	if !driver.Fat {
		inv.Env["COSMOS"] = em["COSMOS"]
	}

	var (
		compileOnly bool
		output      string
		depOutput   string
		hasMD       bool
		explicitX   string
		sources     []string
	)

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if driver.Fat && strings.Contains(arg, " ") {
			return Invocation{}, errors.New("cosmocc argument contains space")
		}
		if arg == "" {
			return Invocation{}, errors.New("empty argument")
		}
		if strings.HasPrefix(arg, "@") {
			return Invocation{}, errors.New("response files are not cached")
		}
		if arg == "-" {
			return Invocation{}, errors.New("standard input is not cached")
		}
		if !strings.HasPrefix(arg, "-") {
			if !isSourceFile(arg) {
				return Invocation{}, fmt.Errorf("non-source input %q", filepath.Base(arg))
			}
			sources = append(sources, arg)
			continue
		}

		// Two-argument options.
		switch arg {
		case "-o":
			if i+1 >= len(args) {
				return Invocation{}, errors.New("missing value for -o")
			}
			i++
			output = args[i]
			continue
		case "-MF":
			if i+1 >= len(args) {
				return Invocation{}, errors.New("missing value for -MF")
			}
			i++
			depOutput = args[i]
			continue
		case "-MT":
			if i+1 >= len(args) {
				return Invocation{}, errors.New("missing value for -MT")
			}
			i++
			continue
		case "-MQ":
			if driver.Fat {
				// cosmocc treats -MQ as DEPENDENCY_OUTPUT; pass through to preserve behavior.
				return Invocation{}, errors.New("-MQ on fat cosmocc passes through")
			}
			if i+1 >= len(args) {
				return Invocation{}, errors.New("missing value for -MQ")
			}
			i++
			continue
		case "-x":
			if i+1 >= len(args) {
				return Invocation{}, errors.New("missing value for -x")
			}
			i++
			explicitX = args[i]
			if explicitX != "c" && explicitX != "c++" && explicitX != "none" {
				return Invocation{}, fmt.Errorf("unsupported language -x %s", explicitX)
			}
			inv.PrepFlags = append(inv.PrepFlags, "-x", explicitX)
			continue
		case "-I", "-isystem", "-iquote", "-idirafter", "-include", "-imacros", "-D", "-U":
			if i+1 >= len(args) {
				return Invocation{}, fmt.Errorf("missing value for %s", arg)
			}
			i++
			val := args[i]
			if arg == "-D" || arg == "-U" {
				if err := checkClocklessMacro(val); err != nil {
					return Invocation{}, err
				}
			}
			inv.PrepFlags = append(inv.PrepFlags, arg, val)
			continue
		case "-param", "--param", "-Xpreprocessor":
			return Invocation{}, fmt.Errorf("unsupported option %s", arg)
		}

		// Single-argument and attached-value options.
		switch {
		case arg == "-c":
			compileOnly = true
		case strings.HasPrefix(arg, "-o") && len(arg) > 2:
			output = arg[2:]
		case strings.HasPrefix(arg, "-MF") && len(arg) > 3:
			depOutput = arg[3:]
		case strings.HasPrefix(arg, "-MT") && len(arg) > 3:
			// Target name does not affect dependency scanning.
		case strings.HasPrefix(arg, "-MQ") && len(arg) > 3:
			if driver.Fat {
				return Invocation{}, errors.New("-MQ on fat cosmocc passes through")
			}
		case arg == "-MD" || arg == "-MMD":
			hasMD = true
		case arg == "-MP":
			// Phony target flag does not affect dependency scanning.
		case arg == "-E" || arg == "-M" || arg == "-MM" || arg == "-S" || arg == "-MG" ||
			arg == "-v" || arg == "-###" || arg == "-save-temps" || arg == "--save-temps" ||
			arg == "--version" || arg == "--help" || arg == "-dumpversion" || arg == "-dumpmachine" ||
			arg == "-dumpfullversion" || arg == "--coverage" || arg == "-ftest-coverage":
			return Invocation{}, fmt.Errorf("non-compile option %s", arg)
		case arg == "-mcosmo":
			inv.MCosmo = true
		case arg == "-mdbg":
			inv.Mode = "dbg"
		case arg == "-mtiny":
			inv.Mode = "tiny"
		case arg == "-msysv":
			inv.Mode = "sysv"
		case arg == "-moptlinux":
			inv.Mode = "optlinux"
		case arg == "-mtinylinux":
			inv.Mode = "tinylinux"
		case arg == "-mclang":
			if !driver.Fat {
				return Invocation{}, errors.New("-mclang is only supported on fat drivers")
			}
			inv.UseClang = true
		case arg == "-mgcc":
			if !driver.Fat {
				return Invocation{}, errors.New("-mgcc is only supported on fat drivers")
			}
			inv.UseClang = false
		case arg == "-m64":
			// Ignored by cosmocc/cosmocross.
		case strings.HasPrefix(arg, "-Xx86_64"):
			if !driver.Fat {
				return Invocation{}, errors.New("-Xx86_64 is only supported on fat drivers")
			}
			sub := strings.TrimPrefix(arg, "-Xx86_64")
			if err := validateArchSubFlag(sub); err != nil {
				return Invocation{}, err
			}
			if sub != "" {
				inv.X86PrepFlags = append(inv.X86PrepFlags, sub)
			}
		case strings.HasPrefix(arg, "-Xaarch64"):
			if !driver.Fat {
				return Invocation{}, errors.New("-Xaarch64 is only supported on fat drivers")
			}
			sub := strings.TrimPrefix(arg, "-Xaarch64")
			if err := validateArchSubFlag(sub); err != nil {
				return Invocation{}, err
			}
			if sub != "" {
				inv.ArmPrepFlags = append(inv.ArmPrepFlags, sub)
			}
		case strings.HasPrefix(arg, "-x") && len(arg) > 2:
			explicitX = arg[2:]
			if explicitX != "c" && explicitX != "c++" && explicitX != "none" {
				return Invocation{}, fmt.Errorf("unsupported language %s", arg)
			}
			inv.PrepFlags = append(inv.PrepFlags, arg)
		// Match optimization flags exactly. A prefix check would also admit -ObjC.
		case arg == "-O" || arg == "-O0" || arg == "-O1" || arg == "-O2" || arg == "-O3" || arg == "-Os" || arg == "-Og" || arg == "-Ofast" || arg == "-Oz":
			inv.Opt = arg
			inv.PrepFlags = append(inv.PrepFlags, arg)
		case strings.HasPrefix(arg, "-D") || strings.HasPrefix(arg, "-U"):
			if err := checkClocklessMacro(arg[2:]); err != nil {
				return Invocation{}, err
			}
			inv.PrepFlags = append(inv.PrepFlags, arg)
		case strings.HasPrefix(arg, "-I") || strings.HasPrefix(arg, "-isystem") ||
			strings.HasPrefix(arg, "-iquote") || strings.HasPrefix(arg, "-idirafter") ||
			strings.HasPrefix(arg, "-include") || strings.HasPrefix(arg, "-imacros"):
			inv.PrepFlags = append(inv.PrepFlags, arg)
		case isAllowedFlag(arg):
			// Codegen flags like -fPIC/-fstack-protector define macros needed by scan; warnings do not.
			if !strings.HasPrefix(arg, "-W") && arg != "-w" {
				inv.PrepFlags = append(inv.PrepFlags, arg)
			}
		default:
			return Invocation{}, fmt.Errorf("unsupported option %s", arg)
		}
	}

	if !compileOnly {
		return Invocation{}, errors.New("not a compile-only (-c) invocation")
	}
	if len(sources) != 1 {
		return Invocation{}, fmt.Errorf("expected one source file, got %d", len(sources))
	}

	switch explicitX {
	case "c":
		inv.CXX = false
	case "c++":
		inv.CXX = true
	}

	inv.SourceArg = sources[0]
	inv.Source = resolvePath(dir, sources[0])

	if output == "" {
		base := filepath.Base(sources[0])
		ext := filepath.Ext(base)
		output = strings.TrimSuffix(base, ext) + ".o"
	}
	inv.PrimaryObj = resolvePath(dir, output)
	if driver.Fat {
		inv.CompanionObj = MangleArchPath(inv.PrimaryObj, "aarch64")
	}

	if hasMD {
		if driver.Fat {
			dep := depOutput
			if dep == "" {
				if hasExplicitOutput(args) {
					dep = output + ".d"
				} else {
					base := filepath.Base(sources[0])
					dep = strings.TrimSuffix(base, filepath.Ext(base)) + ".d"
				}
			}
			inv.PrimaryDep = resolvePath(dir, dep)
			inv.CompanionDep = MangleArchPath(inv.PrimaryDep, "aarch64")
			inv.DepRequired = true
		} else {
			if depOutput != "" {
				inv.PrimaryDep = resolvePath(dir, depOutput)
				inv.DepRequired = true
			} else {
				ext := filepath.Ext(output)
				inv.PrimaryDep = resolvePath(dir, strings.TrimSuffix(output, ext)+".d")
				// On x86_64 cosmocross, tlscc rewrites -o to a temp .s; implicit .d writes only if tlscc is skipped.
				inv.DepRequired = driver.Arch == "aarch64" || inv.Mode == "optlinux" || inv.Mode == "tinylinux"
			}
		}
	}

	return inv, nil
}

func hasExplicitOutput(args []string) bool {
	for _, a := range args {
		if a == "-o" || (strings.HasPrefix(a, "-o") && len(a) > 2) {
			return true
		}
	}
	return false
}

func isSourceFile(path string) bool {
	switch filepath.Ext(path) {
	case ".c", ".cc", ".cpp", ".cxx", ".C", ".i", ".ii":
		return true
	default:
		return false
	}
}

// resolvePath resolves p preserving symlinks before ".." (lexical clean would be wrong).
func resolvePath(dir, p string) string {
	if !filepath.IsAbs(p) {
		p = strings.TrimSuffix(dir, "/") + "/" + p
	}
	if slices.Contains(strings.Split(p, "/"), "..") {
		i := strings.LastIndexByte(p, '/')
		if real, err := filepath.EvalSymlinks(p[:i+1]); err == nil && p[i+1:] != ".." {
			return filepath.Join(real, p[i+1:])
		}
	}
	return filepath.Clean(p)
}

func checkClocklessMacro(def string) error {
	for _, tok := range []string{"__DATE__", "__TIME__", "__TIMESTAMP__"} {
		if strings.Contains(def, tok) {
			return fmt.Errorf("clock-dependent macro %s", tok)
		}
	}
	return nil
}

func validateArchSubFlag(sub string) error {
	if sub == "" {
		return nil
	}
	if strings.Contains(sub, " ") {
		return errors.New("multi-word arch flag passes through")
	}
	if sub == "-march=native" || sub == "-mtune=native" {
		return fmt.Errorf("host-specific flag %s", sub)
	}
	if strings.HasPrefix(sub, "-D") || strings.HasPrefix(sub, "-U") {
		return checkClocklessMacro(sub[2:])
	}
	if isAllowedFlag(sub) {
		return nil
	}
	return fmt.Errorf("unsupported arch flag %s", sub)
}

func isAllowedFlag(arg string) bool {
	switch arg {
	case "-w", "-ansi", "-pedantic", "-pedantic-errors", "-pipe", "-pthread", "-static",
		"-nostdinc", "-nostdinc++", "-g", "-g0", "-g1", "-g2", "-g3", "-ggdb",
		"-gline-tables-only", "-fno-exceptions", "-fexceptions", "-fno-rtti", "-frtti",
		"-fPIC", "-fpic", "-fPIE", "-fpie", "-fno-PIC", "-fno-pic", "-fno-PIE", "-fno-pie",
		"-ffunction-sections", "-fdata-sections", "-fomit-frame-pointer", "-fno-omit-frame-pointer",
		"-fsigned-char", "-funsigned-char", "-fwrapv", "-fno-wrapv",
		"-fstrict-aliasing", "-fno-strict-aliasing", "-fstrict-overflow", "-fno-strict-overflow",
		"-ffast-math", "-funsafe-math-optimizations", "-fno-common", "-fcommon",
		"-fcolor-diagnostics", "-fno-color-diagnostics", "-fdiagnostics-color",
		"-fstack-protector", "-fstack-protector-strong", "-fstack-protector-all",
		"-fno-stack-protector", "-fvisibility=hidden", "-fvisibility=default",
		"-fvisibility-inlines-hidden", "-funroll-loops", "-fno-unroll-loops",
		"-finline-functions", "-fno-inline", "-fmerge-all-constants",
		"-fno-semantic-interposition", "-fno-ident", "-fno-gnu-unique",
		"-fno-math-errno", "-fno-trapping-math", "-frecord-gcc-switches",
		"-fno-plt", "-fno-threadsafe-statics", "-fno-builtin",
		"-fshort-enums", "-fshort-wchar", "-fms-extensions", "-fgnu89-inline",
		"-mno-red-zone", "-mno-tls-direct-seg-refs", "-mlong-double-64":
		return true
	}
	switch {
	case strings.HasPrefix(arg, "-std="):
		return true
	case strings.HasPrefix(arg, "-W"):
		// Reject -Wa,/-Wl,/-Wp, which can smuggle arbitrary side-effecting options.
		if strings.HasPrefix(arg, "-Wa,") || strings.HasPrefix(arg, "-Wl,") || strings.HasPrefix(arg, "-Wp,") {
			return false
		}
		return true
	case strings.HasPrefix(arg, "-gdwarf"):
		return true
	case strings.HasPrefix(arg, "-fdiagnostics-color="):
		return true // Other formats can write a file of their own.
	case strings.HasPrefix(arg, "-fdebug-prefix-map=") ||
		strings.HasPrefix(arg, "-ffile-prefix-map=") ||
		strings.HasPrefix(arg, "-fmacro-prefix-map="):
		return true
	case strings.HasPrefix(arg, "-fsanitize="):
		return !strings.Contains(arg, "thread")
	case strings.HasPrefix(arg, "-fno-sanitize="):
		return true
	case strings.HasPrefix(arg, "-fpatchable-function-entry="):
		return true
	case strings.HasPrefix(arg, "-fvisibility="):
		return true
	case strings.HasPrefix(arg, "-march=") || strings.HasPrefix(arg, "-mtune=") || strings.HasPrefix(arg, "-mcpu="):
		val := arg[strings.IndexByte(arg, '=')+1:]
		return val != "" && val != "native"
	case strings.HasPrefix(arg, "-msse") || strings.HasPrefix(arg, "-mavx") ||
		strings.HasPrefix(arg, "-mfma") || strings.HasPrefix(arg, "-mf16c") ||
		strings.HasPrefix(arg, "-mbmi") || strings.HasPrefix(arg, "-mpopcnt") ||
		strings.HasPrefix(arg, "-maes") || strings.HasPrefix(arg, "-msha") ||
		strings.HasPrefix(arg, "-mpclmul") || strings.HasPrefix(arg, "-mno-"):
		return true
	}
	return false
}

// Fingerprint hashes the Cosmopolitan driver, helpers, and active compilers,
// memoized under cacheDir by (path, size, mode, mtime, ctime).
func Fingerprint(cacheDir, exe string, driver Driver, cxx, useClang bool) (string, error) {
	paths, err := toolchainFiles(exe, driver, cxx, useClang)
	if err != nil {
		return "", err
	}
	type entry struct {
		path string
		info fs.FileInfo
	}
	entries := make([]entry, 0, len(paths))
	meta := sha256.New()
	fmt.Fprintf(meta, "cosmo-tool-v1\x00%s\x00%t\x00%t\x00", driver.Name, cxx, useClang)
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			return "", err
		}
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("non-regular toolchain file %s", p)
		}
		entries = append(entries, entry{path: p, info: info})
		fmt.Fprintf(meta, "%s\x00%d/%d/%d/%d\n", p, info.Size(), info.Mode(), info.ModTime().UnixNano(), store.StampOf(info).Change)
	}
	memo := filepath.Join(cacheDir, "support", "fingerprints", "cosmo-"+hex.EncodeToString(meta.Sum(nil)))
	if b, err := os.ReadFile(memo); err == nil && store.ValidHash(string(b)) {
		return string(b), nil
	}

	h := sha256.New()
	fmt.Fprintf(h, "cosmo-tool-v1\x00%s\x00%t\x00%t\x00", driver.Name, cxx, useClang)
	buf := make([]byte, 128<<10)
	for _, e := range entries {
		fmt.Fprintf(h, "%s\x00%d\x00", filepath.Base(e.path), e.info.Size())
		in, err := os.Open(e.path)
		if err != nil {
			return "", err
		}
		n, err := io.CopyBuffer(h, struct{ io.Reader }{in}, buf)
		closeErr := in.Close()
		if err != nil {
			return "", err
		}
		if closeErr != nil {
			return "", closeErr
		}
		if n != e.info.Size() {
			return "", errors.New("cosmopolitan toolchain changed while hashing")
		}
	}
	id := hex.EncodeToString(h.Sum(nil))
	if cacheDir != "" {
		_ = store.Atomic(memo, 0600, func(w io.Writer) error { _, err := io.WriteString(w, id); return err })
	}
	return id, nil
}

func toolchainFiles(exe string, driver Driver, cxx, useClang bool) ([]string, error) {
	bin := filepath.Dir(exe)
	root := filepath.Dir(bin)
	var files []string
	add := func(p string) {
		if p != "" {
			files = append(files, filepath.Clean(p))
		}
	}
	add(exe)
	if resolved, err := filepath.EvalSymlinks(exe); err == nil && resolved != exe {
		add(resolved)
	}
	add(filepath.Join(bin, "fixupobj"))

	arches := []string{driver.Arch}
	if driver.Fat {
		arches = []string{"x86_64", "aarch64"}
		add(filepath.Join(bin, "tlscc"))
		add(filepath.Join(bin, "mktemper"))
	} else if driver.Arch == "x86_64" {
		add(filepath.Join(bin, "tlscc"))
	}

	if useClang {
		add(filepath.Join(root, "libexec", "clang"))
	} else {
		for _, arch := range arches {
			cc := arch + "-linux-cosmo-gcc"
			if cxx {
				cc = arch + "-linux-cosmo-g++"
			}
			add(filepath.Join(bin, cc))
			// Include the compiler backend (cc1/cc1plus) and assembler under libexec/gcc/<arch>-linux-cosmo/*.
			gccDir := filepath.Join(root, "libexec", "gcc", arch+"-linux-cosmo")
			versions, err := os.ReadDir(gccDir)
			if err != nil {
				return nil, fmt.Errorf("missing cosmopolitan compiler backend under %s: %w", gccDir, err)
			}
			foundBackend := false
			for _, v := range versions {
				if !v.IsDir() {
					continue
				}
				vdir := filepath.Join(gccDir, v.Name())
				// The source decides which one runs, not the name of the driver.
				for _, backend := range []string{"cc1", "cc1plus"} {
					if _, err := os.Stat(filepath.Join(vdir, backend)); err == nil {
						add(filepath.Join(vdir, backend))
						foundBackend = true
					}
				}
				if _, err := os.Stat(filepath.Join(vdir, "as")); err == nil {
					add(filepath.Join(vdir, "as"))
				}
			}
			if !foundBackend {
				return nil, fmt.Errorf("missing cosmopolitan backend for %s", arch)
			}
		}
	}

	slices.Sort(files)
	return slices.Compact(files), nil
}
