package zig

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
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

// Keep values inert until an include actually names the macro. A name can
// have several definitions across branches and translation units. Each one
// that is a header or another name stays a candidate for every use. An
// empty entry marks a definition that needs a real preprocessor.
func (o *observer) define(name, body string) {
	value := ""
	if last := len(body) - 1; last > 1 && headerName(body[1:last]) && !strings.ContainsAny(body[1:last], "\"<>") &&
		(body[0] == '"' && body[last] == '"' || body[0] == '<' && body[last] == '>' && !strings.ContainsAny(body, " \t")) {
		value = body
	} else if word, rest := identifier([]byte(body)); len(word) > 0 && len(rest) == 0 {
		value = body
	}
	if body != "" && (value == "" || value[0] != '"') {
		if o.replacements == nil {
			o.replacements = make(map[string][]string)
		}
		o.replacements[name] = append(o.replacements[name], body)
	}
	o.definitions++
	o.macroBytes += len(name) + len(body)
	if !slices.Contains(o.macros[name], value) {
		o.macros[name] = append(o.macros[name], value)
	}
}

// Clang defines these for some targets without an underscore. Any of them
// inside an angle-bracket name would expand before the lookup.
var predefined = map[string]bool{"linux": true, "unix": true, "i386": true, "arm": true, "mips": true, "m68k": true, "sparc": true, "sun": true,
	"hexagon": true, "PPC": true, "PPC64": true, "WIN32": true, "WIN64": true, "WINNT": true, "MSDOS": true}

// expand adds every header that an include of this macro could name.
func (o *observer) expand(use headerUse, seen map[string]bool) error {
	if seen[use.macro] {
		return nil
	}
	seen[use.macro] = true
	values, defined := o.macros[use.macro]
	if !defined && strings.HasPrefix(use.macro, "__") {
		return fmt.Errorf("unresolved include macro %s", use.macro)
	}
	// The compiler read all definitions and succeeded. Without one, the
	// directive is in a branch that it skipped.
	for _, value := range values {
		if value == "" {
			return fmt.Errorf("computed include macro %s", use.macro)
		}
		name := value[1 : max(len(value), 2)-1]
		switch value[0] {
		case '"':
			o.name(name, use.dir)
		case '<':
			for word := range strings.FieldsFuncSeq(name, notWord) {
				if _, ok := o.macros[word]; ok || predefined[word] || strings.HasPrefix(word, "__") {
					return fmt.Errorf("computed include macro %s", use.macro)
				}
			}
			o.name(name, use.dir)
		default:
			if err := o.expand(headerUse{value, use.dir}, seen); err != nil {
				return err
			}
		}
	}
	return nil
}

