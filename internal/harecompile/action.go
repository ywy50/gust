// Package harecompile describes the two portable stages of a Hare module build.
package harecompile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"gust/internal/repro"
	"gust/internal/store"
)

const Version = "hare-x86_64-v1"

const maxFile = 64 << 20

var (
	errUnsupported = errors.New("unsupported Hare compiler invocation")
	nsPattern      = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*(::[a-zA-Z_][a-zA-Z0-9_]*)*$`)
	importPattern  = regexp.MustCompile(`^use[ \n\t]+(?:[A-Za-z_]\w*\s*=\s*)?([\w:]+?)(?:::(?:\*|\{[\w\s,]+\}))?\s*;`)
)

// Action contains no local directory names. The format fixes the target,
// output roles and flag order on both sides of the connection.
type Action struct {
	ToolID, Stage, Namespace, Epoch string
	Files                           []store.File
}

func key(prefix string, value any) string {
	data, _ := json.Marshal(value)
	return store.Sum(append([]byte(Version+prefix), data...))
}

func (a Action) Key() string { return key("-action", a) }

func (a Action) Validate(id string) error {
	if id != a.ToolID || !store.ValidHash(id) || store.Validate(a.Files) != nil || repro.ValidateSourceDateEpoch(a.Epoch) != nil {
		return errUnsupported
	}
	if a.Stage == "qbe" && a.Namespace == "" && len(a.Files) == 1 && a.Files[0].Path == "input.ssa" && a.Files[0].Size <= maxFile {
		return nil
	}
	if a.Stage != "harec" || (a.Namespace != "" && !nsPattern.MatchString(a.Namespace)) || !strings.HasPrefix(a.Files[0].Path, "src/") {
		return errUnsupported
	}
	for _, f := range a.Files {
		td := strings.TrimPrefix(f.Path, "td/")
		if f.Size > maxFile || !(strings.HasPrefix(f.Path, "src/") && strings.HasSuffix(f.Path, ".ha") && safe(f.Path) || td != f.Path && nsPattern.MatchString(td)) {
			return errUnsupported
		}
	}
	return nil
}

func safe(s string) bool {
	return !strings.ContainsAny(s, "\x00\r\n\"\\") && filepath.Clean(s) == s
}

func (a Action) roles() []string {
	if a.Stage == "qbe" {
		return []string{"module.s"}
	}
	return []string{"module.ssa", "types.td"}
}

func (a Action) CheckResult(r store.Result) error {
	roles := a.roles()
	if store.Validate(r.Files) != nil || len(r.Reply) != 0 || len(r.Files) != len(roles) {
		return errUnsupported
	}
	for i, f := range r.Files {
		if f.Path != roles[i] || f.Exec || f.Size > maxFile {
			return errUnsupported
		}
	}
	return nil
}

// Only imports at the beginning of a subunit can read typedef files.
// Trailing declarations, comments and literal strings are not dependency hints.
func imports(data []byte) ([]string, error) {
	var modules []string
	for {
		data = bytes.TrimLeft(data, " \t\n")
		if bytes.HasPrefix(data, []byte("//")) {
			_, data, _ = bytes.Cut(data, []byte("\n"))
			continue
		}
		if !bytes.HasPrefix(data, []byte("use")) {
			return modules, nil
		}
		m := importPattern.FindSubmatch(data)
		if m == nil || !nsPattern.Match(m[1]) {
			return nil, errUnsupported
		}
		modules = append(modules, string(m[1]))
		data = data[len(m[0]):]
	}
}

// Plan is local only. Upload maps the wire hashes to verified client files.
type Plan struct {
	Action
	Upload   []store.File
	SSA      store.File // exact frontend output, including client debug paths
	original []store.File
	outputs  []string
	debug    map[string]string
}

func read(path string) ([]byte, error) {
	data, _, err := readInput(path)
	return data, err
}

func readInput(path string) ([]byte, bool, error) {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > maxFile {
		return nil, false, errUnsupported
	}
	data, err := os.ReadFile(path)
	return data, st.Mode()&0111 != 0, err
}

func file(name string, data []byte) store.File {
	return store.File{Path: name, Hash: store.Sum(data), Size: int64(len(data))}
}

func (p *Plan) add(path, name string) ([]byte, error) {
	if !filepath.IsAbs(path) || !safe(path) {
		return nil, errUnsupported
	}
	data, exec, err := readInput(path)
	if err != nil {
		return nil, err
	}
	f := file(strings.TrimPrefix(path, "/"), data)
	f.Exec = exec
	p.original = append(p.original, f)
	p.Upload = append(p.Upload, f)
	f.Path = name
	p.Files = append(p.Files, f)
	return data, nil
}

func (p *Plan) frontend(args, env []string) error {
	if len(args) >= 2 && args[0] == "-N" {
		p.Namespace, args = args[1], args[2:]
	}
	if len(args) < 7 || args[0] != "-M" || args[2] != "-o" || args[4] != "-t" ||
		!strings.HasSuffix(args[1], "/") || !strings.HasSuffix(args[3], ".ssa.tmp") || args[5] != strings.TrimSuffix(args[3], ".tmp")+".td.tmp" {
		return errUnsupported
	}
	p.outputs = []string{args[3], args[5]}
	tds := map[string]string{}
	for _, entry := range env {
		if value, ok := strings.CutPrefix(entry, "HARE_TD_"); ok {
			name, path, _ := strings.Cut(value, "=")
			tds[name] = path
		}
	}
	var queue []string
	for _, path := range args[6:] {
		rel, ok := strings.CutPrefix(path, args[1])
		if !ok {
			return errUnsupported
		}
		name := "src/" + rel
		p.debug["/"+name] = path
		data, err := p.add(path, name)
		if err != nil {
			return err
		}
		deps, err := imports(data)
		if err != nil {
			return err
		}
		queue = append(queue, deps...)
	}
	seen := map[string]bool{}
	for i := 0; i < len(queue); i++ {
		name := queue[i]
		if seen[name] {
			continue
		}
		seen[name] = true
		path := tds[name]
		data, err := p.add(path, "td/"+name)
		if err != nil || filepath.Base(path) != p.Files[len(p.Files)-1].Hash+".td" {
			return errors.New("missing or changed Hare typedef")
		}
		deps, err := imports(data)
		if err != nil {
			return err
		}
		queue = append(queue, deps...)
	}
	return nil
}

func (p *Plan) backend(s *store.Store, args []string, expectedSSA string) error {
	if len(args) != 3 || args[0] != "-o" || !strings.HasSuffix(args[1], ".s.tmp") || !strings.HasSuffix(args[2], ".ssa") {
		return errUnsupported
	}
	p.outputs = []string{args[1]}
	data, err := p.add(args[2], "input.ssa")
	if err != nil {
		return err
	}
	if p.original[0].Hash != expectedSSA {
		return errors.New("Hare SSA changed after compilation")
	}
	// QBE emits a numbered .file for each unique dbgfile. Preserve identity
	// and order without copying absolute debug paths into the worker store.
	names := map[string]string{}
	normalized, err := rewrite(data, "dbgfile", func(path string) string {
		if names[path] == "" {
			name := "/debug/" + strconv.Itoa(len(names))
			names[path], p.debug[name] = name, path
		}
		return names[path]
	})
	if err != nil {
		return err
	}
	f := file("input.ssa", normalized)
	f.Exec = p.Files[0].Exec
	if err := s.Put(f, bytes.NewReader(normalized)); err != nil {
		return err
	}
	p.Files[0] = f
	f.Path = strings.TrimPrefix(s.Blob(f.Hash), "/")
	p.Upload[0] = f
	return nil
}

func Prepare(s *store.Store, id, stage string, args, env []string, expectedSSA string) (*Plan, error) {
	p := &Plan{Action: Action{ToolID: id, Stage: stage}, debug: map[string]string{}}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		if k == "SOURCE_DATE_EPOCH" {
			if _, err := repro.ParseSourceDateEpoch(v); err != nil {
				return nil, err
			}
			p.Epoch = v
		}
	}
	var err error
	switch {
	case stage == "harec" && len(args) >= 2 && args[0] == "-a" && args[1] == "x86_64":
		err = p.frontend(args[2:], env)
	case stage == "qbe" && len(args) >= 2 && args[0] == "-t" && args[1] == "amd64_sysv":
		err = p.backend(s, args[2:], expectedSSA)
	default:
		err = errUnsupported
	}
	if err != nil {
		return nil, err
	}
	for _, out := range p.outputs {
		if !filepath.IsAbs(out) || !safe(out) {
			return nil, errUnsupported
		}
	}
	return p, p.Validate(id)
}

func (p *Plan) Verify() error {
	for _, f := range p.original {
		data, exec, err := readInput("/" + f.Path)
		got := file(f.Path, data)
		got.Exec = exec
		if err != nil || got != f {
			return errors.New("Hare input changed")
		}
	}
	return nil
}

// Rewrite only complete directives. Runtime strings, literal data and
// comments can contain the same bytes as a file name.
func rewrite(data []byte, directive string, rename func(string) string) ([]byte, error) {
	var buf bytes.Buffer
	for line := range bytes.SplitAfterSeq(data, []byte("\n")) {
		if !bytes.HasPrefix(line, []byte(directive+" ")) {
			buf.Write(line)
			continue
		}
		prefix, rest, ok := strings.Cut(string(line), "\"")
		path, tail, end := strings.Cut(rest, "\"")
		if !ok || !end || tail != "\n" || !(path == "<unknown>" || filepath.IsAbs(path) && safe(path)) {
			return nil, errUnsupported
		}
		if path != "<unknown>" {
			newPath := rename(path)
			if newPath == "" {
				return nil, errUnsupported
			}
			path = newPath
		}
		fmt.Fprintf(&buf, "%s\"%s\"\n", prefix, path)
	}
	return buf.Bytes(), nil
}

func (p *Plan) convert(data []byte, local bool) ([]byte, error) {
	directive := "dbgfile"
	if p.Stage == "qbe" {
		directive = ".file"
	}
	names := p.debug
	if !local {
		names = make(map[string]string, len(p.debug))
		for portable, original := range p.debug {
			names[original] = portable
		}
	}
	return rewrite(data, directive, func(name string) string { return names[name] })
}

func (p *Plan) Record(s *store.Store) (store.Result, error) {
	var r store.Result
	for i, role := range p.roles() {
		data, err := read(p.outputs[i])
		if err == nil && i == 0 {
			if p.Stage == "harec" {
				p.SSA = file(strings.TrimSuffix(p.outputs[0], ".tmp"), data)
			}
			data, err = p.convert(data, false)
		}
		if err != nil {
			return r, err
		}
		f := file(role, data)
		if err := s.Put(f, bytes.NewReader(data)); err != nil {
			return r, err
		}
		r.Files = append(r.Files, f)
	}
	return r, p.CheckResult(r)
}

func (p *Plan) Install(s *store.Store, r store.Result) error {
	if err := p.CheckResult(r); err != nil {
		return err
	}
	output := make([][]byte, len(r.Files))
	for i, f := range r.Files {
		data, err := read(s.Blob(f.Hash))
		if err != nil || file(f.Path, data) != f {
			return store.ErrContent
		}
		if i == 0 {
			data, err = p.convert(data, true)
			if err != nil {
				return err
			}
		}
		output[i] = data
	}
	if err := p.Verify(); err != nil {
		return err
	}
	for i, path := range p.outputs {
		if err := store.Atomic(path, r.Files[i].Mode(), func(w io.Writer) error {
			_, err := w.Write(output[i])
			return err
		}); err != nil {
			return err
		}
	}
	if p.Stage == "harec" {
		p.SSA = file(strings.TrimSuffix(p.outputs[0], ".tmp"), output[0])
	}
	return nil
}
