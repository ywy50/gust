package traditional

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"gust/internal/linker"
)

const cmakeC = "CMAKE_C_COMPILER_LAUNCHER"
const cmakeCXX = "CMAKE_CXX_COMPILER_LAUNCHER"
const cmakeLinkC = "CMAKE_C_LINKER_LAUNCHER"
const cmakeLinkCXX = "CMAKE_CXX_LINKER_LAUNCHER"

func launcherKeys() []string {
	keys := []string{cmakeC, cmakeCXX}
	if linker.Enabled() {
		keys = append(keys, cmakeLinkC, cmakeLinkCXX)
	}
	return keys
}

// CMake 3.17+ persists compiler-launcher defaults at configure time; leave --build
// untouched so existing trees work both inside and outside Gust.
func configureCMake(cmd *exec.Cmd, args []string, launcher string, opts Options) {
	if opts.NoCache {
		return
	}
	// Reject ";" (splits launcher list) and "$<" (generator expression); spaces are safe.
	if !filepath.IsAbs(launcher) || strings.ContainsAny(launcher, ";\r\n") || strings.Contains(launcher, "$<") {
		opts.trace("cmake", "no stable compiler launcher")
		return
	}
	if st, err := os.Stat(launcher); err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0111 == 0 {
		opts.trace("cmake", "compiler launcher unavailable")
		return
	}

	env := cmd.Environ()
	var generator, source string
	asm := cmakeASM{skip: opts.CPPLauncher == ""}
	skip := map[string]bool{}
	for _, entry := range env {
		key, value, _ := strings.Cut(entry, "=")
		asm.observe(key)
		switch key {
		case cmakeC, cmakeCXX, cmakeLinkC, cmakeLinkCXX:
			skip[key] = true // Even an empty value is explicit.
		case "CMAKE_GENERATOR":
			generator = value
		}
	}

	for i := 0; i < len(args); i++ {
		arg := args[i]
		name, _, _ := strings.Cut(arg, "=")
		switch name {
		case "--build":
			opts.trace("cmake", "using the configured build tree")
			return
		case "--install", "--workflow", "--open", "--find-package", "--system-information",
			"--list-presets", "--print-config-dir", "--project-file", "-E", "-N", "-h", "-H",
			"-help", "-usage", "/?", "--version", "-version", "/V", "/version", "--":
			return
		}
		switch {
		case strings.HasPrefix(arg, "--help"), strings.HasPrefix(arg, "-P"), strings.HasPrefix(arg, "-U"):
			return
		case strings.HasPrefix(arg, "-D"), strings.HasPrefix(arg, "-G"), strings.HasPrefix(arg, "-S"), strings.HasPrefix(arg, "-B"):
			value := arg[2:]
			if value == "" {
				i++
				if i == len(args) {
					return
				}
				value = args[i]
			}
			switch arg[:2] {
			case "-D":
				key, _, _ := strings.Cut(value, "=")
				key, _, _ = strings.Cut(key, ":")
				asm.observe(key)
				skip[key] = true
			case "-B":
				asm.build = value
			case "-G":
				generator = value
			case "-S":
				source = value
			}
		case strings.HasPrefix(arg, "-C"), name == "--toolchain", name == "--preset", name == "--presets-file":
			asm.skip = true
			if arg == "-C" || arg == "--toolchain" || arg == "--preset" || arg == "--presets-file" {
				i++
			}
		case arg == "-A" || arg == "-T" || arg == "--install-prefix" || arg == "-LR":
			i++ // A parameter to a configure option, never a source directory.
		case !strings.HasPrefix(arg, "-") && source == "":
			source = arg
		}
	}
	if generator != "" && !strings.Contains(generator, "Ninja") && !strings.Contains(generator, "Makefiles") {
		opts.trace("cmake", "generator without compiler launchers")
		return
	}
	if !filepath.IsAbs(source) {
		source = filepath.Join(cmd.Dir, source)
	}
	project := map[string]bool{}
	scanned := cmakeProjectChoices(source, project, &asm)
	if scanned || opts.CPPLauncher == "" {
		for key := range project {
			skip[key] = true
		}
	}
	if scanned && opts.CPPLauncher != "" {
		asm.configure(cmd, generator, launcher, opts)
	}

	// Env defaults let CMake presets, cache entries, and target properties take precedence (unlike -D).
	for _, key := range launcherKeys() {
		if skip[key] {
			continue
		}
		env = append(env, key+"="+launcher)
		opts.trace("cmake", key+" default")
	}
	cmd.Env = env
}

