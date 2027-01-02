// Package gocompile relocates Go's package tools without changing Go's graph.
package gocompile

import (
	"bytes"
	"debug/elf"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gust/internal/compiler"
	"gust/internal/repro"
	"gust/internal/store"
)

const Version = "go-package-v1"

var ErrLocal = errors.New("unsupported Go package action")

// The wire sees only fixed tool names. Both files come from the driver's
// selected GOTOOLDIR, including automatic toolchain selection.
type Bundle []store.File

func (b Bundle) Key() string {
	data, _ := json.Marshal(b)
	return store.Sum(data)
}

func (b Bundle) Valid() bool {
	return len(b) == 2 && b[0].Path == "compile" && b[1].Path == "asm" &&
		b[0].Exec && b[1].Exec && store.Validate(b) == nil
}

type Tools struct {
	Bundle Bundle
	Local  []store.File
	info   []os.FileInfo
}

func Inspect(dir string) (*Tools, error) {
	t := new(Tools)
	for _, name := range []string{"compile", "asm"} {
		path := filepath.Join(dir, name)
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0 || !static(path) {
			return nil, errors.New("Go workers require static Linux amd64 tools")
		}
		f, err := store.Describe(path, name)
		if err != nil {
			return nil, err
		}
		t.Bundle = append(t.Bundle, f)
		f.Path = strings.TrimPrefix(path, "/")
		t.Local = append(t.Local, f)
		t.info = append(t.info, info)
	}
	return t, nil
}

func static(path string) bool {
	f, err := elf.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	return f.Machine == elf.EM_X86_64 && f.Class == elf.ELFCLASS64 && !slices.ContainsFunc(f.Progs, func(p *elf.Prog) bool { return p.Type == elf.PT_INTERP })
}

func (t *Tools) Unchanged() bool {
	for i, f := range t.Local {
		st, err := os.Stat("/" + f.Path)
		if err != nil || !compiler.SameFile(t.info[i], st) {
			return false
		}
	}
	return true
}

// Action has no client paths. The worker constructs the command from the
// admitted fields and can write only the requested files in /out.
type Action struct {
	ToolID, Tool, Package, Trim  string
	AMD64, Experiment, Epoch     string
	Language, BuildID, GoVersion string
	Concurrency                  int
	AssemblyHeader, GenSymabis   bool
	Imports, Embeds              string
	Files                        []store.File
}

func (a Action) Key() string {
	data, _ := json.Marshal(a)
	return store.Sum(append([]byte(Version+"\n"), data...))
}

var target = regexp.MustCompile(`^v[1-4]$`)
var experiments = regexp.MustCompile(`^[a-zA-Z0-9,]*$`)
var version = regexp.MustCompile(`^go1\.27([.][0-9]+)?([-+:,a-zA-Z0-9.]*)$`)

func (a Action) Validate(id string) error {
	if a.ToolID != id || !store.ValidHash(id) || (a.Tool != "compile" && a.Tool != "asm") ||
		!target.MatchString(a.AMD64) || !experiments.MatchString(a.Experiment) || repro.ValidateSourceDateEpoch(a.Epoch) != nil ||
		!logical(a.Package) || !logical(a.Trim) || a.Concurrency < 0 || a.Concurrency > 1024 ||
		(a.Tool == "compile" && (!version.MatchString(a.GoVersion) || a.GenSymabis)) ||
		(a.Tool == "asm" && a.AssemblyHeader) {
		return ErrLocal
	}
	if err := store.Validate(a.Files); err != nil {
		return err
	}
	return a.checkConfig()
}

// checkConfig rejects import and embed paths the planner would never emit.
// The worker writes these files into the sandbox; a host path would otherwise
// be a request to read undeclared worker files if isolation failed.
func (a Action) checkConfig() error {
	have := make(map[string]bool, len(a.Files))
	for _, f := range a.Files {
		if f.Exec {
			return ErrLocal
		}
		have[f.Path] = true
	}
	for line := range strings.SplitSeq(a.Imports, "\n") {
		if line == "" {
			continue
		}
		field, value, ok := strings.Cut(line, "=")
		kind, pkg, _ := strings.Cut(field, " ")
		if !ok || !logical(pkg) {
			return ErrLocal
		}
		switch kind {
		case "packagefile":
			name, ok := strings.CutPrefix(value, "/")
			if !ok || !stagedIndex(name, "exports/") || !have[name] {
				return ErrLocal
			}
		case "importmap":
			if !logical(value) {
				return ErrLocal
			}
		default:
			return ErrLocal
		}
	}
	if a.Embeds == "" {
		return nil
	}
	var embed struct {
		Patterns map[string][]string
		Files    map[string]string
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(a.Embeds)))
	dec.DisallowUnknownFields()
	if dec.Decode(&embed) != nil || len(embed.Files) == 0 {
		return ErrLocal
	}
	for key, value := range embed.Files {
		name, ok := strings.CutPrefix(value, "/")
		if !logical(key) || !ok || !stagedIndex(name, "embeds/") || !have[name] {
			return ErrLocal
		}
	}
	for key, patterns := range embed.Patterns {
		if !logical(key) {
			return ErrLocal
		}
		for _, pattern := range patterns {
			if pattern == "" || strings.ContainsAny(pattern, "\\\n\x00") {
				return ErrLocal
			}
		}
	}
	return nil
}

func stagedIndex(path, prefix string) bool {
	n, err := strconv.Atoi(strings.TrimPrefix(path, prefix))
	return err == nil && n >= 0 && path == prefix+strconv.Itoa(n)
}

func logical(path string) bool {
	return filepath.IsLocal(path) && filepath.Clean(path) == path && path != "." && !strings.ContainsAny(path, ";=\\\n\x00")
}

func (a Action) CheckResult(r store.Result) error {
	n := 1
	if a.AssemblyHeader {
		n++
	}
	if len(r.Reply) != 0 || len(r.Files) != n || store.Validate(r.Files) != nil ||
		r.Files[0].Path != "artifact" || r.Files[0].Exec || (!a.GenSymabis && r.Files[0].Size == 0) ||
		(n == 2 && (r.Files[1].Path != "go_asm.h" || r.Files[1].Exec)) {
		return errors.New("invalid Go package output")
	}
	return nil
}
