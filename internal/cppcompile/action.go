// Package cppcompile plans GCC and Clang compiles with their original inputs.
package cppcompile

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gust/internal/store"
)

// v3 could reuse a text-only object for a precompiled header, or vice versa.
const Version = "gcc-v4"

// absolute accepts a clean absolute path outside the sandbox's own mounts.
func absolute(path string) bool {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" || strings.ContainsAny(path, "\\\x00\r\n") {
		return false
	}
	for _, reserved := range []string{"/dev", "/proc", "/sys", "/run", "/gust-toolchain", "/gust-runtime"} {
		if within(path, reserved) {
			return false
		}
	}
	return true
}

func within(path, dir string) bool {
	return dir != "" && (path == dir || strings.HasPrefix(path, dir+"/"))
}

// privateInput reports credential-like path components that must not leave the client.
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

func resolve(dir, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(dir, path)
}

type Invocation struct {
	Source, Language string
	Object, Dep, Dwo string
	// Extra lists declared inputs that dependency output omits.
	Extra []string
	// Native says that an option asks for the client's own CPU.
	Native       bool
	narrow       bool
	armAssembler bool
	scan         []string
	target       string
	code16       bool
	home         string
	noColor      bool
	raw          []string
}

func (p Invocation) checkTarget(b Bundle, args []string) error {
	if b.FilC {
		return p.checkFilC(args)
	}
	if b.Clang {
		return p.checkClang(args)
	}
	if p.target != "" {
		return errors.New("explicit target requires Clang")
	}
	if p.Native && b.cross() {
		return errors.New("native CPU options are unsupported for cross GCC workers")
	}
	if p.armAssembler && b.crossTarget() != "aarch64-linux-gnu" {
		return errors.New("versioned ARM assembler option requires AArch64 GCC")
	}
	return nil
}

// Flags reading optional files or writing undeclared outputs; the sandbox
// rejects all other undeclared reads/writes and falls back locally.
var undeclared = []string{
	"-fprofile", "-fbranch-probabilities", "-fauto-profile", "-ftest-coverage", "-fcondition-coverage",
	"-fpath-coverage", "-fplugin", "-fdump", "-fopt-info", "-fsave-optimization-record", "-fcallgraph-info",
	"-fstack-usage", "-fcompare-debug", "-fdeps-file", "-fpch-preprocess", "-fsyntax-only", "-freport-bug",
	"-fwpa", "-fltrans", "-fresolution", "-fada-spec", "-fworking-directory", "-fdiagnostics-format",
	"-fdiagnostics-add-output", "-fdiagnostics-set-output", "-fmodule-header", "-fpreprocessed",
}

var plainFlag = regexp.MustCompile(`^-f[A-Za-z0-9][A-Za-z0-9+-]*(=[^/]*)?$`)
var prefixMap = regexp.MustCompile(`^-f(file|debug|macro|profile|canon)-prefix-map=`)
var machine = regexp.MustCompile(`^-m[A-Za-z0-9.,=_+-]+$`)
var assembler = regexp.MustCompile(`^-Wa(,(--noexecstack|--fatal-warnings|--no-warn|--compress-debug-sections[a-z=-]*|-mbranches-within-32B-boundaries|-mrelax-relocations=(yes|no)|-march=armv[0-9]+\.[0-9]+-a|-m[a-z0-9=+-]+|-g[a-z0-9-]*|--gdwarf-[2-5]))+$`)

var plain = map[string]bool{
	"-ansi": true, "-pedantic": true, "-pedantic-errors": true, "-w": true, "-pipe": true, "-pthread": true, "-p": true,
	"-pg": true, "-undef": true, "-nostdinc": true, "-nostdinc++": true, "-trigraphs": true, "-nostdlib": true,
	"-static": true, "-shared": true, "-s": true, "-rdynamic": true, "-pie": true, "-no-pie": true, "-static-pie": true,
	"-static-libgcc": true, "-static-libstdc++": true, "-nodefaultlibs": true, "-nostartfiles": true, "-traditional-cpp": true,
	"-Winvalid-pch": true,
}

// Options with a separate or joined value that names a search location.
var searches = []string{"-isystem", "-iquote", "-idirafter", "-iprefix", "-iwithprefixbefore", "-iwithprefix", "-isysroot", "-imultilib"}

