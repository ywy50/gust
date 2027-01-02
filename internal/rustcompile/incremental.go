package rustcompile

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Incremental reports whether Cargo asked for incremental compilation.
func (p Invocation) Incremental() bool { return p.incremental != "" }

// ProfileDir names Cargo's output directory for the profile, such as debug.
func (p Invocation) ProfileDir() string { return filepath.Base(filepath.Dir(p.incremental)) }

func (p Invocation) holdsState(path string) bool {
	return p.incremental != "" && (path == p.incremental || below(path, p.incremental))
}

func withoutIncremental(args []string) []string {
	var kept []string
	for i := 0; i < len(args); i++ {
		if args[i] == "-C" && i+1 < len(args) && strings.HasPrefix(args[i+1], "incremental=") {
			i++
		} else if !strings.HasPrefix(args[i], "-C=incremental=") {
			kept = append(kept, args[i])
		}
	}
	return kept
}

// Built reports whether this compiler job already ran in the target
// directory. rustc writes the dependency file even when a compilation fails.
func (p Invocation) Built() bool {
	_, err := os.Lstat(filepath.Join(p.OutDir, p.outputNames()[0]))
	return !errors.Is(err, fs.ErrNotExist)
}

// HasState reports whether rustc could reuse an earlier compilation of a crate
// with this name. Like rustc, it ignores unfinished sessions, sessions without
// a dependency graph and those of another compiler version. Anything it cannot
// read or does not recognize counts as state.
//
// The directory name also ends in a hash of the crate's metadata, which Gust
// does not compute. Cargo check, tests and all build scripts therefore share
// an answer with the crate of that name. Built tells them apart before a first
// build.
func (p Invocation) HasState(t Tool) bool {
	crates, err := os.ReadDir(p.incremental)
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist)
	}
	for _, crate := range crates {
		if !strings.HasPrefix(crate.Name(), p.Name+"-") {
			continue
		}
		dir := filepath.Join(p.incremental, crate.Name())
		sessions, err := os.ReadDir(dir)
		if err != nil {
			return true
		}
		for _, session := range sessions {
			name := session.Name()
			if strings.HasPrefix(name, "s-") && !strings.HasSuffix(name, "-working") && !strings.HasSuffix(name, ".lock") &&
				usableState(filepath.Join(dir, name, "dep-graph.bin"), t.version) {
				return true
			}
		}
	}
	return false
}

// usableState reads the header of rustc's state files: a magic number, the
// format version 0 in two bytes, then the length and text of its version. Only
// another version in this known format proves that rustc ignores the file. A
// local result is stored as if it had started empty, so doubt means state.
func usableState(path, version string) bool {
	f, err := os.Open(path)
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist)
	}
	defer f.Close()
	header := make([]byte, 7)
	if _, err := io.ReadFull(f, header); err != nil || string(header[:6]) != "RSIC\x00\x00" {
		return true
	}
	text := make([]byte, header[6])
	if _, err := io.ReadFull(f, text); err != nil {
		return true
	}
	return string(text) == version
}

// RemoveTemporary deletes what a stopped rustc left beside its outputs. Cargo
// can keep the files of many crates in one directory, so only names that
// belong to this crate alone are safe there.
func (p Invocation) RemoveTemporary() {
	patterns := []string{p.Name + p.suffix + ".*.rcgu.o"}
	if filepath.Base(p.OutDir) == "out" { // this crate's own directory
		patterns = append(patterns, "rmeta??????")
	}
	for _, pattern := range patterns {
		paths, _ := filepath.Glob(filepath.Join(p.OutDir, pattern))
		for _, path := range paths {
			_ = os.RemoveAll(path)
		}
	}
}
