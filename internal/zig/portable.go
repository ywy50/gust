package zig

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"gust/internal/store"
)

// A worker compiles C code from a staged tree that holds every project file
// any header name could select. Names that find nothing on the client find
// nothing there either, so both compilers make the same choices.

var (
	// Paths must survive as one plain command argument.
	cPath = regexp.MustCompile(`^[A-Za-z0-9_.][A-Za-z0-9_./+=-]*$`)
	// These put the spelling of a source path into the result.
	ownPath = regexp.MustCompile(`__(?:FILE|BASE_FILE|FILE_NAME)__|__builtin_(?:FILE|source_location)|source_location`)
	undebug = regexp.MustCompile(`#[ \t]*undef[ \t]+NDEBUG\b`)
)

// module is what the flags since the last -M say about one Zig module.
type module struct {
	modes                                         int
	target, release, debug, strip, unstrip, small bool
}

func (m module) check() error {
	switch {
	case !m.target:
		return errors.New("module without its own target")
	case m.debug || !m.release || m.modes != 1:
		return errors.New("debug build")
	case m.unstrip || !m.strip && !m.small: // Zig strips small builds by default
		return errors.New("debug information names this computer's directories")
	}
	return nil
}

// portable turns a C action into one that a worker can run. On an error the
// action keeps its original arguments and stays on this computer.
func (p *Plan) portable(t Tool, id string, src *sources) error {
	f := p.Foreign
	links := p.Args[0] == "build-exe" || slices.Contains(p.Args, "-dynamic")
	switch {
	case f.native:
		return errors.New("native target uses this computer's headers and libraries")
	case p.Args[0] == "build-lib" && !links:
		// Archive members are named after a digest of the absolute paths.
		return errors.New("static library depends on the project's directory")
	case p.Args[0] != "build-exe" && p.Args[0] != "build-lib" && p.Args[0] != "build-obj":
		return fmt.Errorf("%s with C code", p.Args[0])
	case len(f.LibDir) != 0:
		return errors.New("library search directory")
	}
	c := cScan{src: src, t: t, budget: 64 << 20, have: map[string]bool{}, dirs: map[string]error{},
		o: observer{p: *p, t: t, names: map[string]map[string]bool{}, macros: map[string][]string{}}}
	args := slices.Clone(p.Args)
	var mod module
	var modules, files int
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if strings.HasPrefix(arg, "-M") || !strings.HasPrefix(arg, "-") && strings.HasSuffix(arg, ".zig") {
			if strings.HasPrefix(arg, "-M") {
				if err := mod.check(); err != nil {
					return err
				}
				mod = module{}
				modules++
			}
			continue
		}
		if foreignFile(arg) {
			name, err := c.path(arg)
			if err != nil {
				return err
			}
			switch ext := filepath.Ext(arg); {
			case ext == ".c" || ext == ".s" || ext == ".S":
			case links && (ext == ".a" || ext == ".o"):
			default:
				return fmt.Errorf("%s input", ext)
			}
			c.file(filepath.Join(p.Dir, name))
			args[i] = name
			files++
			continue
		}
		if arg == "-cflags" {
			for i++; args[i] != "--"; i++ {
				n, err := c.input(args[i:])
				if n == 0 && err == nil {
					n, err = 1, cOption(args[i])
				}
				if err != nil {
					return err
				}
				i += n - 1
			}
			continue
		}
		if n, err := c.input(args[i:]); n > 0 || err != nil {
			if err != nil {
				return err
			}
			i += n - 1
			continue
		}
		switch arg {
		case "-target":
			i++
			mod.target = args[i] == "x86_64-linux-musl" || args[i] == "aarch64-linux-musl"
			if !mod.target || c.arch != "" && c.arch != args[i] {
				return errors.New("target other than x86_64-linux-musl or aarch64-linux-musl")
			}
			c.arch = args[i]
		case "-mcpu":
			i++
			if strings.HasPrefix(args[i], "native") {
				return errors.New("CPU of this computer")
			}
		case "--name", "--dep", "-mcmodel", "--entry", "--export", "--stack", "--image-base", "--error-limit":
			i++
			if strings.HasPrefix(args[i], "@") || strings.HasPrefix(args[i], "-") {
				return fmt.Errorf("value of %s", arg)
			}
		case "-fstrip":
			mod.strip = true
		case "-fno-strip":
			mod.unstrip = true
		case "-Osmall", "-OReleaseSmall":
			mod.modes++
			mod.release, mod.small = true, true
		case "-Ofast", "-OReleaseFast":
			mod.modes++
			mod.release = true
		case "-Osafe", "-OReleaseSafe":
			mod.modes++
			mod.release, c.asserts = true, true
		case "-Odebug", "-ODebug":
			mod.debug = true
		case "-lc":
		default:
			if !portableFlag(arg) || strings.HasPrefix(arg, "-fsanitize") && arg != "-fsanitize-c=trap" {
				return fmt.Errorf("argument %s", option(arg))
			}
		}
	}
	if modules == 0 {
		if err := mod.check(); err != nil {
			return err
		}
	} else if mod != (module{}) {
		return errors.New("module option after the last module")
	}
	if files != len(f.Inputs) {
		return errors.New("inputs outside the modules")
	}
	for _, def := range f.defines {
		name, body, _ := strings.Cut(def, "=")
		c.o.define(name, body)
	}
	if err := c.close(); err != nil {
		return err
	}
	manifest, err := src.manifest()
	if err != nil {
		return err
	}
	p.CLibrary, p.ToolID, p.Args, p.Files, p.Foreign = p.ToolID, id, args, manifest, nil
	p.cLookups, p.Dirs = c.lookups, c.parents
	return nil
}

