package zig

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"

	"gust/internal/store"
)

var configDigest = regexp.MustCompile("^[a-f0-9]{32}$")

// Zig's addConfigHeader writes one header just before invoking the compiler.
// Snapshot only declared, single-header directories in the project cache.
// The ordinary post-compile check still needs the same bytes.
func (f *Foreign) configHeaders(known map[string]inputState) {
	root, err := os.OpenRoot(f.projectCache)
	if err != nil {
		return
	}
	defer root.Close()
	prefix := filepath.Join(f.projectCache, "o") + "/"
	budget := int64(64 << 20)
	for _, dir := range f.Search {
		digest, ok := strings.CutPrefix(dir, prefix)
		if !ok || !configDigest.MatchString(digest) {
			continue
		}
		budget -= configHeader(root, digest, budget, known)
	}
}

func configHeader(root *os.Root, digest string, budget int64, known map[string]inputState) int64 {
	sub := filepath.Join("o", digest)
	d, err := root.OpenFile(sub, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return 0
	}
	defer d.Close()
	files, err := d.Readdir(2)
	if err != nil || len(files) != 1 || !files[0].Mode().IsRegular() ||
		filepath.Ext(files[0].Name()) != ".h" || files[0].Size() > budget {
		return 0
	}
	name := files[0].Name()
	dir := filepath.Join(root.Name(), sub)
	real, err := filepath.EvalSymlinks(dir)
	if err != nil || real != dir {
		return 0
	}
	data, ok := readC(root, filepath.Join(sub, name), files[0])
	if !ok {
		return 0
	}
	stamp := store.StampOf(files[0])
	known[filepath.Join(dir, name)] = inputState{store.Sum(data), fileID{stamp.Dev, stamp.Ino}}
	return int64(len(data))
}

type headerUse struct{ macro, dir string }

// Keep quoted values inert until an include actually names the macro.
// Combining definitions across branches and translation units is safe only
// when they all expand to the same single string.
func (o *observer) define(name, body string) {
	value := ""
	if len(body) > 2 && body[0] == '"' && body[len(body)-1] == '"' {
		if s := body[1 : len(body)-1]; headerName(s) && !strings.Contains(s, "\"") {
			value = s
		}
	}
	if value == "" && body != "" {
		if o.replacements == nil {
			o.replacements = make(map[string][]string)
		}
		o.replacements[name] = append(o.replacements[name], body)
	}
	o.definitions++
	o.macroBytes += len(name) + len(body)
	if previous, ok := o.macros[name]; ok && previous != value {
		value = ""
	}
	o.macros[name] = value
}

// Pasting can synthesize __has_include without ever spelling it. Follow
// possible expansions only from project conditions, leaving unrelated
// uses (e.g. generating function names) alone. Consume each name once.
func (o *observer) pastedCondition() bool {
	queue := o.conditions
	for len(queue) > 0 {
		body := queue[0]
		queue = queue[1:]
		if strings.Contains(body, "##") || strings.Contains(body, "%:%:") {
			return true
		}
		for name := range strings.FieldsFuncSeq(body, func(c rune) bool {
			return !(c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9')
		}) {
			queue = append(queue, o.replacements[name]...)
			delete(o.replacements, name)
		}
	}
	return false
}

// Cleaning a parent traversal can discard a missing directory or follow
// a symlink differently from the compiler.
func parentTraversal(path string) bool {
	return slices.Contains(strings.Split(path, "/"), "..")
}

func headerName(name string) bool {
	rest := name
	for strings.HasPrefix(rest, "../") {
		rest = rest[3:]
	}
	// On Linux a backslash inside a header name is a literal path byte.
	return rest != "" && len(name) < 256 && utf8.ValidString(name) && !parentTraversal(rest) &&
		!strings.ContainsAny(name, "\x00\r\n") && !strings.HasSuffix(name, "\\")
}

func identifier(line []byte) ([]byte, []byte) {
	for i, c := range line {
		if c != '_' && !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || i > 0 && c >= '0' && c <= '9') {
			return line[:i], bytes.TrimSpace(line[i:])
		}
	}
	return line, nil
}

