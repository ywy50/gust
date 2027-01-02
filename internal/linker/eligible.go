package linker

import (
	"debug/elf"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"gust/internal/compiler"
)

// Only accept options whose argument boundaries we know. In particular an
// unrecognized option may consume the added flag, read stdin or select an ABI.
var simpleOption = regexp.MustCompile(`^-(O([0-3sgz]|fast)?|g([0-3]|gdb[0-3]?|dwarf-[2-5])?|std=.+|[DUIlL].+|W(no-)?[a-zA-Z0-9_-]+|f(PIC|pic|PIE|pie|no-pie|no-PIE|no-omit-frame-pointer|function-sections|data-sections|visibility=[a-z]+|[a-z]+-prefix-map=.+)|pthread|shared|pie|no-pie|rdynamic|s|pipe|w|pedantic|ansi)$`)

var sharedName = regexp.MustCompile(`\.so(\.[0-9]+)*$`)

const archiveOrder = "preserve archive order"

type namedLibrary struct {
	name  string
	index int
	whole bool
}

func eligible(args []string) string {
	args, err := compiler.Expand(".", args)
	if err != nil {
		return "unsupported response file"
	}
	var input, whole bool
	var dirs []string
	var libs []namedLibrary
	firstArchive, lastInput := len(args), -1
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "-o", "-I", "-L", "-l", "-D", "-U", "-isystem":
			i++
			if i >= len(args) || args[i] == "" || strings.HasPrefix(args[i], "-") {
				return "ambiguous option value"
			}
			arg += args[i]
		case "-c", "-E", "-S", "-M", "-MM", "-fsyntax-only":
			return "compile only"
		default:
			switch {
			case strings.HasPrefix(arg, "-Wl,"):
				if strings.Contains(arg, ",--dependency-file") {
					return "preserve linker dependency file"
				}
				if !linkOptions(arg[4:], &whole) {
					return "unsupported linker options"
				}
			case strings.HasPrefix(arg, "-fuse-ld"), strings.HasPrefix(arg, "--ld-path"), strings.HasPrefix(arg, "-B"):
				return "explicit linker selection"
			case simpleOption.MatchString(arg):
			case strings.HasPrefix(arg, "-"), strings.HasPrefix(arg, "@"):
				return "unsupported driver options"
			default:
				if !linkInput(arg) {
					return "unsupported link input"
				}
				input = true
				lastInput = i
				if !whole && filepath.Ext(arg) == ".a" {
					firstArchive = min(firstArchive, i)
				}
			}
		}
		if dir, ok := strings.CutPrefix(arg, "-L"); ok {
			dirs = append(dirs, dir)
		} else if lib, ok := strings.CutPrefix(arg, "-l"); ok {
			lastInput = i
			libs = append(libs, namedLibrary{lib, i, whole})
		}
	}
	if !input {
		return "no link inputs"
	}
	// LLD may resolve a later reference from an earlier archive even
	// when GNU ld would choose another definition or fail the link.
	if firstArchive < lastInput || whole {
		return archiveOrder
	}
	return projectLibraries(dirs, libs, lastInput)
}

func projectLibraries(dirs []string, libs []namedLibrary, lastInput int) string {
	search := append(dirs, filepath.SplitList(os.Getenv("LIBRARY_PATH"))...)
	for _, lib := range libs {
		names := []string{"lib" + lib.name + ".so", "lib" + lib.name + ".a"}
		if exact, ok := strings.CutPrefix(lib.name, ":"); ok {
			names = []string{exact}
		}
		var resolved string
		for i, dir := range search {
			if dir == "" {
				dir = "."
			}
			if strings.HasPrefix(dir, "=") || strings.HasPrefix(dir, "$SYSROOT") {
				return "unsupported project library"
			}
			for _, name := range names {
				// Preserve symlink/.. traversal in the driver's search path.
				path := dir + "/" + name
				if _, err := os.Stat(path); os.IsNotExist(err) {
					continue
				}
				if !linkInput(path) {
					return "unsupported project library"
				}
				if i < len(dirs) && resolved == "" {
					resolved = path
				}
			}
		}
		// Only an explicit -L match establishes which file wins before
		// the driver's implicit search directories.
		if !lib.whole && lib.index < lastInput && !sharedName.MatchString(resolved) {
			return archiveOrder
		}
	}
	return ""
}

