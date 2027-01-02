package traditional

import (
	"bytes"
	_ "embed"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gust/internal/store"
)

// CMake omits ASM from its compiler launcher property. Use a project
// include only for an unambiguous, new native build with direct workers.
type cmakeASM struct {
	name, build string
	skip        bool
}

var asmProject = regexp.MustCompile(`(?im)^[ \t]*project\s*\(\s*([a-z_][a-z0-9_.+-]*)\s+([^()#$"]*)\)`)
var asmChoice = regexp.MustCompile(`(?i)ASM_COMPILER_LAUNCHER|CMAKE_ASM_COMPILE_OBJECT|RULE_LAUNCH_COMPILE|CMAKE_USER_MAKE_RULES_OVERRIDE|CMAKE_TOOLCHAIN_FILE|CMAKE_PROJECT_\S*INCLUDE`)

func (a *cmakeASM) observe(text string) {
	a.skip = a.skip || asmChoice.MatchString(text)
}

var includeCall = regexp.MustCompile(`(?im)^[ \t]*include\s*\(`)

func (a *cmakeASM) project(root *os.Root, text string) {
	m := asmProject.FindStringSubmatchIndex(text)
	if m == nil || !slices.Contains(strings.Fields(text[m[4]:m[5]]), "ASM") {
		return
	}
	a.name = strings.Clone(text[m[2]:m[3]])
	// -D wins over set(... CACHE ...) in pre-project hooks. Require a
	// complete bounded scan here without changing C/C++ launcher selection.
	remaining := int64(1<<20) - int64(len(text))
	seen := map[string]bool{"CMakeLists.txt": true}
	var inspect func(string, string) bool
	inspect = func(path, body string) bool {
		includes := localInclude.FindAllStringSubmatch(body, cmakeFileLimit+1)
		if len(includes) > cmakeFileLimit || len(includeCall.FindAllStringIndex(body, cmakeFileLimit+1)) != len(includes) {
			return false
		}
		for _, inc := range includes {
			raw := inc[1] + inc[2]
			_, suffix, _ := strings.Cut(raw, "/")
			name := localCMakePath(path, strings.TrimPrefix(raw, "${CMAKE_SOURCE_DIR}/"))
			// Check the uncleaned suffix too. A later .. can hide a variable.
			if name == "" || strings.ContainsAny(suffix, "$;\\") {
				return false
			}
			if seen[name] {
				continue
			}
			if len(seen) == cmakeFileLimit {
				return false
			}
			seen[name] = true
			data, ok := readCMakeFile(root, name, &remaining, false)
			if !ok || asmChoice.MatchString(data) || !inspect(name, data) {
				return false
			}
		}
		return true
	}
	a.skip = !inspect("CMakeLists.txt", text[:m[0]])
}

//go:embed cmake_asm.cmake
var asmModule []byte

func (a cmakeASM) configure(cmd *exec.Cmd, generator, launcher string, opts Options) {
	if a.skip || a.name == "" || a.build == "" || (generator != "" && generator != "Ninja" && generator != "Unix Makefiles") ||
		filepath.Base(launcher) != "gust-cc" || strings.ContainsAny(launcher, "\\\"$`#<>") {
		return
	}
	if !filepath.IsAbs(a.build) {
		a.build = filepath.Join(cmd.Dir, a.build)
	}
	if _, err := os.Lstat(filepath.Join(a.build, "CMakeCache.txt")); !os.IsNotExist(err) {
		return
	}
	path := filepath.Join(filepath.Dir(launcher), "asm-"+store.Sum(asmModule)+".cmake")
	info, err := os.Lstat(path)
	var data []byte
	if err == nil && info.Mode().IsRegular() && info.Size() == int64(len(asmModule)) {
		data, _ = os.ReadFile(path)
	}
	if !bytes.Equal(data, asmModule) {
		if err := store.Atomic(path, 0600, func(w io.Writer) error { _, err := w.Write(asmModule); return err }); err != nil {
			opts.trace("cmake", "cannot stage ASM rule: "+err.Error())
			return
		}
	}
	key := "CMAKE_PROJECT_" + a.name + "_INCLUDE"
	cmd.Args = append(cmd.Args, "-D"+key+":FILEPATH="+path)
	opts.trace("cmake", "checking native ASM compile rule")
}
