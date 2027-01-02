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

var errOutputName = errors.New("output name becomes part of the file")

// Windows embeds PDB/DLL basenames inside binaries/import libs. Apple signatures
// and install names contain the whole filename. Key the requested name (keeping
// caller dir private) and preserve p.Name for import-lib naming.
func (p *Plan) prepareOutput() error {
	if p.Listen || p.Output == "" {
		return nil
	}
	switch p.Args[0] {
	case "build-exe", "test":
	case "build-lib":
		if !slices.Contains(p.Args, "-dynamic") {
			return nil
		}
	default:
		return nil
	}
	i := slices.Index(p.Args, "-target")
	if i < 0 || i+1 >= len(p.Args) {
		return nil
	}
	target := p.Args[i+1]
	apple := slices.ContainsFunc([]string{"-macos", "-maccatalyst", "-ios", "-tvos", "-watchos", "-visionos", "-driverkit"},
		func(system string) bool { return strings.Contains(target, system) })
	name := filepath.Base(p.Output)
	switch {
	case apple && p.Args[0] == "build-lib":
		stem, library := strings.CutPrefix(name, "lib")
		stem, dylib := strings.CutSuffix(stem, ".dylib")
		if !library || !dylib {
			return errOutputName
		}
		name = stem
	case apple:
	case strings.Contains(target, "-windows"):
		name = strings.TrimSuffix(name, filepath.Ext(name))
	default:
		return nil
	}
	if safePath(name) && !strings.HasPrefix(name, "-") {
		p.Args = append(p.Args, "--name", name)
	} else if apple {
		return errOutputName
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
