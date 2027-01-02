// Command release builds the four Gust downloads and checks their origin.
// Publishing is separate from packaging and verification.
package main

import (
	"bytes"
	"crypto/sha256"
	"debug/buildinfo"
	"debug/macho"
	"encoding/json"
	"errors"
	"fmt"
	"go/version"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
	"time"

	jsonv2 "encoding/json/v2"
)

const toolchain = "go1.27.5"

var (
	versionPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)
	targets        = []string{"linux_amd64", "linux_arm64", "darwin_amd64", "darwin_arm64"}
)

type candidate struct {
	version, commit string
	tagged          bool
}

func (c candidate) binary(target string) string {
	return "gust_" + c.version + "_" + target
}

func notes(text, version string) (string, error) {
	sections := strings.Split(text, "\n## ")
	if len(sections) < 3 || strings.TrimSpace(sections[1]) != "Unreleased" {
		return "", errors.New("empty the Unreleased section and add a dated release")
	}
	title, body, _ := strings.Cut(sections[2], "\n")
	date, ok := strings.CutPrefix(title, version+" - ")
	if _, err := time.Parse("2006-01-02", date); !ok || err != nil {
		return "", fmt.Errorf("expected newest CHANGELOG.md section to be ## %s - YYYY-MM-DD", version)
	}
	if !regexp.MustCompile(`(?m)^- \S`).MatchString(body) {
		return "", fmt.Errorf("no changelog bullet for %s", version)
	}
	return strings.TrimSpace(body) + "\n", nil
}

func git(args ...string) (string, error) {
	out, err := exec.Command("git", args...).Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out)), nil
}

func (c candidate) checkTag(tag string) (string, error) {
	if tag != "v"+c.version {
		return "", fmt.Errorf("tag %q does not match VERSION", tag)
	}
	if status, err := git("status", "--porcelain", "--untracked-files=all"); err != nil || status != "" {
		return "", errors.New("package and verify require a clean checkout")
	}
	if shallow, err := git("rev-parse", "--is-shallow-repository"); err != nil || shallow != "false" {
		return "", errors.New("fetch full history and tags before releasing")
	}
	if rev, err := git("rev-parse", "--verify", "refs/tags/"+tag+"^{commit}"); err != nil || rev != c.commit {
		return "", fmt.Errorf("%s must point at HEAD", tag)
	}
	if _, err := git("merge-base", "--is-ancestor", c.commit, "refs/remotes/origin/main"); err != nil {
		return "", fmt.Errorf("%s must be on origin/main", tag)
	}
	tags, err := git("for-each-ref", "--sort=-version:refname", "--format=%(refname:strip=2)", "refs/tags/v*")
	if err != nil {
		return "", err
	}
	for _, existing := range strings.Fields(tags) {
		if versionPattern.MatchString(strings.TrimPrefix(existing, "v")) {
			if existing != tag {
				return "", fmt.Errorf("a newer release tag already exists: %s", existing)
			}
			break
		}
	}
	log, err := os.ReadFile("CHANGELOG.md")
	if err != nil {
		return "", err
	}
	return notes(string(log), c.version)
}

func (c candidate) checkBuild(target string, info *debug.BuildInfo) error {
	name := c.binary(target)
	system, arch, _ := strings.Cut(target, "_")
	// Only the x86-64 scanner uses an experiment. Go also appends it to the
	// version, so both records have to agree.
	version, experiment := toolchain, ""
	if arch == "amd64" {
		version, experiment = toolchain+"-X:simd", "simd"
	}
	if info.Path != "gust/cmd/gust" || info.GoVersion != version {
		return fmt.Errorf("%s must be gust/cmd/gust built with %s", name, version)
	}
	expected := []debug.BuildSetting{
		{Key: "vcs.revision", Value: c.commit},
		{Key: "GOOS", Value: system},
		{Key: "GOARCH", Value: arch},
		{Key: "CGO_ENABLED", Value: "0"},
		{Key: "-trimpath", Value: "true"},
		{Key: "-tags", Value: "gustshim"},
		{Key: "GOEXPERIMENT", Value: experiment},
	}
	if arch == "amd64" {
		expected = append(expected, debug.BuildSetting{Key: "GOAMD64", Value: "v1"})
	} else {
		expected = append(expected, debug.BuildSetting{Key: "GOARM64", Value: "v8.0"})
	}
	if c.tagged {
		expected = append(expected, debug.BuildSetting{Key: "vcs.modified", Value: "false"})
		if info.Main.Version != "v"+c.version {
			return fmt.Errorf("%s was built at %s, expected v%s", name, info.Main.Version, c.version)
		}
	}
	actual := make(map[string]string)
	for _, setting := range info.Settings {
		actual[setting.Key] = setting.Value
	}
	for _, want := range expected {
		if got := actual[want.Key]; got != want.Value {
			return fmt.Errorf("%s has %s=%q, expected %q", name, want.Key, got, want.Value)
		}
	}
	return nil
}