// option names a flag in a trace without its value, which can hold a path.
func option(arg string) string {
	if len(arg) > 2 && strings.ContainsRune("DUIlL", rune(arg[1])) {
		return arg[:2]
	}
	name, _, _ := strings.Cut(arg, "=")
	return name
}

// cScan collects the project files that a C compilation can read.
type cScan struct {
	src     *sources
	t       Tool
	o       observer // the names, macros and conditions found so far
	arch    string
	budget  int64
	queue   []string
	search  []string // absolute project directories
	have    map[string]bool
	dirs    map[string]error // directories that were checked for links
	lookups []cLookup
	parents []string // directories that "../" names pass through
	abs     bool     // the command named project files by absolute path
	paths   bool     // a project file uses its own name
	assert  bool     // so does <assert.h>, unless NDEBUG disables it
	asserts bool
}

// path makes one path of the command relative to the project.
func (c *cScan) path(value string) (string, error) {
	c.abs = c.abs || filepath.IsAbs(value)
	rel, err := filepath.Rel(c.src.dir, abs(c.src.dir, value))
	if err != nil || rel != "." && !safePath(rel) || filepath.Clean(value) != value || !cPath.MatchString(rel) {
		return "", errors.New("C input outside the project")
	}
	return rel, nil
}

// input rewrites an include directory and checks a macro. It returns zero
// for any other flag.
func (c *cScan) input(flags []string) (int, error) {
	flag := flags[0]
	if flag == "-D" || flag == "-U" {
		return 2, c.private([]byte(flags[1]))
	}
	if strings.HasPrefix(flag, "-D") || strings.HasPrefix(flag, "-U") {
		return 1, c.private([]byte(flag))
	}
	at, prefix := 1, ""
	if strings.HasPrefix(flag, "-I") && len(flag) > 2 {
		at, prefix = 0, "-I"
	} else if !slices.Contains([]string{"-I", "-isystem", "-iquote", "-idirafter"}, flag) {
		return 0, nil
	}
	name, err := c.path(strings.TrimPrefix(flags[at], prefix))
	if err != nil {
		return 0, err
	}
	dir := filepath.Join(c.src.dir, name)
	if err := c.linked(dir); err != nil {
		return 0, err
	}
	if !slices.Contains(c.search, dir) {
		c.search = append(c.search, dir)
	}
	flags[at] = prefix + name
	return at + 1, nil
}

