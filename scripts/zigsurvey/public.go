package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Updates require reviewing the build files and refreshing both archive
// digests and the Zig dependency identity. Build scripts never run at fetch.
type pin struct {
	name, revision, buildSHA   string
	source, sourceSHA, zigHash string
	version                    string
	flags                      []string
}

var pins = []pin{
	{"capstone", "d4e27853155e7b52605100aa4b63ad7865cceffc", "8b25eea711bac6d2a6b27e23701c5e92856ef77d78603dbd30f760eb192805d1",
		"https://codeload.github.com/capstone-engine/capstone/tar.gz/refs/tags/6.0.0-Alpha11", "635bc456097c3cfe69da28bfeb196a5e1d0b7631accb2ddaf7cd00cb587957bb", "N-V-__8AAGSR-wXE6Il6wd99ZTYMdfedaJwwFv_BJX9E4TqP",
		"0.16.0", []string{"-Doptimize=ReleaseSmall", "-Dstrip=true", "-Dsupport-only-target-arch=true"}},
	{"gifsicle", "76e9f4c4ecbc37bc1d42be91be6d2e571249ade9", "0adfc8ede82b7a4169d85f1a714cbcf1014bfeb7d3c5051fca83622afde389ed",
		"https://codeload.github.com/kohler/gifsicle/tar.gz/refs/tags/v1.98", "046bb3f5e67f3324afff759db443229726c4d51ec64e761aceb1431b10423859", "N-V-__8AAPhEFAAxaEfGcIymO1aAhIg-V1-9Qly6ZrDHUkok",
		"0.16.0", []string{"-Doptimize=ReleaseSmall"}},
	{"libexpat", "bc1c381c6c175e2e506b6a1c3c23e01d0795fb66", "f26a08a03253eda1257f67008748e004987c6c8214c621f1eeea1c335007f225",
		"git+https://github.com/libexpat/libexpat.git?ref=R_2_9_0#a76b1174c1ea52abb639a4c69d52b630a8a106a2", "", "N-V-__8AACC_IAjps5kqDDGfMj1QivQ1ve947H52K7D3PHsX",
		"0.16.0", []string{"examples", "-Doptimize=ReleaseSmall", "-Dstrip=true"}},
	{"libffi", "83c3b263ce55d3c05eebcced8c8d09d83b84c706", "8b623071f84adc27f0c7ab0db4b21923bf36b1e4caa80ee03a3313ef26e4b440",
		"https://github.com/libffi/libffi/releases/download/v3.5.2/libffi-3.5.2.tar.gz", "f3a3082a23b37c293a4fcd1053147b371f2ff91fa7ea1b2a52e335676bac82dc", "N-V-__8AAFDiVQA3Q01T64sEaf0mSRyePtaGEqV9gZ37pSti",
		"0.17.1", []string{"-Doptimize=small", "-Dstrip=true"}},
}

func fetchCommand(ctx context.Context, dir, exe string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "PATH=/usr/bin:/bin", "LC_ALL=C"}
	cmd.WaitDelay = 3 * time.Second
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%s: %w\n%s", filepath.Base(exe), err, out)
	}
	return strings.TrimSpace(string(out)), nil
}

func download(ctx context.Context, dir, url, path, want string) error {
	if _, err := fetchCommand(ctx, dir, "curl", "-qfsSL", "--proto", "=https", "--max-time", "120", "--max-filesize", "134217728", "--retry", "2", "-o", path, url); err != nil {
		return err
	}
	f, err := os.Open(filepath.Join(dir, path))
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != want {
		return fmt.Errorf("SHA-256 mismatch for %s", url)
	}
	return nil
}

func (p pin) fetch(ctx context.Context, dir, zig16 string) error {
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	url := "https://codeload.github.com/allyourcodebase/" + p.name + "/tar.gz/" + p.revision
	if err := download(ctx, dir, url, "build.tar.gz", p.buildSHA); err != nil {
		return err
	}
	if _, err := fetchCommand(ctx, dir, "tar", "--strip-components=1", "-xzf", "build.tar.gz"); err != nil {
		return err
	}
	source := p.source
	if !strings.HasPrefix(source, "git+") {
		if err := download(ctx, dir, source, "source.tar.gz", p.sourceSHA); err != nil {
			return err
		}
		source = "./source.tar.gz"
	}
	// Zig 0.16 fetch materializes zig-pkg for both supported build runners.
	hash, err := fetchCommand(ctx, dir, zig16, "fetch", source)
	if err != nil {
		return err
	}
	if hash != p.zigHash {
		return fmt.Errorf("dependency hash mismatch: %q", hash)
	}
	for _, name := range []string{"build.tar.gz", "source.tar.gz", ".cache"} {
		if err := os.RemoveAll(filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	return nil
}

func (o options) publicProjects(ctx context.Context, root string) ([]project, error) {
	compilers := map[string]string{}
	for _, item := range []struct{ version, name string }{{"0.16.0", o.zig16}, {"0.17.1", o.zig}} {
		z, err := executable(item.name)
		if err != nil {
			return nil, err
		}
		version, err := fetchCommand(ctx, root, z, "version")
		if err != nil {
			return nil, err
		}
		if version != item.version {
			return nil, fmt.Errorf("expected Zig %s, found %s", item.version, version)
		}
		compilers[item.version] = z
	}
	var projects []project
	for _, p := range pins {
		dir := filepath.Join(root, p.name)
		if err := p.fetch(ctx, dir, compilers["0.16.0"]); err != nil {
			return nil, fmt.Errorf("fetch %s: %w", p.name, err)
		}
		library := map[string]string{"capstone": "libcapstone.so", "gifsicle": "libgifsicle.so.1", "libexpat": "libexpat.so"}[p.name]
		projects = append(projects, project{p.name, dir, compilers[p.version], append([]string{"-Dlinkage=dynamic"}, p.flags...), library})
	}
	return projects, nil
}
