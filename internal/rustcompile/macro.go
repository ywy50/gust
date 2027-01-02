package rustcompile

import (
	"bytes"
	"context"
	"debug/elf"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

var errMacroInputs = errors.New("procedural macro inputs require local rustc")

// The coordinator owns the opt-in. Neither a crate nor a build script can
// grant permission by changing the environment of a compiler request.
func hermeticConsumer(parent map[string]string, pkg string) bool {
	for name := range strings.SplitSeq(parent["GUST_RUST_HERMETIC_PACKAGES"], ",") {
		if pkg != "" && pkg != "*" && strings.TrimSpace(name) == pkg {
			return true
		}
	}
	return false
}

func (t Tool) checkMacroLibraries(paths []string, allowed bool) error {
	// Dependency scans can discover a library absent from --extern.
	if !allowed {
		return errMacroInputs
	}
	slices.Sort(paths)
	for _, path := range slices.Compact(paths) {
		f, err := elf.Open(path)
		if err != nil {
			return errors.New("could not inspect Rust macro library")
		}
		libs, err := f.ImportedLibraries()
		f.Close()
		if err != nil {
			return errors.New("could not resolve Rust macro runtime")
		}
		for _, name := range libs {
			if !slices.ContainsFunc(t.Runtime, func(lib Library) bool { return lib.Name == name }) {
				return errors.New("procedural macro requires an additional runtime library")
			}
		}
	}
	return nil
}

// Cargo-owned values are necessary for macros that use std::env directly.
// The dependency report still checks the exact subset rustc observed.
func macroEnvironment(reads []Variable, request, parent map[string]string) []Variable {
	values := slices.Clone(reads)
	for name, value := range request {
		if initial, ok := parent[name]; ok && initial == value {
			continue
		}
		v := Variable{Name: name, Value: &value}
		if name == "CARGO_MAKEFLAGS" || name == "MAKEFLAGS" || !validVariable(v) ||
			slices.ContainsFunc(reads, func(r Variable) bool { return r.Name == name }) {
			continue
		}
		if _, err := compileEnvironment([]Variable{v}, request, parent); err == nil {
			values = append(values, v)
		}
	}
	slices.SortFunc(values, func(a, b Variable) int { return strings.Compare(a.Name, b.Name) })
	return values
}

// Registry packages have already been filtered by their published package
// manifests. In checkouts, use Git's working-tree inventory when available,
// and exclude nested packages and local build state.
func macroPackage(ctx context.Context, dir string) ([]string, string, error) {
	manifest := filepath.Join(dir, "Cargo.toml")
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "ls-files", "-z", "--cached", "--others", "--exclude-standard", "--", ".")
	cmd.Dir = dir
	cmd.Env = []string{"PATH=/usr/bin:/bin", "GIT_OPTIONAL_LOCKS=0", "GIT_CONFIG_NOSYSTEM=1", "LC_ALL=C"}
	output, err := cmd.Output()
	var tracked map[string]bool
	inventory := strings.Split(string(output), "\x00")
	if err == nil && slices.Contains(inventory, "Cargo.toml") {
		tracked = make(map[string]bool, len(inventory))
		for _, rel := range inventory {
			tracked[filepath.Join(dir, rel)] = true
		}
	}
	var files []string
	err = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || path == dir {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == "target" || strings.HasPrefix(entry.Name(), ".") {
				return filepath.SkipDir
			}
			if _, err := os.Stat(filepath.Join(path, "Cargo.toml")); err == nil {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(entry.Name(), ".") || tracked != nil && !tracked[path] {
			return nil
		}
		if !entry.Type().IsRegular() {
			return errors.New("unverified Cargo package file")
		}
		files = append(files, path)
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	if !slices.Contains(files, manifest) {
		return nil, "", errors.New("missing Cargo package manifest")
	}
	workspace := workspaceManifest(dir)
	if workspace != "" {
		files = append(files, workspace)
	}
	slices.Sort(files)
	return slices.Compact(files), workspace, nil
}

func workspaceManifest(dir string) string {
	for parent := filepath.Dir(dir); parent != "/"; parent = filepath.Dir(parent) {
		path := filepath.Join(parent, "Cargo.toml")
		if data, err := os.ReadFile(path); err == nil && bytes.Contains(data, []byte("[workspace]")) {
			return path
		}
	}
	return ""
}