// metadata reads build stamps from the executable itself, including on hosts
// that cannot execute the target architecture.
func (c candidate) metadata(dir string) ([]byte, error) {
	manifest := make(map[string]*debug.BuildInfo)
	for _, target := range targets {
		name := c.binary(target)
		info, err := buildinfo.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		if err := c.checkBuild(target, info); err != nil {
			return nil, err
		}
		if strings.HasPrefix(target, "darwin_") {
			if err := checkMacOS(filepath.Join(dir, name)); err != nil {
				return nil, err
			}
		}
		manifest[name] = info
	}
	data, err := json.MarshalIndent(manifest, "", "  ")
	return append(data, '\n'), err
}

func checkMacOS(path string) error {
	f, err := macho.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	// LC_BUILD_VERSION contains the platform followed by a packed
	// minimum OS version. Check the actual command, even on Linux.
	for _, cmd := range f.Loads {
		raw := cmd.Raw()
		if len(raw) >= 24 && f.ByteOrder.Uint32(raw) == 0x32 &&
			f.ByteOrder.Uint32(raw[8:]) == 1 && f.ByteOrder.Uint32(raw[12:]) == 13<<16 {
			return nil
		}
	}
	return fmt.Errorf("%s: expected minimum macOS version 13.0", filepath.Base(path))
}

// checkLatest processes the official download index. Tests use local data.
func checkLatest(r io.Reader) error {
	var releases []struct {
		Version string `json:"version"`
		Stable  bool   `json:"stable"`
	}
	if err := jsonv2.UnmarshalRead(io.LimitReader(r, 4<<20), &releases); err != nil {
		return err
	}
	var latest string
	for _, v := range releases {
		if v.Stable && version.IsValid(v.Version) && version.Compare(v.Version, latest) > 0 {
			latest = v.Version
		}
	}
	if latest != toolchain {
		return fmt.Errorf("stable Go release %q differs from %s, review docs/roadmaps/go.md", latest, toolchain)
	}
	return nil
}

func checksums(dir string, names []string) ([]byte, error) {
	var sums bytes.Buffer
	sort.Strings(names)
	for _, name := range names {
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		h := sha256.New()
		_, err = io.Copy(h, f)
		f.Close()
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&sums, "%x  %s\n", h.Sum(nil), name)
	}
	return sums.Bytes(), nil
}

// The verifier recreates both manifests without trusting paths in a download.
func (c candidate) manifests(dir string, write bool) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	expected := len(targets) + 2
	if write {
		expected -= 2
	}
	if len(entries) != expected {
		return fmt.Errorf("unexpected number of release files in %s", dir)
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			return fmt.Errorf("unexpected release entry %s", entry.Name())
		}
	}
	record := func(name string, data []byte) error {
		path := filepath.Join(dir, name)
		if write {
			return os.WriteFile(path, data, 0644)
		}
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, data) {
			return fmt.Errorf("%s does not match the release binaries", name)
		}
		return nil
	}
	info, err := c.metadata(dir)
	if err != nil {
		return err
	}
	if err := record("build-info.json", info); err != nil {
		return err
	}
	names := []string{"build-info.json"}
	for _, target := range targets {
		names = append(names, c.binary(target))
	}
	sums, err := checksums(dir, names)
	if err != nil {
		return err
	}
	return record("checksums.txt", sums)
}