func notWord(c rune) bool {
	return !(c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9')
}

// condition is the expression of one #if or #elif.
type condition struct {
	text, dir string
	system    bool
}

// A header probe under another name, such as #define HAS __has_include or
// #define HAS(x) __has_include(x).
var probeName = regexp.MustCompile(`^(?:\(\s*(\w+)\s*\)\s*)?__has_(?:include|include_next|embed)(?:\s*\(\s*(\w+)\s*\))?$`)

func isProbeName(body string) bool {
	m := probeName.FindStringSubmatch(body)
	return m != nil && m[1] == m[2]
}

// renamedProbes adds the header names of all probes through such a macro.
// Other definitions of the macro, usually 0, do no harm. It must run after
// the scan, because a definition can follow its use in the file list.
func (o *observer) renamedProbes() error {
	if len(o.probes) == 0 {
		return nil
	}
	any := "(?:" + strings.Join(slices.Sorted(maps.Keys(o.probes)), "|") + ")"
	word := regexp.MustCompile(`\b` + any + `\b`)
	literal := regexp.MustCompile(`\b` + any + hasOperand)
	guard := regexp.MustCompile(`\bdefined\s*\(?\s*` + any + `\b`)
	for name, bodies := range o.replacements {
		for _, body := range bodies {
			if word.MatchString(body) {
				return fmt.Errorf("header probe inside macro %s", name)
			}
		}
	}
	for _, c := range o.conditions {
		probes := literal.FindAllStringSubmatch(c.text, -1)
		if len(word.FindAllString(c.text, -1)) != len(probes)+len(guard.FindAllString(c.text, -1)) {
			return errors.New("macro in a renamed header probe")
		}
		for _, m := range probes {
			if err := o.probed(m[1]+m[2], m[2] != "", c.dir); err != nil {
				return err
			}
		}
	}
	return nil
}

func (o *observer) probed(name string, angle bool, dir string) error {
	if !headerName(name) || angle && strings.ContainsAny(name, " \t") {
		return errors.New("untracked include probe")
	}
	o.name(name, dir)
	return nil
}

// Pasting can synthesize __has_include without ever spelling it. Follow
// possible expansions only from project conditions, leaving unrelated
// uses (e.g. generating function names) alone. Consume each name once.
func (o *observer) pastedCondition() bool {
	var queue []string
	for _, c := range o.conditions {
		if !c.system {
			queue = append(queue, c.text)
		}
	}
	follow := func(name string) {
		queue = append(queue, o.replacements[name]...)
		delete(o.replacements, name)
	}
	for len(queue) > 0 {
		body := queue[0]
		queue = queue[1:]
		for _, part := range pastes(body) {
			for _, probe := range []string{"__has_include_next", "__has_embed"} {
				if strings.Contains(probe, part) {
					return true
				}
			}
			for name := range o.probes {
				if strings.Contains(name, part) {
					return true
				}
			}
			for name := range o.replacements {
				if strings.Contains(name, part) {
					follow(name)
				}
			}
		}
		for name := range strings.FieldsFuncSeq(body, notWord) {
			follow(name)
		}
	}
	return false
}

// pastes returns a fixed part of every token that ## creates in a macro
// body. It is empty if both sides come from arguments.
func pastes(body string) []string {
	body = strings.ReplaceAll(body, "%:%:", "##")
	params, text := "", body
	if strings.HasPrefix(body, "(") {
		params, text, _ = strings.Cut(body, ")")
	}
	variable := func(token string) bool {
		return token == "" || strings.HasPrefix(token, "__VA_") ||
			slices.Contains(slices.Collect(strings.FieldsFuncSeq(params, notWord)), token)
	}
	var parts []string
	pieces := strings.Split(text, "##")
	for i := range len(pieces) - 1 {
		left, right := strings.TrimSpace(pieces[i]), strings.TrimSpace(pieces[i+1])
		left = left[strings.LastIndexFunc(left, notWord)+1:]
		if end := strings.IndexFunc(right, notWord); end >= 0 {
			right = right[:end]
		}
		switch {
		case !variable(left):
			parts = append(parts, left)
		case !variable(right):
			parts = append(parts, right)
		default:
			parts = append(parts, "")
		}
	}
	return parts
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
				if o.p.Translation() || !isProbeName(string(value)) {
					return errors.New("macro in __has_include or __has_embed")
				}
				if o.probes == nil {
					o.probes = map[string]bool{}
				}
				o.probes[string(key)] = true
				continue
			}
			o.define(string(key), string(value))
		case "if", "elif":
			o.conditions = append(o.conditions, condition{string(rest), dir, system})
			o.macroBytes += len(rest) + 1
			// Bind each probe to its own operand, even between comparisons.
			if !bytes.Contains(rest, []byte("__has_")) {
				continue
			}
			probes := hasLiteral.FindAllSubmatch(rest, -1)
			if len(hasAny.FindAll(rest, -1)) != len(probes)+len(hasGuard.FindAll(rest, -1)) {
				return errors.New("macro in __has_include or __has_embed")
			}
			for _, m := range probes {
				if err := o.probed(string(m[1])+string(m[2]), len(m[2]) != 0, dir); err != nil {
					return err
				}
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
