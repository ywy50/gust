package zig

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"gust/internal/store"
)

// Track explicit compiler inputs only (walking the checkout would leak files and over-invalidate).
type sources struct {
	dir    string
	files  map[string]store.File
	parsed map[string]bool
	shared *Sources
	joined bool
}

func newSources(dir string, shared *Sources) *sources {
	return &sources{dir: dir, shared: shared, files: map[string]store.File{}, parsed: map[string]bool{}}
}

func (s *sources) manifest() ([]store.File, error) {
	out := make([]store.File, 0, len(s.files))
	for _, f := range s.files {
		out = append(out, f)
	}
	slices.SortFunc(out, func(a, b store.File) int { return strings.Compare(a.Path, b.Path) })
	return out, store.Validate(out)
}

func safePath(path string) bool {
	if !utf8.ValidString(path) || !fs.ValidPath(path) || path == "." || strings.ContainsAny(path, "\x00\r\n\\") {
		return false
	}
	for part := range strings.SplitSeq(path, "/") {
		switch part {
		case ".git", ".hg", ".svn", ".ssh", ".aws", ".gnupg", ".netrc", ".npmrc", ".env",
			"id_rsa", "id_ed25519", "id_ecdsa", "id_ecdsa_sk", "id_dsa":
			return false
		}
		if strings.HasPrefix(part, ".env.") || strings.HasSuffix(part, ".pem") || strings.HasSuffix(part, ".key") {
			return false
		}
	}
	return true
}

func (s *sources) local(path string) (string, error) {
	if filepath.IsAbs(path) {
		var err error
		path, err = filepath.Rel(s.dir, path)
		if err != nil {
			return "", err
		}
	}
	path = filepath.ToSlash(filepath.Clean(path))
	if !safePath(path) {
		return "", errors.New("external or private compiler input")
	}
	return path, nil
}

func (s *sources) addModule(name string, aliases map[string]bool) error {
	// Files may appear in multiple modules with distinct --dep maps: scope cycles per module, share manifest.
	clear(s.parsed)
	return s.add(name, true, filepath.Dir(name), aliases)
}

func (s *sources) add(name string, parse bool, root string, aliases map[string]bool) error {
	if !safePath(name) {
		return errors.New("external or private source dependency")
	}
	if _, ok := s.files[name]; ok && (!parse || s.parsed[name]) {
		return nil
	}
	if len(s.files) >= store.MaxFiles {
		return errors.New("too many compiler inputs")
	}
	full := filepath.Join(s.dir, name)
	actual, err := filepath.EvalSymlinks(full)
	if err != nil {
		return err
	}
	if actual != full {
		return fmt.Errorf("symlink input %q", name)
	}
	info, err := os.Lstat(full)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("non-regular input %q", name)
	}
	if !parse {
		file, err := store.Describe(full, name)
		if err != nil {
			return err
		}
		s.files[name] = file
		return nil
	}
	if info.Size() > 64<<20 {
		return errors.New("source is too large to scan")
	}
	file, deps, scanErr := s.shared.read(full, name, info)
	if file.Hash == "" {
		return scanErr
	}
	s.files[name] = file
	s.parsed[name] = true
	for _, d := range deps {
		s.joined = s.joined || d.joined
		path := d.path
		// Module names shadow same-named files (even *.zig) for @import/@embedFile.
		if aliases[path] || path == "root" || path == "std" || path == "builtin" {
			continue
		}
		if filepath.IsAbs(path) {
			return errors.New("absolute import")
		}
		child := filepath.Join(filepath.Dir(name), path)
		rel, err := filepath.Rel(root, child)
		if err != nil || !filepath.IsLocal(rel) {
			return errors.New("dependency outside Zig module root")
		}
		if err := s.add(child, d.source, root, aliases); err != nil {
			return err
		}
	}
	return scanErr
}

func skipLine(b []byte) []byte {
	if i := bytes.IndexByte(b, '\n'); i >= 0 {
		return b[i+1:]
	}
	return nil
}

func space(b []byte) []byte {
	for {
		b = bytes.TrimLeft(b, " \t\r\n")
		if !bytes.HasPrefix(b, []byte("//")) {
			return b
		}
		b = skipLine(b)
	}
}