var languages = map[string]string{
	".c": "c", ".cc": "c++", ".cp": "c++", ".cxx": "c++", ".cpp": "c++", ".CPP": "c++", ".c++": "c++", ".C": "c++",
	".S": "assembler-with-cpp", ".sx": "assembler-with-cpp",
}

// Parse validates a single-source compile command on both client and worker.
func Parse(dir string, args []string) (Invocation, error) {
	var p Invocation
	if !absolute(dir) {
		return p, errors.New("unsupported compiler working directory")
	}
	var compile, dep, split bool
	var output, depFile, language, source string
	keep := func(items ...string) { p.scan = append(p.scan, items...) }
	for i := 0; i < len(args); i++ {
		arg := args[i]
		value := func() (string, error) {
			i++
			if i == len(args) || args[i] == "" {
				return "", fmt.Errorf("missing argument to %s", arg)
			}
			return args[i], nil
		}
		var v string
		var err error
		switch {
		case arg == "-c":
			compile = true
		case arg == "-w":
			// Private clock probes must see warnings. Leave argv untouched.
		case arg == "-target", strings.HasPrefix(arg, "--target="):
			previous := p.target
			if arg == "-target" {
				p.target, err = value()
				keep(arg, p.target)
			} else {
				p.target = strings.TrimPrefix(arg, "--target=")
				keep(arg)
			}
			if previous != "" && previous != p.target {
				return p, errors.New("conflicting Clang targets")
			}
			if !clangTarget.MatchString(p.target) {
				return p, errors.New("unsupported Clang target")
			}
		case arg == "-MD", arg == "-MMD":
			dep = true
		case arg == "-MP":
		case arg == "-MT", arg == "-MQ":
			_, err = value()
		case arg == "-MF":
			depFile, err = value()
		case strings.HasPrefix(arg, "-MF"), strings.HasPrefix(arg, "-MT"), strings.HasPrefix(arg, "-MQ"):
			if arg[2] == 'F' {
				depFile = arg[3:]
			}
		case arg == "-o":
			output, err = value()
		case strings.HasPrefix(arg, "-o"):
			output = arg[2:]
		case arg == "-x":
			if language, err = value(); err == nil {
				keep(arg, language)
			}
		case strings.HasPrefix(arg, "-x"):
			language = arg[2:]
			keep(arg)
		case arg == "-I", arg == "-D", arg == "-U", arg == "-include", arg == "-imacros", arg == "--param",
			arg == "--sysroot", slices.Contains(searches, arg):
			if v, err = value(); err == nil {
				keep(arg, v)
			}
		case arg == "-L", arg == "-l", arg == "-Xlinker", arg == "-z", arg == "-u":
			_, err = value()
		case strings.HasPrefix(arg, "-L"), strings.HasPrefix(arg, "-l"), strings.HasPrefix(arg, "-Wl,"):
		case arg == "-gsplit-dwarf", arg == "-gsplit-dwarf=split":
			split = true
			keep(arg)
		case strings.HasPrefix(arg, "-Wp,"):
			parts := strings.Split(arg[4:], ",")
			for j := 0; j < len(parts); j++ {
				switch part := parts[j]; {
				case (part == "-MD" || part == "-MMD") && j+1 < len(parts):
					dep, depFile = true, parts[j+1]
					j++
				case part == "-MP":
				case strings.HasPrefix(part, "-D") && len(part) > 2, strings.HasPrefix(part, "-U") && len(part) > 2:
					keep("-Wp," + part)
				default:
					return p, fmt.Errorf("unverified preprocessor option %.80s", part)
				}
			}
		case strings.HasPrefix(arg, "-Wa,"):
			if !assembler.MatchString(arg) || strings.Contains(arg, "=native") {
				return p, fmt.Errorf("unverified assembler option %.80s", arg)
			}
			// Only the versioned ARM -march form admits a dot in this list.
			p.armAssembler = p.armAssembler || strings.Contains(arg, ".")
			keep(arg)
		case strings.HasPrefix(arg, "-fmodule-mapper="):
			mapper := arg[len("-fmodule-mapper="):]
			if mapper == "" || strings.ContainsAny(mapper, "|<>:@ ") {
				return p, errors.New("C++ module mapper is not a file")
			}
			p.Extra = append(p.Extra, resolve(dir, mapper))
			keep(arg)
		case strings.HasPrefix(arg, "-fdeps-format="), strings.HasPrefix(arg, "-fdeps-target="):
			// CMake passes the dependency format on compile steps as well.
		case prefixMap.MatchString(arg):
			keep(arg)
		case strings.HasPrefix(arg, "-f"):
			for _, prefix := range undeclared {
				if strings.HasPrefix(arg, prefix) {
					return p, fmt.Errorf("option %.80s has undeclared inputs or outputs", strings.SplitN(arg, "=", 2)[0])
				}
			}
			if !plainFlag.MatchString(arg) {
				return p, fmt.Errorf("unverified compiler option %.80s", arg)
			}
			keep(arg)
		case strings.HasPrefix(arg, "-m"):
			p.code16 = p.code16 || arg == "-m16"
			if arg == "-m32" || arg == "-mx32" {
				p.narrow = true
			}
			if strings.Contains(arg, "=native") {
				if arg != "-march=native" && arg != "-mtune=native" {
					return p, fmt.Errorf("unverified machine option %.80s", arg)
				}
				p.Native = true
			}
			if !machine.MatchString(arg) {
				return p, fmt.Errorf("unverified machine option %.80s", arg)
			}
			keep(arg)
		// Match optimization flags exactly. A prefix check would also admit -ObjC.
		case plain[arg], arg == "-O" || arg == "-O0" || arg == "-O1" || arg == "-O2" || arg == "-O3" || arg == "-Os" || arg == "-Og" || arg == "-Ofast" || arg == "-Oz",
			strings.HasPrefix(arg, "-W"), strings.HasPrefix(arg, "-std="),
			strings.HasPrefix(arg, "--std="), strings.HasPrefix(arg, "--param="), strings.HasPrefix(arg, "--sysroot="),
			strings.HasPrefix(arg, "-I"), strings.HasPrefix(arg, "-D"), strings.HasPrefix(arg, "-U"),
			strings.HasPrefix(arg, "-g") && !strings.ContainsAny(arg, "/"),
			slices.ContainsFunc(searches, func(s string) bool { return strings.HasPrefix(arg, s) }):
			keep(arg)
		case strings.HasPrefix(arg, "@"):
			return p, errors.New("response file is not expanded")
		case arg == "-E", arg == "-S", arg == "-M", arg == "-MM", arg == "-":
			return p, errors.New("not an object compilation")
		case strings.HasPrefix(arg, "-"):
			return p, fmt.Errorf("unverified compiler option %.80s", strings.SplitN(arg, "=", 2)[0])
		case source != "":
			return p, errors.New("multiple inputs or local link")
		default:
			source = arg
			switch language {
			case "", "none":
				p.Language = languages[filepath.Ext(arg)]
			case "c", "c++", "assembler-with-cpp":
				p.Language = language
			}
			keep(arg)
		}
		if err != nil {
			return p, err
		}
	}
	switch {
	case source == "":
		return p, errors.New("compiler query")
	case !compile:
		return p, errors.New("link or compiler probe")
	case strings.HasSuffix(language, "-header"), slices.Contains([]string{".h", ".hh", ".hpp", ".hxx", ".H"}, filepath.Ext(source)) && language == "":
		p.Source = resolve(dir, source)
		return p, errors.New("precompiled header creation is local")
	case p.Native && p.narrow:
		return p, errors.New("native CPU option for a 32-bit target")
	case p.Language == "":
		p.Source = resolve(dir, source)
		return p, errors.New("unsupported source language")
	}
	p.Source = resolve(dir, source)
	if output == "" {
		output = strings.TrimSuffix(filepath.Base(source), filepath.Ext(source)) + ".o"
	}
	p.Object = resolve(dir, output)
	stem := strings.TrimSuffix(p.Object, filepath.Ext(p.Object))
	if depFile != "" && !dep {
		return p, errors.New("dependency file without dependency output")
	}
	if dep {
		p.Dep = stem + ".d"
		if depFile != "" {
			p.Dep = resolve(dir, depFile)
		}
	}
	if split {
		p.Dwo = stem + ".dwo"
	}
	seen := map[string]bool{p.Source: true}
	for _, path := range p.outputs() {
		if !absolute(path) || seen[path] {
			return p, errors.New("unverified compiler output path")
		}
		seen[path] = true
	}
	if !absolute(p.Source) {
		return p, errors.New("unverified source path")
	}
	return p, nil
}

