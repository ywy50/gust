package main

import (
	"context"
	"crypto/sha256"
	"errors"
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

// cPins are packages that compile C, C++ or assembly. Their own build.zig.zon
// pins each dependency by content, so the archive digest covers everything.
var cPins = []pin{
	{name: "zlib", revision: "c5e2c06ed3a36b9c20ed3b98967f90b451ce0448", buildSHA: "cff699c3913928dd5cf05194798802f6199b300fe2b0ac1350e58a3d144ee9d2", version: "0.16.0"},
	{name: "lz4", revision: "d855fdc3b504036c504c5c93cdd561c2f1def825", buildSHA: "ad883843f51f3f1939b7ba5b30cad14064e1e5b089f875f0a87b03ed46800b85", version: "0.17.1"},
	{name: "zstd", revision: "4ccb01e6fceae86fb9fe36c60b8a103cdc058155", buildSHA: "00d05fc3dd9aaa0a62cf4990616faf6a962362c7b126cbadca13f5185ea44dc9", version: "0.16.0"},
	{name: "libpng", revision: "a87c4b6284a826d53b0db5b52373edfdbce46639", buildSHA: "3dccd68676fb381b55498311c9d54fc273a0551d41c286a39138835b628ee7c2", version: "0.16.0"},
	{name: "libxml2", revision: "5df5e2832f9427aa3e587247fc9b1891549e8022", buildSHA: "05a62a02ef880b7f85e430eedb12d5ae59b218248cb97bd6a5184ca56717c801", version: "0.16.0"},
	{name: "mbedtls", revision: "55f2af148634945e9508a3a50de2ccfe65eb971f", buildSHA: "0e9df280660976962800590be03fa628ac12285e42752002a2e5eecb4000eb3e", version: "0.16.0"},
	{name: "freetype", revision: "4317b65493b7acf63b8c4e5e8818597aa50c39d0", buildSHA: "162612b824bed5c75b8856eb37f52432c47e52c522736ed4249c809a2816aec4", version: "0.16.0"},
	{name: "harfbuzz", revision: "f0ef449604b91b6c8114c9e45eb89c268c8b3513", buildSHA: "c7b39007626464df351fcae423036f85e86ac86dcfd4e0e2f20016f2e3849aee", version: "0.16.0"},
	{name: "bzip2", revision: "d7668d5ee5eb55489c35632ecf0b0107c7a77569", buildSHA: "ce15792dfe68e5c27d46c92392793ef48a20b9aedc8ea4502c7b8b0b3c13ad37", version: "0.16.0"},
	{name: "sqlite3", revision: "7a615f5af79009cd733e3480658586d9b0d28b35", buildSHA: "60b5b0772652a659f00bf74bc4ad9345dda73eb1f096b9c10384dd4355de8afa", version: "0.16.0"},
	{name: "curl", revision: "5184bb9ff29cb0878be7983734c6852602570ea5", buildSHA: "c3a6412d62a0a86c1fd6e8c9f60702cb286f2152c65fa317b6a4aaa8badaeac4", version: "0.17.1"},
	{name: "libuv", revision: "20d7e88ae35abcd0256dcbbe081064cbd4794bb3", buildSHA: "9d0ee27f97c561fe1c19a028cfddee2ce33989554fa15619af9dcbbec3d30cff", version: "0.16.0"},
	{name: "lua", revision: "5a5a4135cbb8991f27c01bce341fd93134dbecd1", buildSHA: "c7787d9a4a3c2ded5af558d829f743c7c9368318dc94c0c02a03c76e08df08bc", version: "0.16.0"},
	{name: "libarchive", revision: "86e2b96c5f0f55f5377396c43e0f872ea451a584", buildSHA: "fd79f15b2e3e56f9e2e8535904e5a9e8f59d8d7b50a7560b23feab4f845091a8", version: "0.16.0"},
	{name: "libgit2", revision: "5d33047de3b29c5495e7b2e2367048f1b2a437ee", buildSHA: "b74da270692ebd6a9f021978ffa32ec097f422a9d258fe8042fd8b6d134d8f6e", version: "0.16.0"},
	{name: "opus", revision: "bf3035fccc0864b70b6692a7e04555766dda3d60", buildSHA: "3b4b7720e9b62440d97556502c0d5be0705374de166bd89c21c579969a6acc41", version: "0.16.0"},
	{name: "openssl", revision: "6b318b447c8ff7529e3a2337a1df2a9b4816fee2", buildSHA: "5f99ef58a11cbba7661c6e294b9afc30bfea20cb694de29a87178089e72683a9", version: "0.16.0"},
	{name: "libressl", revision: "8c63fadf71925d74942a847b9a6b3a28930792a3", buildSHA: "81dacc8272a0f4344c6a51b53bbb636aae86b0b7d750d992b54457bf0e0d0585", version: "0.16.0"},
	{name: "glfw", revision: "74b53d74a79f66af4e0c620dd37a38796f015770", buildSHA: "1b168645e064f8482f150fa85c01631154a1ec1e939d742dfb799170f2f75c59", version: "0.16.0"},
}

// cProjects builds every package for this computer, where only the client
// cache applies, and for an explicit target, which a worker could compile.
func cProjects(p pin, dir, zig string) []project {
	return []project{
		{name: p.name + " native", dir: dir, zig: zig, args: []string{"-Doptimize=ReleaseFast"}},
		{name: p.name + " cross", dir: dir, zig: zig, args: append([]string{"-Dtarget=x86_64-linux-musl", "-Doptimize=ReleaseSmall"}, p.flags...)},
	}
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
	if p.source == "" {
		// Downloads the declared packages and stops before any build script.
		if _, err := fetchCommand(ctx, dir, zig16, "build", "--fetch"); err != nil {
			return err
		}
		return errors.Join(os.Remove(filepath.Join(dir, "build.tar.gz")), os.RemoveAll(filepath.Join(dir, ".cache")), os.RemoveAll(filepath.Join(dir, ".zig-cache")))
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
	if o.publicC {
		for _, p := range cPins {
			dir := filepath.Join(root, p.name)
			if err := p.fetch(ctx, dir, compilers["0.16.0"]); err != nil {
				return nil, fmt.Errorf("fetch %s: %w", p.name, err)
			}
			projects = append(projects, cProjects(p, dir, compilers[p.version])...)
		}
		return projects, nil
	}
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