func quotedLen(b []byte) int {
	for i := 1; i < len(b); i++ {
		if b[i] == '\\' {
			i++
			continue
		}
		if b[i] == b[0] {
			return i + 1
		}
		if b[i] == '\n' {
			break
		}
	}
	return 0
}

var errComputedPath = errors.New("computed import or embedded file")

// Zig's ++ joins string bytes. Only accept a complete chain of plain
// literals. Never use Go escape semantics for a computed Zig expression.
func joinedEmbed(first, rest []byte) (string, []byte, error) {
	var path strings.Builder
	for {
		if bytes.IndexByte(first, '\\') >= 0 || !utf8.Valid(first) {
			return "", nil, errComputedPath
		}
		path.Write(first[1 : len(first)-1])
		if !bytes.HasPrefix(rest, []byte("++")) {
			break
		}
		rest = space(rest[2:])
		if len(rest) == 0 || rest[0] != '"' {
			return "", nil, errComputedPath
		}
		n := quotedLen(rest)
		if n == 0 {
			return "", nil, errComputedPath
		}
		first, rest = rest[:n], space(rest[n:])
	}
	if !safePath(path.String()) {
		return "", nil, errComputedPath
	}
	return path.String(), rest, nil
}

// Scan dependency calls, skipping comments and strings.
func imports(b []byte, visit func(dependency) error) error {
	for {
		b = b[skipPlain(b):]
		if len(b) == 0 {
			return nil
		}
		switch {
		case bytes.HasPrefix(b, []byte("//")), bytes.HasPrefix(b, []byte(`\\`)):
			b = skipLine(b)
		case b[0] == '"' || b[0] == '\'':
			n := quotedLen(b)
			if n == 0 {
				return errors.New("unterminated literal")
			}
			b = b[n:]
		case bytes.HasPrefix(b, []byte("@cImport")):
			return errors.New("C import requires the local include environment")
		case bytes.HasPrefix(b, []byte("@import")), bytes.HasPrefix(b, []byte("@embedFile")):
			isImport := b[1] == 'i'
			n := len("@embedFile")
			if isImport {
				n = len("@import")
			}
			b = space(b[n:])
			if len(b) == 0 || b[0] != '(' {
				return errors.New("unrecognized import syntax")
			}
			b = space(b[1:])
			if len(b) == 0 || b[0] != '"' {
				return errComputedPath
			}
			n = quotedLen(b)
			if n == 0 {
				return errors.New("invalid file name")
			}
			token := b[:n]
			b = space(b[n:])
			joined := !isImport && bytes.HasPrefix(b, []byte("++"))
			var path string
			var err error
			if joined {
				path, b, err = joinedEmbed(token, b)
			} else {
				path, err = strconv.Unquote(string(token))
			}
			if err != nil {
				return err
			}
			if len(b) > 0 && b[0] == ',' {
				b = space(b[1:])
			}
			if len(b) == 0 || b[0] != ')' {
				return errComputedPath
			}
			b = b[1:]
			// Named modules are already declared as -M inputs on the command line.
			if isImport && !strings.HasSuffix(path, ".zig") && !strings.HasSuffix(path, ".zon") {
				continue
			}
			if err := visit(dependency{path: path, source: isImport && strings.HasSuffix(path, ".zig"), joined: joined}); err != nil {
				return err
			}
		default:
			b = b[1:]
		}
	}
}

// VerifySources catches mid-compile source edits before publishing (hits already hash current inputs).
func (a Action) VerifySources(dir string) error {
	for _, f := range a.Files {
		full := filepath.Join(dir, f.Path)
		actual, err := filepath.EvalSymlinks(full)
		if err != nil || actual != full {
			return fmt.Errorf("input path changed during compilation: %q", f.Path)
		}
		info, err := os.Lstat(full)
		if err != nil || !info.Mode().IsRegular() || info.Size() != f.Size {
			return fmt.Errorf("input changed during compilation: %q", f.Path)
		}
		fresh, err := store.Describe(full, f.Path)
		if err != nil || fresh != f {
			return fmt.Errorf("input changed during compilation: %q", f.Path)
		}
	}
	return nil
}