func (p Invocation) outputs() []string {
	out := []string{p.Object}
	for _, path := range []string{p.Dep, p.Dwo} {
		if path != "" {
			out = append(out, path)
		}
	}
	return out
}

// Link is a symbolic link that a search or input path crosses.
type Link struct{ Path, Target string }

type Action struct {
	Dir, ToolID string
	Args        []string
	// Env holds the compiler settings that can change the object or messages.
	Env   []string
	Dirs  []string
	Links []Link `json:",omitempty"`
	Files []store.File
	// Native replaces CPU detection on the worker.
	Native *Native `json:",omitempty"`
	// ClangPlan verifies the driver's target, search paths and frontend flags.
	ClangPlan string `json:",omitempty"`
	// Columns is the width of the terminal for messages, or 0 for a pipe.
	Columns int `json:",omitempty"`
}

func (a Action) Key() string {
	b, _ := json.Marshal(a)
	if a.ClangPlan != "" {
		return store.Sum(append([]byte("gust-cpp-clang-v2\x00"), b...))
	}
	return store.Sum(append([]byte("gust-cpp-"+Version+"\x00"), b...))
}

func (a Action) Validate(b Bundle) (Invocation, error) {
	p, err := Parse(a.Dir, a.Args)
	if err != nil {
		return p, err
	}
	if a.ToolID != b.Key() || store.Validate(a.Files) != nil || len(a.Dirs) > store.MaxFiles || len(a.Links) > store.MaxFiles {
		return p, errors.New("invalid GCC action manifest")
	}
	if err := p.checkTarget(b, a.Args); err != nil {
		return p, err
	}
	if b.Clang && !store.ValidHash(a.ClangPlan) || !b.Clang && a.ClangPlan != "" {
		return p, errors.New("invalid Clang driver digest")
	}
	if p.Native != (a.Native != nil) || a.Native != nil && !a.Native.valid() {
		return p, errors.New("invalid native CPU options")
	}
	for _, kv := range a.Env {
		if b.Clang && kv == "NO_COLOR=1" {
			continue
		}
		if name, _, ok := strings.Cut(kv, "="); !ok || !forwarded[name] || strings.ContainsRune(kv, 0) {
			return p, errors.New("invalid GCC action environment")
		}
	}
	if a.Columns < 0 || a.Columns > 1<<16-1 {
		return p, errors.New("invalid terminal width")
	}
	for _, dir := range a.Dirs {
		if !absolute(dir) {
			return p, errors.New("invalid GCC action directory")
		}
	}
	for _, l := range a.Links {
		if !absolute(l.Path) || l.Target == "" || strings.ContainsAny(l.Target, "\x00\r\n") {
			return p, errors.New("invalid GCC action link")
		}
	}
	outputs := p.outputs()
	for _, f := range a.Files {
		path := "/" + f.Path
		if !absolute(path) || f.Exec || slices.Contains(outputs, path) || privateInput(path) {
			return p, errors.New("invalid GCC input path")
		}
	}
	return p, nil
}

// Reply holds a successful compiler's messages.
type Reply struct{ Stdout, Stderr []byte }

func (p Invocation) CheckResult(r store.Result) (Reply, error) {
	var reply Reply
	want := p.outputs()
	if json.Unmarshal(r.Reply, &reply) != nil || len(want) != len(r.Files) || store.Validate(r.Files) != nil {
		return reply, errors.New("invalid GCC outputs")
	}
	for _, f := range r.Files {
		if !slices.Contains(want, "/"+f.Path) || f.Size == 0 || f.Exec {
			return reply, errors.New("unexpected GCC output")
		}
	}
	return reply, nil
}

// Collect stores the outputs of a compilation that ran on the client.
func (p Invocation) Collect(s *store.Store, reply Reply) (store.Result, error) {
	var result store.Result
	for _, path := range p.outputs() {
		f, err := store.Describe(path, strings.TrimPrefix(path, "/"))
		if err != nil {
			return result, err
		}
		f.Exec = false
		if err := s.Import(f, path); err != nil {
			return result, err
		}
		result.Files = append(result.Files, f)
	}
	var err error
	if result.Reply, err = json.Marshal(reply); err != nil {
		return result, err
	}
	_, err = p.CheckResult(result)
	return result, err
}
