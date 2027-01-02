package rustcompile

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"gust/internal/store"
)

// sentContents is how much of a macro consumer's package a worker gets without
// being asked. Manifests and templates fit. Larger data rarely matters.
const sentContents = 1 << 20

// ErrRead means that a macro opened a file whose contents the worker lacks.
var ErrRead = errors.New("a macro read")

// ReadError names the file, relative to the package.
type ReadError struct{ Name string }

func (e *ReadError) Error() string { return ErrRead.Error() + " " + e.Name }
func (e *ReadError) Unwrap() error { return ErrRead }

// Unsent is a package file that the worker shows with its name and size only.
type Unsent struct {
	Path string
	Size int64
}

// withhold keeps the smallest package files and everything in needed. A macro
// may read the others, and then the worker rejects the compilation.
func withhold(pkg, needed []string, dir, out string) (sent []string, unsent []Unsent, err error) {
	var optional []Unsent
	for _, path := range pkg {
		if slices.Contains(needed, path) || !below(path, dir) || below(path, out) {
			sent = append(sent, path)
			continue
		}
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			return nil, nil, errors.New("Rust input is not a regular file")
		}
		if !sandboxPath(path) { // such as a name with a space
			unsent = append(unsent, Unsent{path, info.Size()})
			continue
		}
		optional = append(optional, Unsent{path, info.Size()})
	}
	slices.SortFunc(optional, func(a, b Unsent) int {
		return cmp.Or(cmp.Compare(a.Size, b.Size), strings.Compare(a.Path, b.Path))
	})
	var total int64
	for _, f := range optional {
		if total += f.Size; total <= sentContents {
			sent = append(sent, f.Path)
		} else {
			unsent = append(unsent, f)
		}
	}
	slices.Sort(sent)
	slices.SortFunc(unsent, func(a, b Unsent) int { return strings.Compare(a.Path, b.Path) })
	return sent, unsent, nil
}

func (a Action) validUnsent(p Invocation) bool {
	if len(a.Unsent) > store.MaxFiles {
		return false
	}
	files := make(map[string]bool, len(a.Files))
	for _, f := range a.Files {
		files["/"+f.Path] = true
	}
	last := ""
	for _, f := range a.Unsent {
		if f.Path <= last || f.Size < 0 || filepath.Clean(f.Path) != f.Path ||
			strings.ContainsAny(f.Path, "\\\t\r\n\x00") || !utf8.ValidString(f.Path) || !below(f.Path, a.PackageDir) || privateInput(f.Path) ||
			below(f.Path, p.OutDir) || p.holdsState(f.Path) || files[f.Path] {
			return false
		}
		last = f.Path
	}
	return true
}

func (a Action) verifyUnsent() error {
	for _, f := range a.Unsent {
		info, err := os.Lstat(f.Path)
		if err != nil || !info.Mode().IsRegular() || info.Size() != f.Size {
			return errors.New("Rust package file changed")
		}
	}
	return nil
}

// WithContents describes the same compilation with every package file sent.
func (a Action) WithContents() (Action, error) {
	sizes := inputSizes{dir: a.PackageDir}
	for _, f := range a.Files {
		sizes.add("/"+f.Path, f.Size)
	}
	for _, f := range a.Unsent {
		sizes.add(f.Path, f.Size)
	}
	if err := sizes.check(); err != nil {
		return a, err
	}
	if err := a.verifyUnsent(); err != nil {
		return a, err
	}
	a.Files, a.PackageFiles = slices.Clone(a.Files), slices.Clone(a.PackageFiles)
	for _, f := range a.Unsent {
		described, err := store.Describe(f.Path, strings.TrimPrefix(f.Path, "/"))
		if err != nil {
			return a, err
		}
		a.Files = append(a.Files, described)
		a.PackageFiles = append(a.PackageFiles, f.Path)
	}
	slices.SortFunc(a.Files, func(x, y store.File) int { return strings.Compare(x.Path, y.Path) })
	slices.Sort(a.PackageFiles)
	a.Unsent = nil
	_, err := a.Validate()
	return a, err
}

// readKey stays the same when sources or file sizes change. Another set of
// large files gives the macros a new chance to do without them.
func (a Action) readKey() string {
	p, _ := Parse(a.Args)
	parts := []string{"gust-rust-read-v1", a.PackageDir, p.Name, p.kind, a.ToolID}
	for _, f := range a.Unsent {
		parts = append(parts, f.Path)
	}
	return store.Sum([]byte(strings.Join(parts, "\x00")))
}

type readRecord struct{ Name, Action string }

// RememberRead records that the macros of this crate open unsent files. An
// outdated record only sends more than necessary.
func (a Action) RememberRead(s *store.Store, name string) error {
	data, err := json.Marshal(readRecord{name, a.Key()})
	if err != nil {
		return err
	}
	f, err := putText(s, "read", string(data))
	if err != nil {
		return err
	}
	return s.Save(a.readKey(), store.Result{Reply: data, Files: []store.File{f}})
}

// KnownRead names the file from RememberRead. Same means that nothing has
// changed since, so the macro would open it again.
func (a Action) KnownRead(s *store.Store) (name string, same, ok bool) {
	if len(a.Unsent) == 0 {
		return "", false, false
	}
	var r readRecord
	result, ok := s.Lookup(a.readKey())
	if !ok || json.Unmarshal(result.Reply, &r) != nil {
		return "", false, false
	}
	return r.Name, r.Action == a.Key(), true
}

// showUnsent creates empty files of the right size and watches for a macro
// that opens one. Existence, names and sizes are true and need no report.
func (a Action) showUnsent(root string) (*openWatch, error) {
	names := make(map[string]string, len(a.Unsent))
	for _, f := range a.Unsent {
		path := filepath.Join(root, f.Path)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return nil, err
		}
		file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0666)
		if err != nil {
			return nil, err
		}
		if err := errors.Join(file.Truncate(f.Size), file.Close()); err != nil {
			return nil, err
		}
		names[path], _ = filepath.Rel(a.PackageDir, f.Path)
	}
	w, err := watchOpens(names)
	if err != nil {
		return nil, fmt.Errorf("worker cannot watch unsent package files: %w", err)
	}
	return w, nil
}