// cOption narrows the client's allowlist, which has already refused every
// option that could read an undeclared file.
func cOption(flag string) error {
	for _, prefix := range []string{"-std=", "-W", "-O", "-f", "-m", "-pedantic", "-nostdinc"} {
		if strings.HasPrefix(flag, prefix) && !strings.HasSuffix(flag, "=native") && !strings.HasPrefix(flag, "-fsanitize") {
			return nil
		}
	}
	if flag == "-w" || flag == "-ansi" || flag == "-pthread" {
		return nil
	}
	return fmt.Errorf("C flag %s", option(flag))
}

// private keeps names of this computer's directories away from workers.
func (c *cScan) private(data []byte) error {
	home := ""
	if !c.src.shared.worker {
		home, _ = os.UserHomeDir()
	}
	for _, dir := range []string{c.src.dir, c.t.Global, c.t.Lib, home} {
		if len(dir) > 1 && bytes.Contains(data, []byte(dir)) {
			return errors.New("C input names a directory of this computer")
		}
	}
	return nil
}

// linked refuses a directory that is reached through a symlink. It may be
// missing, because a worker receives only the files.
func (c *cScan) linked(dir string) error {
	if dir == c.src.dir || dir == c.t.Lib {
		return nil
	}
	if err, ok := c.dirs[dir]; ok {
		return err
	}
	err := c.linked(filepath.Dir(dir))
	if err == nil {
		if st, statErr := os.Lstat(dir); statErr == nil && st.Mode()&os.ModeSymlink != 0 || statErr != nil && !absent(statErr) {
			err = errors.New("C input behind a link")
		}
	}
	c.dirs[dir] = err
	return err
}

func absent(err error) bool { return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) }

// libraryDirs are the directories of Zig that a C compilation for this
// target searches, and perhaps some that it does not.
func libraryDirs(target string) []string {
	arch, _, _ := strings.Cut(target, "-")
	kernel := arch
	if arch == "x86_64" {
		kernel = "x86"
	}
	dirs := []string{"include"}
	for _, name := range []string{target, "generic-musl", kernel + "-linux-any", "any-linux-any"} {
		dirs = append(dirs, "libc/include/"+name)
	}
	return dirs
}

// cHeader reports whether the scan covered this header of Zig.
func (a Action) cHeader(path string) bool {
	i := slices.Index(a.Args, "-target")
	return a.CLibrary != "" && i > 0 && i+1 < len(a.Args) && fs.ValidPath(path) &&
		slices.ContainsFunc(libraryDirs(a.Args[i+1]), func(dir string) bool { return strings.HasPrefix(path, dir+"/") })
}

// close follows all header names until no new file turns up.
func (c *cScan) close() error {
	search := slices.Clone(c.search)
	for _, dir := range libraryDirs(c.arch) {
		search = append(search, filepath.Join(c.t.Lib, dir))
	}
	for len(c.queue) > 0 {
		for len(c.queue) > 0 {
			path := c.queue[0]
			c.queue = c.queue[1:]
			if err := c.scan(path); err != nil {
				return err
			}
		}
		if err := c.o.renamedProbes(); err != nil {
			return err
		}
		for _, use := range c.o.uses {
			if err := c.o.expand(use, map[string]bool{}); err != nil {
				return err
			}
		}
		for name, dirs := range c.o.names {
			if filepath.IsAbs(name) {
				return errors.New("absolute header name")
			}
			for dir := range dirs {
				if err := c.candidate(dir, name); err != nil {
					return err
				}
			}
			if c.have["\x00"+name] {
				continue // an earlier round searched for it
			}
			c.have["\x00"+name] = true
			for _, dir := range search {
				if err := c.candidate(dir, name); err != nil {
					return err
				}
			}
		}
	}
	if c.o.pastedCondition() {
		return errors.New("token pasting in a preprocessor condition")
	}
	slices.Sort(c.parents)
	c.parents = slices.DeleteFunc(c.parents, c.staged)
	if c.abs && (c.paths || c.assert && c.asserts) {
		return errors.New("source uses its own absolute path")
	}
	return nil
}