func (o *observer) directives(text []byte, dir string, system bool) error {
	if !stripComments(text) {
		return errors.New("ambiguous C preprocessing")
	}
	text = bytes.TrimPrefix(text, []byte("\xef\xbb\xbf"))
	for line := range bytes.Lines(text) {
		line = bytes.TrimSpace(line)
		if bytes.HasPrefix(line, []byte("%:")) {
			return errors.New("alternate directive spelling")
		}
		if len(line) == 0 || line[0] != '#' {
			continue
		}
		if o.definitions+len(o.conditions) >= maxFacts {
			return errors.New("too many macro definitions or conditions")
		}
		kind, rest := identifier(bytes.TrimSpace(line[1:]))
		switch string(kind) {
		case "include", "include_next", "import", "embed":
			if len(rest) > 2 && (rest[0] == '"' && rest[len(rest)-1] == '"' ||
				rest[0] == '<' && rest[len(rest)-1] == '>') {
				name := string(rest[1 : len(rest)-1])
				if !headerName(name) || strings.ContainsAny(name, "\"<>") ||
					rest[0] == '<' && strings.ContainsAny(name, " \t") {
					return errors.New("untracked include name")
				}
				o.name(name, dir)
				continue
			}
			macro, tail := identifier(rest)
			if o.p.Translation() || len(macro) == 0 || len(tail) != 0 || len(o.uses) >= maxFacts {
				return errors.New("computed include directive")
			}
			o.uses = append(o.uses, headerUse{string(macro), dir})
		case "define":
			key, value := identifier(rest)
			if bytes.Contains(value, []byte("__has_include")) || bytes.Contains(value, []byte("__has_embed")) {
				return errors.New("macro in __has_include or __has_embed")
			}
			o.define(string(key), string(value))
		case "if", "elif":
			if !system {
				o.conditions = append(o.conditions, string(rest))
				o.macroBytes += len(rest) + 1
			}
			// Bind each probe to its own operand, even between comparisons.
			if !bytes.Contains(rest, []byte("__has_")) {
				continue
			}
			probes := hasLiteral.FindAllSubmatch(rest, -1)
			if len(hasAny.FindAll(rest, -1)) != len(probes)+len(hasGuard.FindAll(rest, -1)) {
				return errors.New("macro in __has_include or __has_embed")
			}
			for _, m := range probes {
				name := string(m[1]) + string(m[2])
				if !headerName(name) || len(m[2]) != 0 && strings.ContainsAny(name, " \t") {
					return errors.New("untracked include probe")
				}
				o.name(name, dir)
			}
		}
	}
	if o.macroBytes > 64<<20 {
		return errors.New("too much preprocessor input")
	}
	return nil
}

// Comments can separate the #, directive and operand, or span several
// physical lines. Replace them in place after line splicing. Leave quotes
// intact so comment delimiters inside strings cannot hide a directive.
func stripComments(text []byte) bool {
	if bytes.Contains(text, []byte("??/")) || bytes.Contains(text, []byte("??=")) ||
		bytes.Count(text, []byte("\r")) != bytes.Count(text, []byte("\r\n")) {
		return false
	}
	for i := 0; i+1 < len(text); i++ {
		switch text[i] {
		case '\'', '"':
			if text[i] == '"' && i > 0 && text[i-1] == 'R' {
				return false // a raw string can span lines
			}
			quote := text[i]
			for i++; i < len(text) && text[i] != quote && text[i] != '\n'; i++ {
				if text[i] == '\\' {
					i++
				}
			}
		case '/':
			var end int
			switch text[i+1] {
			case '/':
				end = bytes.IndexByte(text[i:], '\n')
				if end < 0 {
					end = len(text) - i
				}
			case '*':
				n := bytes.Index(text[i+2:], []byte("*/"))
				if n < 0 {
					return false
				}
				end = n + 4
			default:
				continue
			}
			for j := range end {
				text[i+j] = ' '
			}
			i += end - 1
		}
	}
	return true
}
