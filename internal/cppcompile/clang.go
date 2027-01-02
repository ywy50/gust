package cppcompile

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gust/internal/repro"
	"gust/internal/store"
)

var clangPath = regexp.MustCompile(`^/(?:usr/|usr/lib/llvm-?[0-9]+/)?bin/clang(?:\+\+)?(?:-[0-9]+)?$`)
var clangTarget = regexp.MustCompile(`^(x86_64|aarch64)-(?:unknown-|pc-|none-)?linux-gnu$`)

// IsClang identifies system driver names, including CMake's absolute paths.
func IsClang(path string) bool { return clangPath.MatchString(path) }

func (t *Tool) inspectClang(ctx context.Context) (*Tool, error) {
	real, err := filepath.EvalSymlinks(t.Exe)
	if err != nil || !IsClang(real) {
		return nil, errors.New("unverified Clang executable path")
	}
	version, err := compilerCommand(ctx, t.Exe, "--no-default-config", "--version").Output()
	if err != nil || !strings.Contains(string(version), "clang version ") || strings.Contains(string(version), "(Fil-C ") {
		return nil, errors.New("unverified Clang driver")
	}
	t.Clang, t.Frontend = true, real
	return t.inspectPrograms(ctx)
}

// ConfigureClang retains the client's original response arguments and home
// only for local driver discovery. Neither enters the worker environment.
func (p *Invocation) ConfigureClang(env, raw []string) error {
	p.raw = raw
	for _, kv := range env {
		name, value, _ := strings.Cut(kv, "=")
		switch {
		case name == "HOME":
			p.home = kv
		case name == "NO_COLOR" && value != "":
			p.noColor = true
		case name == "SOURCE_DATE_EPOCH":
			if n, err := repro.ParseSourceDateEpoch(value); err != nil || n > repro.MaxCompilerEpoch {
				return errors.New("unverified Clang SOURCE_DATE_EPOCH")
			}
		case name == "CLANG_FLAGS", name == "LLVM_IAS", name == "LLVM_PREFIX", name == "LLVM_SUFFIX":
			// Kbuild expands these Make variables into the original argv.
			continue
		case strings.HasPrefix(name, "CCC_"), strings.HasPrefix(name, "CLANG_"), strings.HasPrefix(name, "LLVM_"),
			name == "RC_DEBUG_OPTIONS", name == "MACOSX_DEPLOYMENT_TARGET", name == "SDKROOT":
			return fmt.Errorf("Clang environment override %s", name)
		}
	}
	return nil
}

// Admit known code generation and diagnostic controls. Several other -f
// options write extra files or read optional inputs even during a scan.
var clangFlag = regexp.MustCompile(`^-f(?:no-)?(?:` +
	`[pP][iI][cCeE]|integrated-as|omit-frame-pointer|common|builtin(?:-[\w-]+)?|exceptions|rtti|` +
	`(?:asynchronous-)?unwind-tables|strict-aliasing|strict-overflow|wrapv|signed-char|unsigned-char|` +
	`short-wchar|short-enums|(?:data|function)-sections|stack-protector(?:-all|-strong)?|stack-clash-protection|` +
	`visibility(?:-inlines-hidden|=(?:default|hidden|protected|internal))|color-diagnostics|diagnostics-color(?:=(?:auto|always|never))?|` +
	`diagnostics-show-option|diagnostics-absolute-paths|fast-math|math-errno|finite-math-only|fp-contract=(?:on|off|fast)|` +
	`rounding-math|freestanding|hosted|ms-extensions|gnu89-inline|char8_t|aligned-new|threadsafe-statics|elide-constructors|` +
	`delete-null-pointer-checks|optimize-sibling-calls|stack-check|addrsig|plt|lto(?:=thin|=full)?|` +
	`cf-protection(?:=none|=branch|=return|=full)?|trivial-auto-var-init=(?:zero|pattern|uninitialized)|` +
	`merge-all-constants|debug-info-for-profiling|standalone-debug|blocks|openmp(?:-simd)?|unroll-loops|` +
	`vectorize|slp-vectorize|jump-tables|zero-initialized-in-bss|stack-size-section|` +
	`(?:align-loops|align-functions|strict-flex-arrays|macro-backtrace-limit|error-limit|constexpr-steps|constexpr-depth|template-depth)=[0-9]+)$`)