func linkOptions(value string, whole *bool) bool {
	words := strings.Split(value, ",")
	for i := 0; i < len(words); i++ {
		word := words[i]
		key, v, joined := strings.Cut(word, "=")
		switch key {
		case "-rpath", "--rpath", "-rpath-link", "-soname", "--soname", "--version-script", "-z":
			if !joined {
				i++
				if i == len(words) {
					return false
				}
				v = words[i]
			}
			if v == "" || strings.HasPrefix(v, "-") || strings.HasPrefix(v, "@") {
				return false
			}
		case "--whole-archive", "--no-whole-archive":
			if joined {
				return false
			}
			*whole = key == "--whole-archive"
		case "-v", "--as-needed", "--no-as-needed",
			"--start-group", "--end-group", "--gc-sections", "--no-undefined", "--build-id",
			"--enable-new-dtags", "--disable-new-dtags", "--export-dynamic", "--hash-style", "-Bsymbolic":
		default:
			return false
		}
	}
	return true
}

// Wild 0.11 weakens a strong undefined reference to a weak DSO definition.
// Check input positions only. A -soname or -o lib.so creates a DSO.
func wildRisk(args []string) string {
	expanded, err := compiler.Expand(".", args)
	if err != nil {
		return "unsupported response file"
	}
	objects := make(map[string]bool)
	for i := 0; i < len(expanded); i++ {
		arg := expanded[i]
		if arg == "-o" {
			i++
		} else if strings.HasPrefix(arg, "-l") || (!strings.HasPrefix(arg, "-") && sharedName.MatchString(arg)) || strings.Contains(arg, ",-l") {
			return "Wild cannot preserve external library bindings"
		} else if strings.HasSuffix(arg, ".o") && !strings.HasPrefix(arg, "-") {
			key := filepath.Clean(arg)
			if objects[key] {
				return "Wild merges repeated object paths"
			}
			objects[key] = true
		}
	}
	return ""
}

func gcSections(args []string) bool {
	expanded, _ := compiler.Expand(".", args)
	for _, arg := range expanded {
		if strings.Contains(arg, "--gc-sections") {
			return true
		}
	}
	return false
}

func linkInput(path string) bool {
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() {
		return false
	}
	switch filepath.Ext(path) {
	case ".c", ".C", ".cpp", ".cxx", ".cc", ".c++":
		return true
	case ".o", ".a":
	default:
		if !sharedName.MatchString(path) {
			return false
		}
	}
	// GNU ld accepts a text linker script as an object or shared library.
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	if filepath.Ext(path) == ".a" {
		return nativeArchive(f, st.Size())
	}
	if sharedName.MatchString(path) {
		return nativeInput(f, elf.ET_DYN)
	}
	return nativeInput(f, elf.ET_REL)
}

func nativeInput(r io.ReaderAt, want elf.Type) bool {
	f, err := elf.NewFile(r)
	if err != nil || f.Class != elf.ELFCLASS64 || f.Data != elf.ELFDATA2LSB || f.Machine != host || f.Type != want {
		return false
	}
	for _, s := range f.Sections {
		if strings.HasPrefix(s.Name, ".gnu.lto_") || strings.HasPrefix(s.Name, ".llvm.lto") || s.Name == ".llvmbc" {
			return false
		}
	}
	return true
}

// A plain ar member can contain fat LTO even without -flto at link time.
// Thin archives reference other paths and deliberately fail the magic check.
func nativeArchive(r io.ReaderAt, total int64) bool {
	var magic [8]byte
	if _, err := r.ReadAt(magic[:], 0); err != nil || string(magic[:]) != "!<arch>\n" {
		return false
	}
	offset := int64(len(magic))
	for offset < total {
		var header [60]byte
		if _, err := r.ReadAt(header[:], offset); err != nil || string(header[58:]) != "\x60\n" {
			return false
		}
		offset += int64(len(header))
		size, err := strconv.ParseInt(strings.TrimSpace(string(header[48:58])), 10, 64)
		if err != nil || size < 0 || size > total-offset {
			return false
		}
		switch strings.TrimSpace(string(header[:16])) {
		case "/", "//", "/SYM64/":
		default:
			if !nativeInput(io.NewSectionReader(r, offset, size), elf.ET_REL) {
				return false
			}
		}
		offset += size + (size & 1)
	}
	return offset == total
}
