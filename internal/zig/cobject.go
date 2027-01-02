package zig

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"gust/internal/store"
)

// CheckCLibrary runs before the worker opens its cache or asks for source bytes.
func (s *Sources) CheckCLibrary(t Tool, a Action) error {
	if a.CLibrary == "" {
		if isForeign(a.Args) {
			return errors.New("missing Zig C library identity")
		}
		return nil
	}
	if len(a.Args) == 0 || a.Args[0] != "build-obj" || !isForeign(a.Args) {
		return errors.New("invalid Zig C object request")
	}
	id, err := s.library(t)
	if err != nil {
		return err
	}
	if id != a.CLibrary {
		return errors.New("different Zig C library")
	}
	return nil
}

var (
	cDefine     = regexp.MustCompile(`^-D[A-Za-z][A-Za-z0-9_]*(=[0-9]+)?$`)
	cInclude    = regexp.MustCompile(`^#[ \t]*include[ \t]*("([A-Za-z0-9_][A-Za-z0-9_./-]*\.h)"|<([A-Za-z0-9_][A-Za-z0-9_./-]*\.h)>)$`)
	cIncludeDir = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_./-]*$`)
	cDirective  = regexp.MustCompile(`^#[ \t]*(pragma[ \t]+once|define[ \t]+[A-Za-z][A-Za-z0-9_]*([ \t]+[0-9]+)?|include[ \t]*<(stdint|stddef|stdbool|limits|stdarg)\.h>)$`)
	// Reject path and clock macros, hidden reads and ambiguous directives.
	cSensitive = []string{"\x00", "\\", "??", "%:", "/*", "asm", "_Pragma", "__builtin", "__has_", "__FILE", "__BASE_FILE", "__DATE__", "__TIME__", "__TIMESTAMP__"}
)

// tryCObject promotes only a self-contained invocation. All other actions keep
// their original args, foreign cache and local compiler.
func (p *Plan) tryCObject(id string, src *sources) error {
	f := p.Foreign
	switch {
	case f.native:
		return errors.New("native target uses this computer's headers and libraries")
	case p.Args[0] != "build-obj":
		return fmt.Errorf("%s with C code or libraries links on the client", p.Args[0])
	case !f.whole || len(f.Inputs) == 0 || len(f.LibDir) != 0:
		return errors.New("no C source files")
	case len(f.Search) > 64:
		return errors.New("too many include directories")
	}
	args := slices.Clone(p.Args)
	var search cSearch
	var moduleEnded bool
	var targets, modules, files, strips, releases int
	for i := 1; i < len(args); i++ {
		arg := args[i]
		// -M consumes the module flags. In particular a later -fstrip
		// leaves this object's debug paths intact.
		if moduleEnded && arg != "--name" && arg != "-lc" {
			return fmt.Errorf("%s after the module", option(arg))
		}
		switch arg {
		case "--name":
			i++
			if i == len(args) || strings.HasPrefix(args[i], "@") || strings.HasPrefix(args[i], "-") {
				return errors.New("unsupported output name")
			}
		case "-target":
			i++
			targets++
			if i == len(args) || (args[i] != "x86_64-linux-musl" && args[i] != "aarch64-linux-musl") {
				return errors.New("target other than x86_64-linux-musl or aarch64-linux-musl")
			}
		case "-mcpu":
			i++
			if i == len(args) || args[i] != "baseline" {
				return errors.New("CPU other than baseline")
			}
		case "-cflags":
			i++
			for ; i < len(args) && args[i] != "--"; i++ {
				if !cDefine.MatchString(args[i]) && args[i] != "-std=c11" && args[i] != "-std=c17" {
					return fmt.Errorf("C flag %s", option(args[i]))
				}
			}
		case "-fstrip":
			strips++
		case "-Osmall", "-Ofast", "-Osafe", "-OReleaseSmall", "-OReleaseSafe", "-OReleaseFast":
			releases++
		case "-lc", "-fPIC", "-fno-PIC":
		default:
			switch {
			case strings.HasPrefix(arg, "-I"):
				value, prefix := arg[2:], "-I"
				if value == "" {
					i++
					if i == len(args) {
						return errors.New("missing include directory")
					}
					value, prefix = args[i], ""
				}
				name, err := src.local(value)
				if err != nil || filepath.Clean(value) != value || !cIncludeDir.MatchString(name) || !includeDir(p.Dir, name) {
					return errors.New("include directory outside the project or behind a link")
				}
				args[i] = prefix + name
				search.dirs = append(search.dirs, name)
			case cDefine.MatchString(arg):
			case arg == "-Mroot" || strings.HasPrefix(arg, "-Mroot=") || (!strings.HasPrefix(arg, "-") && strings.HasSuffix(arg, ".zig")):
				modules++
				moduleEnded = strings.HasPrefix(arg, "-M")
			case !strings.HasPrefix(arg, "-") && strings.HasSuffix(arg, ".c"):
				name, err := src.local(arg)
				if err != nil || filepath.Clean(arg) != arg || strings.HasPrefix(name, "-") || strings.HasPrefix(name, "@") {
					return errors.New("C file outside the project")
				}
				args[i] = name
				files++
			default:
				return fmt.Errorf("argument %s", option(arg))
			}
		}
	}
	// Even stripped debug-mode C can embed absolute sanitizer source paths.
	switch {
	case releases != 1:
		return errors.New("debug build")
	case strips != 1:
		return errors.New("debug information names this computer's directories")
	case targets != 1 || modules > 1 || files != len(f.Inputs) || len(search.dirs) != len(f.Search):
		return errors.New("several modules, or inputs outside them")
	}
	seen := map[string]bool{}
	budget := int64(64 << 20)
	root, err := os.OpenRoot(p.Dir)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, path := range f.Inputs {
		name, err := src.local(path)
		if err == nil {
			err = src.addC(root, name, seen, &budget, 0, &search)
		}
		if err != nil {
			return err
		}
	}
	if len(search.dirs) != 0 && len(search.lookups) == 0 {
		return errors.New("unused include directories")
	}
	manifest, err := src.manifest()
	if err != nil {
		return err
	}
	p.CLibrary, p.ToolID, p.Args, p.Files, p.Foreign = p.ToolID, id, args, manifest, nil
	p.cLookups = search.lookups
	return nil
}