func (p Invocation) checkClang(args []string) error {
	if p.Native || p.narrow || p.armAssembler ||
		p.code16 && (p.Language != "assembler-with-cpp" || p.target != "x86_64-linux-gnu") {
		return errors.New("unverified Clang CPU or target")
	}
	for _, arg := range args {
		if strings.HasPrefix(arg, "-f") && !prefixMap.MatchString(arg) && !clangFlag.MatchString(arg) ||
			arg == "-fno-integrated-as" || strings.HasPrefix(arg, "-mllvm") || strings.HasPrefix(arg, "-gen-") ||
			strings.HasPrefix(arg, "-gcc-") || strings.HasPrefix(arg, "-gsplit-dwarf=") ||
			strings.HasPrefix(arg, "-object-") || strings.HasPrefix(arg, "-offload") ||
			strings.HasPrefix(arg, "@") || strings.ContainsAny(arg, "\r\n") ||
			arg == "-" || arg == "-o-" || arg == "-MF-" || strings.HasSuffix(arg, ",-") {
			return fmt.Errorf("unverified Clang option %.80s", strings.SplitN(arg, "=", 2)[0])
		}
	}
	return nil
}

var asmTemporary = regexp.MustCompile(`"-o" ("[^"\n]+-[0-9a-f]{6}\.s") "-x" "assembler-with-cpp"`)
var driverTriple = regexp.MustCompile(`"-cc1" "-triple" "([^"]+)"`)

func (p Invocation) clangDryRun(cmd *exec.Cmd) (string, error) {
	cmd.Args = append(slices.Clone(cmd.Args), "-###")
	data, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("Clang driver discovery failed: %w: %.240s", err, data)
	}
	return p.driverDigest(string(data))
}

func (p Invocation) verifyClang(cmd *exec.Cmd, env *os.File, want string) error {
	digest, err := p.clangDryRun(cmd)
	if err != nil {
		return err
	}
	if digest != want {
		return errors.New("worker Clang driver plan differs from client")
	}
	// Bubblewrap consumed the environment descriptor during the dry run.
	_, err = env.Seek(0, 0)
	return err
}

func (p Invocation) driverDigest(log string) (string, error) {
	target := "x86_64"
	if p.target != "" {
		target, _, _ = strings.Cut(p.target, "-")
	}
	triple := driverTriple.FindStringSubmatch(log)
	valid := triple != nil && clangTarget.MatchString(triple[1]) && strings.HasPrefix(triple[1], target+"-")
	if p.code16 {
		valid = triple != nil && triple[1] == "i386-unknown-linux-code16"
	}
	if !valid ||
		strings.Contains(log, "Configuration file:") || strings.Contains(log, " error:") || strings.Contains(log, `"-include-pch"`) {
		return "", errors.New("unverified Clang configuration or frontend")
	}
	if p.Language == "assembler-with-cpp" {
		match := asmTemporary.FindStringSubmatch(log)
		if match == nil || strings.Count(log, match[1]) != 2 || !strings.Contains(log, `"-cc1as" "-triple" "`+triple[1]+`"`) {
			return "", errors.New("unverified Clang assembler")
		}
		log = strings.ReplaceAll(log, match[1], `"<assembly>"`)
	} else if !strings.Contains(log, `"-emit-obj"`) && !strings.Contains(log, `"-emit-llvm-bc"`) {
		return "", errors.New("Clang requires an integrated object compile")
	}
	return store.Sum([]byte(log)), nil
}

func (p Invocation) clangPlan(ctx context.Context, exe string, a Action) (string, error) {
	run := func(args []string) (string, error) {
		cmd := compilerCommand(ctx, exe, args...)
		cmd.Dir = a.Dir
		cmd.Env = append(cmd.Env, a.Env...)
		if p.home != "" {
			cmd.Env = append(cmd.Env, p.home)
		}
		return p.clangDryRun(cmd)
	}
	digest, err := run(a.Args)
	if err == nil && p.raw != nil && !slices.Equal(a.Args, p.raw) {
		if original, err := run(p.raw); err != nil || original != digest {
			return "", errors.New("Clang response arguments changed during expansion")
		}
	}
	return digest, err
}