var localInclude = regexp.MustCompile(`(?im)^[ \t]*include\s*\(\s*(?:"([^"\r\n]+\.cmake)"|([^\s()"]+\.cmake)(?:\s|\)))`)

const cmakeFileLimit = 64

func readCMakeFile(root *os.Root, path string, remaining *int64, allowMissing bool) (string, bool) {
	st, err := root.Stat(path)
	if allowMissing && os.IsNotExist(err) { // Includes may be OPTIONAL.
		return "", true
	}
	if err == nil && st.Mode().IsRegular() && st.Size() <= *remaining {
		if f, err := root.Open(path); err == nil {
			defer f.Close()
			data, err := io.ReadAll(io.LimitReader(f, *remaining+1))
			*remaining -= int64(len(data))
			return string(data), err == nil && *remaining >= 0
		}
	}
	return "", false
}

func localCMakePath(path, name string) string {
	if rel, ok := strings.CutPrefix(name, "${CMAKE_CURRENT_LIST_DIR}/"); ok {
		name = filepath.Join(filepath.Dir(path), rel)
	}
	name = strings.TrimPrefix(name, "${CMAKE_CURRENT_SOURCE_DIR}/")
	if strings.ContainsAny(name, "$;\\") || !filepath.IsLocal(name) {
		return ""
	}
	return filepath.Clean(name)
}

// Scan bounded literal local files for set(... CACHE ...) launcher defaults that
// project() would shadow; skip plain set() (overrides anyway) and return false on
// ambiguity, unreadable files, or limit overflow.
func cmakeProjectChoices(source string, skip map[string]bool, asm *cmakeASM) bool {
	root, err := os.OpenRoot(filepath.Clean(source))
	if os.IsNotExist(err) {
		return true
	}
	if err == nil {
		defer root.Close()
		if scanCMakeFiles(root, skip, asm) {
			return true
		}
	}
	skip[cmakeC], skip[cmakeCXX] = true, true
	skip[cmakeLinkC], skip[cmakeLinkCXX] = true, true
	return false
}

var cachedLauncher = regexp.MustCompile(`(?i)\bset\s*\(\s*CMAKE_([^\s()]+)_(COMPILER|LINKER)_LAUNCHER\s[^)]*\bCACHE\b`)

func scanCMakeFiles(root *os.Root, skip map[string]bool, asm *cmakeASM) bool {
	remaining := int64(1 << 20)
	queue := []string{"CMakeLists.txt"}
	seen := map[string]bool{"CMakeLists.txt": true}
	for len(queue) > 0 {
		path := queue[0]
		queue = queue[1:]
		text, ok := readCMakeFile(root, path, &remaining, true)
		if !ok {
			return false
		}
		asm.observe(text)
		if path == "CMakeLists.txt" && !asm.skip {
			asm.project(root, text)
		}
		for _, m := range cachedLauncher.FindAllStringSubmatch(text, -1) {
			switch m[1] {
			case "C", "CXX":
				skip["CMAKE_"+m[1]+"_"+m[2]+"_LAUNCHER"] = true
			default:
				if strings.Contains(m[1], "$") {
					skip[cmakeC], skip[cmakeCXX] = true, true
					skip[cmakeLinkC], skip[cmakeLinkCXX] = true, true
				}
			}
		}
		includes := localInclude.FindAllStringSubmatch(text, cmakeFileLimit+1)
		if len(includes) > cmakeFileLimit {
			return false
		}
		for _, m := range includes {
			name := localCMakePath(path, m[1]+m[2])
			if name == "" {
				continue
			}
			if !seen[name] {
				if len(seen) == cmakeFileLimit {
					return false
				}
				seen[name] = true
				queue = append(queue, name)
			}
		}
	}
	return true
}
