package zig

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gust/internal/store"
)

var errOutputName = errors.New("the file contains its output name")

// Some files contain their output name. Windows binaries and import libraries
// name their PDB and DLL, so ask Zig for the requested stem. It becomes part of
// the key, keeps the caller's directory private and leaves p.Name for the
// import library. Elsewhere --name would also reorder the program's functions,
// so only the default name gives the bytes of plain Zig.
func (p *Plan) prepareOutput(version string) error {
	i := slices.Index(p.Args, "-target")
	if p.Listen || p.Output == "" || i < 0 || i+1 >= len(p.Args) {
		return nil
	}
	target := p.Args[i+1]
	apple := slices.ContainsFunc([]string{"-macos", "-maccatalyst", "-ios", "-tvos", "-watchos", "-visionos", "-driverkit"},
		func(system string) bool { return strings.Contains(target, system) })
	base := filepath.Base(p.Output)
	switch p.Args[0] {
	case "build-exe", "test":
		name := p.Name
		if p.Args[0] == "test" && !slices.Contains(p.Args, "--name") {
			name = "test"
		}
		if apple && base != name {
			return errOutputName // In the signature.
		}
	case "build-lib":
		if !slices.Contains(p.Args, "-dynamic") {
			if strings.HasPrefix(version, "0.16.") && base != "lib"+p.Name+".a" && base != p.Name+".lib" {
				return errOutputName // In the label of the archive's member.
			}
			return nil
		}
		if apple {
			return errOutputName // The install name is the whole path.
		}
	default:
		return nil
	}
	if !strings.Contains(target, "-windows") {
		return nil
	}
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	if safePath(stem) && !strings.HasPrefix(stem, "-") {
		p.Args = append(p.Args, "--name", stem)
	}
	return nil
}

// Publish returns the digest-dir filename (direct compiles copy outputs; build graphs let Zig install).
func (p Plan) Publish(s *store.Store, files []store.File) (string, error) {
	if err := store.Validate(files); err != nil {
		return "", err
	}
	original := p.Name
	if n := len(p.Args); n >= 2 && p.Args[n-2] == "--name" {
		p.Name = p.Args[n-1]
	}
	primary, err := p.Primary(files)
	if err != nil {
		return "", err
	}
	output := p.Output
	if output == "" {
		if p.Run || p.Args[0] == "test" {
			return primary.Path, nil
		}
		output = primary.Path
	}
	if strings.HasSuffix(output, "/") || slices.Contains(strings.Split(output, "/"), "..") {
		return "", errors.New("non-local output")
	}
	rel, err := filepath.Rel(p.Dir, abs(p.Dir, output))
	if err != nil || !safePath(rel) {
		return "", errors.New("non-local or private output")
	}
	name := filepath.Base(rel)
	ext := filepath.Ext(primary.Path)
	stem := strings.TrimSuffix(primary.Path, ext)
	dll := ext == ".dll" && p.Args[0] == "build-lib"
	if dll && name != primary.Path {
		return "", errors.New("DLL name differs from import library")
	}
	var publish []store.File
	for _, f := range files {
		switch {
		case f.Path == primary.Path:
			continue
		case f.Path == p.Name+"_zcu.o" || f.Path == p.Name+"_zcu.obj":
			continue
		case (dll || ext == ".exe") && f.Path == stem+".pdb":
			if strings.TrimSuffix(name, filepath.Ext(name)) != stem {
				return "", errors.New("PDB name differs from executable")
			}
		case dll && f.Path == stem+".lib":
			f.Path = original + ".lib"
		default:
			return "", fmt.Errorf("unrecognized compiler companion %q", f.Path)
		}
		publish = append(publish, f)
	}
	out := primary
	out.Path = name
	publish = append(publish, out)
	if err := installOutputs(s, filepath.Dir(abs(p.Dir, rel)), publish); err != nil {
		return "", err
	}
	return primary.Path, nil
}

// Check the entire batch before replacing anything. Keep verified copies on
// the destination filesystem and rename companions before the primary file.
func installOutputs(s *store.Store, dir string, files []store.File) error {
	if err := store.Validate(files); err != nil {
		return err
	}
	if real, err := filepath.EvalSymlinks(dir); err != nil || real != dir {
		return errors.New("missing or symlinked output directory")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, f := range files {
		if filepath.Base(f.Path) != f.Path || !safePath(f.Path) {
			return errors.New("invalid output filename")
		}
		st, err := root.Lstat(f.Path)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if err == nil && !st.Mode().IsRegular() {
			return errors.New("special output file")
		}
	}
	tmp, err := os.MkdirTemp(dir, ".gust-publish-*")
	if err != nil {
		return err
	}
	defer root.RemoveAll(filepath.Base(tmp))
	for _, f := range files {
		if err := s.Install(f, filepath.Join(tmp, f.Path)); err != nil {
			return err
		}
	}
	for _, f := range files {
		if err := root.Rename(filepath.Join(filepath.Base(tmp), f.Path), f.Path); err != nil {
			return err
		}
	}
	return nil
}