// staged reports whether a worker creates this directory for some file.
func (c *cScan) staged(dir string) bool {
	for name := range c.src.files {
		if strings.HasPrefix(name, dir+"/") {
			return true
		}
	}
	return false
}

func (c *cScan) candidate(dir, name string) error {
	path := filepath.Join(dir, name)
	key := dir + "\x00" + name
	if c.have[key] {
		return nil
	}
	c.have[key] = true
	if len(c.have) > maxFacts {
		return errors.New("too many dependencies")
	}
	lib := strings.HasPrefix(path, c.t.Lib+"/")
	if !lib && !strings.HasPrefix(path, c.src.dir+"/") {
		if _, err := os.Lstat(path); absent(err) {
			return nil
		}
		return errors.New("header outside the project")
	}
	if strings.HasPrefix(name, "../") && !lib {
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			return nil // The compiler cannot pass through it either.
		}
	}
	if err := c.linked(filepath.Dir(path)); err != nil {
		return err
	}
	st, err := os.Lstat(path)
	found := err == nil && !st.IsDir()
	if err != nil && !absent(err) {
		return err
	}
	if !lib {
		rel, _ := filepath.Rel(c.src.dir, path)
		c.lookups = append(c.lookups, cLookup{rel, found})
		if through, err := filepath.Rel(c.src.dir, dir); err == nil && found && strings.HasPrefix(name, "../") && safePath(through) && !slices.Contains(c.parents, through) {
			c.parents = append(c.parents, through)
		}
	}
	if found {
		c.file(path)
	}
	return nil
}

// file adds one existing file to the manifest and to the scan.
func (c *cScan) file(path string) {
	if !c.have[path] {
		c.have[path] = true
		c.queue = append(c.queue, path)
	}
}

func (c *cScan) scan(path string) error {
	if strings.HasPrefix(path, c.t.Lib+"/") {
		// The library's fingerprint is part of the key. Its headers can
		// still include a name that the project defines.
		text, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		c.assert = c.assert || filepath.Base(path) == "assert.h"
		return c.o.directives(joined.ReplaceAll(text, nil), filepath.Dir(path), true)
	}
	name, err := filepath.Rel(c.src.dir, path)
	if err != nil || !safePath(name) {
		return errors.New("private C input")
	}
	if err := c.linked(filepath.Dir(path)); err != nil {
		return err
	}
	root, err := os.OpenRoot(c.src.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	info, err := root.Lstat(name)
	if err != nil {
		return err
	}
	// Clang can treat hard-linked headers as one file under #pragma once.
	if !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 {
		return errors.New("linked C input")
	}
	if info.Size() > c.budget || len(c.src.files) >= store.MaxFiles {
		return errors.New("too many C inputs")
	}
	c.budget -= info.Size()
	text, ok := readC(root, name, info)
	if !ok {
		return fmt.Errorf("%s changed", filepath.Base(name))
	}
	file := store.File{Path: name, Hash: store.Sum(text), Size: info.Size(), Exec: info.Mode()&0111 != 0}
	if prior, ok := c.src.files[name]; ok && prior.Hash != file.Hash {
		return fmt.Errorf("%s changed", filepath.Base(name))
	}
	c.src.files[name] = file
	if err := c.private(text); err != nil {
		return err
	}
	if ext := filepath.Ext(name); ext == ".a" || ext == ".o" {
		if !binaryInput(path) {
			return errors.New("linker script or thin archive")
		}
		return nil
	}
	text = joined.ReplaceAll(text, nil)
	if err := clockless(text); err != nil {
		return err
	}
	if assembly.Match(text) {
		return fmt.Errorf("%s includes files through the assembler", filepath.Base(name))
	}
	c.paths = c.paths || ownPath.Match(text)
	c.asserts = c.asserts || undebug.Match(text)
	if err := c.o.directives(text, filepath.Dir(path), false); err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(name), err)
	}
	return nil
}