func execute(env []string, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

func (c candidate) build(dir string) error {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		return errors.New("build and rehearse on Linux amd64 to run the Zig smoke test natively")
	}
	if err := os.Mkdir(dir, 0755); err != nil {
		return fmt.Errorf("choose an unused output directory: %w", err)
	}
	if err := execute([]string{"GUST_TEST_ZIG=zig"}, "make", "check"); err != nil {
		return err
	}
	for _, target := range targets {
		system, arch, _ := strings.Cut(target, "_")
		env := []string{"GO=go", "ZIG=zig", "GUST_BUILD_SHIM=on", "GOOS=" + system, "GOARCH=" + arch,
			"VERSION=" + c.version, "REVISION=" + c.commit[:12]}
		if err := execute(env, "scripts/build.sh", filepath.Join(dir, c.binary(target))); err != nil {
			return err
		}
	}
	if err := c.manifests(dir, true); err != nil {
		return err
	}
	exe := filepath.Join(dir, c.binary("linux_amd64"))
	got, err := exec.Command(exe, "version").Output()
	if err != nil || strings.TrimSpace(string(got)) != "gust "+c.version+" ("+c.commit[:12]+")" {
		return errors.New("Linux amd64 executable does not report the expected version and commit")
	}
	shim, err := filepath.Abs("internal/shim/generated/linux_amd64")
	if err != nil {
		return err
	}
	if err := execute([]string{"SHIM_TEST_BIN=" + shim}, "make", "shimcheck"); err != nil {
		return err
	}
	// Force the packaged launcher to exercise its embedded shim regardless of
	// a developer's experimental shim or compiler overrides.
	env := []string{"GUST_ZIG=zig", "GUST_ZIG_SHIM=zig"}
	if err := execute(env, "scripts/zig-smoke.sh", exe); err != nil {
		return err
	}
	if err := execute(nil, "scripts/traditional-smoke.sh", "--require-shim", exe); err != nil {
		return err
	}
	for _, check := range []string{"./scripts/fleetcheck", "./scripts/ccodecheck", "./scripts/projectcheck"} {
		if err := execute(env, "scripts/headless.sh", "go", "run", check, "--gust", exe); err != nil {
			return err
		}
	}
	// Follow the README and the agent skill with the files to be published,
	// then require a failure for each page that was broken on purpose.
	if err := execute(nil, "scripts/headless.sh", "go", "run", "./scripts/walkthrough", "--assets", dir); err != nil {
		return err
	}
	if err := execute([]string{"GUST_TEST_RELEASE=" + dir}, "scripts/headless.sh", "go", "test", "-count=1", "-run", "^TestBroken", "./scripts/walkthrough"); err != nil {
		return err
	}
	return c.manifests(dir, false)
}

func run(args []string) error {
	if len(args) == 1 && args[0] == "check-go" {
		if err := checkLatest(os.Stdin); err != nil {
			return err
		}
		fmt.Println("Latest stable release matches the Gust pin:", toolchain)
		return nil
	}
	rehearse := len(args) == 2 && args[0] == "rehearse"
	if !rehearse && (len(args) != 3 || (args[0] != "package" && args[0] != "verify")) {
		return errors.New("usage: release rehearse DIR | release package TAG DIR | release verify TAG DIR")
	}
	version, err := os.ReadFile("VERSION")
	if err != nil {
		return err
	}
	c := candidate{version: strings.TrimSpace(string(version)), tagged: !rehearse}
	if !versionPattern.MatchString(c.version) {
		return errors.New("VERSION must contain MAJOR.MINOR.PATCH")
	}
	c.commit, err = git("rev-parse", "HEAD")
	if err != nil {
		return err
	}
	dir, err := filepath.Abs(args[len(args)-1])
	if err != nil {
		return err
	}
	if c.tagged {
		body, err := c.checkTag(args[1])
		if err != nil {
			return err
		}
		if args[0] == "verify" {
			if err := c.manifests(dir, false); err != nil {
				return err
			}
			fmt.Print(body)
			return nil
		}
	}
	return c.build(dir)
}

func main() {
	os.Unsetenv("DISPLAY")
	os.Unsetenv("WAYLAND_DISPLAY")
	os.Setenv("GOTOOLCHAIN", toolchain)
	os.Setenv("GOENV", "off")
	os.Setenv("GOWORK", "off")
	os.Setenv("GOFLAGS", "-mod=readonly")
	os.Setenv("GOAMD64", "v1")
	os.Setenv("GOARM64", "v8.0")
	os.Setenv("GOEXPERIMENT", "")
	os.Setenv("GOFIPS140", "off")
	os.Setenv("GO", "go")
	os.Setenv("ZIG", "zig")
	os.Unsetenv("GUST_TEST_SHIM")
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "release:", err)
		os.Exit(1)
	}
}