// option names a flag in a trace without its value, which can hold a path,
// as in -Wl,/dir or -isystem/dir.
func option(arg string) string {
	if !strings.HasPrefix(arg, "-") {
		return "input " + filepath.Ext(arg)
	}
	if len(arg) > 2 && strings.ContainsRune("DUIL", rune(arg[1])) {
		return arg[:2]
	}
	if i := strings.IndexAny(arg, "=/,"); i > 0 {
		return arg[:i]
	}
	return arg
}

type cLookup struct {
	path  string
	found bool
}

type cSearch struct {
	dirs    []string
	lookups []cLookup
}

// An unused directory can be absent on the worker. Walk each component
// without following links, including a dangling link before a later match.
func includeDir(dir, name string) bool {
	for part := range strings.SplitSeq(name, "/") {
		dir = filepath.Join(dir, part)
		st, err := os.Lstat(dir)
		if err != nil || !st.IsDir() {
			return errors.Is(err, os.ErrNotExist)
		}
	}
	return true
}

func includeFile(dir, name string) (found, valid bool) {
	if !includeDir(dir, filepath.Dir(name)) {
		return false, false
	}
	st, err := os.Lstat(filepath.Join(dir, name))
	if err != nil {
		return false, errors.Is(err, os.ErrNotExist)
	}
	return true, st.Mode().IsRegular() && st.Sys().(*syscall.Stat_t).Nlink == 1
}

// VerifySources checks the bytes and the search order on a client hit and
// again after compilation. Only the selected files cross the wire.
func (p Plan) VerifySources(dir string) error {
	if err := p.Action.VerifySources(dir); err != nil {
		return err
	}
	for _, lookup := range p.cLookups {
		if found, valid := includeFile(dir, lookup.path); !valid || found != lookup.found {
			return fmt.Errorf("include search changed during compilation: %q", lookup.path)
		}
	}
	return nil
}

func (search *cSearch) resolve(dir, source, header string, quoted bool) string {
	if len(search.dirs) == 0 {
		if quoted {
			return filepath.Join(filepath.Dir(source), header)
		}
		return ""
	}
	dirs := search.dirs
	if quoted {
		dirs = append([]string{filepath.Dir(source)}, dirs...)
	}
	for _, path := range dirs {
		if len(search.lookups) >= maxFacts {
			return ""
		}
		name := filepath.Join(path, header)
		found, valid := includeFile(dir, name)
		if !valid {
			return ""
		}
		search.lookups = append(search.lookups, cLookup{path: name, found: found})
		if found {
			return name
		}
	}
	return ""
}

func (s *sources) addC(root *os.Root, name string, seen map[string]bool, budget *int64, depth int, search *cSearch) error {
	if seen[name] {
		return nil
	}
	if depth >= 128 || !safePath(name) || len(s.files) >= store.MaxFiles {
		return errors.New("too many or unsafe C inputs")
	}
	full := filepath.Join(s.dir, name)
	actual, err := filepath.EvalSymlinks(full)
	if err != nil || actual != full {
		return errors.New("missing or linked C input")
	}
	info, err := root.Lstat(name)
	// Clang can treat hard-linked headers as one file under #pragma once.
	if err != nil || !info.Mode().IsRegular() || info.Size() > *budget || info.Sys().(*syscall.Stat_t).Nlink != 1 {
		return errors.New("linked or oversized C input")
	}
	text, ok := readC(root, name, info)
	if !ok {
		return errors.New("C input changed")
	}
	*budget -= info.Size()
	for _, marker := range cSensitive {
		if bytes.Contains(text, []byte(marker)) {
			return fmt.Errorf("C source contains %q", marker)
		}
	}
	file := store.File{Path: name, Hash: store.Sum(text), Size: info.Size(), Exec: info.Mode()&0111 != 0}
	if prior, ok := s.files[name]; ok && prior.Hash != file.Hash {
		return errors.New("C input changed")
	}
	s.files[name] = file
	seen[name] = true
	for line := range bytes.Lines(text) {
		if !bytes.Contains(line, []byte("#")) {
			continue
		}
		line = bytes.TrimSpace(line)
		// With -I even a bundled header's transitive includes can be
		// shadowed. Require the entire search graph to resolve locally.
		if cDirective.Match(line) && (len(search.dirs) == 0 || !bytes.ContainsRune(line, '<')) {
			continue
		}
		m := cInclude.FindSubmatch(line)
		if m == nil {
			kind, _ := identifier(bytes.TrimSpace(line[bytes.IndexByte(line, '#')+1:]))
			return fmt.Errorf("C directive #%.20s", kind)
		}
		header := string(m[2]) + string(m[3])
		if !safePath(header) {
			return errors.New("unsafe header name")
		}
		selected := search.resolve(s.dir, name, header, len(m[2]) != 0)
		if selected == "" {
			return errors.New("header outside the project")
		}
		if err := s.addC(root, selected, seen, budget, depth+1, search); err != nil {
			return err
		}
	}
	return nil
}

// Read through the project root and reject replacements or writes between
// discovery and hashing. The extra byte distinguishes growth from EOF.
func readC(root *os.Root, name string, info fs.FileInfo) ([]byte, bool) {
	in, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, false
	}
	defer in.Close()
	size := info.Size()
	if size < 0 {
		return nil, false
	}
	buf := make([]byte, size+1)
	n, err := io.ReadFull(in, buf)
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		err = nil
	}
	text := buf[:n]
	after, statErr := in.Stat()
	return text, err == nil && statErr == nil && store.StampOf(info) == store.StampOf(after) && int64(len(text)) == size
}

// Parse and CheckInputs have verified the framing and every read. Zig 0.17
// reports C inputs with absolute paths even when passed relative names.
// Remove the staging prefix before caching or returning the compiler reply.
func relativeCInputs(reply []byte, dir string) ([]byte, error) {
	var out bytes.Buffer
	out.Grow(len(reply))
	for len(reply) > 0 {
		n := 8 + int(binary.LittleEndian.Uint32(reply[4:]))
		frame := reply[:n]
		reply = reply[n:]
		if binary.LittleEndian.Uint32(frame) != inputsTag {
			out.Write(frame)
			continue
		}
		start := out.Len()
		out.Write(frame[:8])
		for path := range bytes.SplitSeq(frame[8:], []byte{0}) {
			if out.Len() > start+8 {
				out.WriteByte(0)
			}
			if path[0] == 1 && filepath.IsAbs(string(path[1:])) {
				rel, err := filepath.Rel(dir, string(path[1:]))
				if err != nil || !safePath(rel) {
					return nil, errors.New("external C input")
				}
				out.WriteByte(1)
				out.WriteString(rel)
			} else {
				out.Write(path)
			}
		}
		binary.LittleEndian.PutUint32(out.Bytes()[start+4:], uint32(out.Len()-start-8))
	}
	return out.Bytes(), nil
}
