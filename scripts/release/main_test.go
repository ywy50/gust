package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
)

const log = "# Changelog\n\n## Unreleased\n\n## 0.1.2 - 2026-12-30\n\n### Added\n\n- Tested\n\n## 0.1.1 - 2026-12-29\n- Older\n"

func TestReleaseRequiresEmbeddedShim(t *testing.T) {
	c := candidate{version: "0.2.0", commit: strings.Repeat("a", 40), tagged: true}
	for _, target := range targets {
		t.Run(target, func(t *testing.T) {
			system, arch, _ := strings.Cut(target, "_")
			version, experiment, wrong := toolchain, "", "simd"
			if arch == "amd64" {
				version, experiment, wrong = toolchain+"-X:simd", "simd", "simd,other"
			}
			info := &debug.BuildInfo{
				Path: "gust/cmd/gust", GoVersion: version,
				Main: debug.Module{Version: "v" + c.version},
				Settings: []debug.BuildSetting{
					{Key: "GOOS", Value: system}, {Key: "GOARCH", Value: arch},
					{Key: "GOAMD64", Value: "v1"}, {Key: "GOARM64", Value: "v8.0"},
					{Key: "vcs.revision", Value: c.commit}, {Key: "vcs.modified", Value: "false"},
					{Key: "CGO_ENABLED", Value: "0"}, {Key: "-trimpath", Value: "true"},
					{Key: "GOEXPERIMENT", Value: experiment},
				},
			}
			for key, value := range map[string]string{"GOEXPERIMENT": wrong, "GO" + strings.ToUpper(arch): "host"} {
				info.Settings = append(info.Settings, debug.BuildSetting{Key: "-tags", Value: "gustshim"}, debug.BuildSetting{Key: key, Value: value})
				if err := c.checkBuild(target, info); err == nil || !strings.Contains(err.Error(), key) {
					t.Errorf("accepted %s=%s or failed for wrong reason: %v", key, value, err)
				}
				info.Settings = info.Settings[:len(info.Settings)-2]
			}
			for _, tag := range []string{"", "gust", "gustshim,extra", "gustshim"} {
				if tag != "" {
					info.Settings = append(info.Settings, debug.BuildSetting{Key: "-tags", Value: tag})
				}
				err := c.checkBuild(target, info)
				if tag == "gustshim" && err != nil {
					t.Fatal(err)
				}
				if tag != "gustshim" && (err == nil || !strings.Contains(err.Error(), "-tags")) {
					t.Fatalf("unexpected result for tags %q: %v", tag, err)
				}
				if tag != "" {
					info.Settings = info.Settings[:len(info.Settings)-1]
				}
			}
		})
	}
}

func TestReleaseBuildRejectsWrongZig(t *testing.T) {
	script, err := filepath.Abs("../build.sh")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Chdir(dir)
	zig := filepath.Join(dir, "zig")
	write(t, zig, "#!/bin/sh\necho 0.16.0\n")
	compiler := filepath.Join(dir, "go")
	write(t, compiler, "#!/bin/sh\ntouch ran-go\n")
	t.Setenv("GO", compiler)
	t.Setenv("ZIG", zig)
	t.Setenv("GUST_BUILD_SHIM", "on")
	t.Setenv("REVISION", "test")
	t.Setenv("GOOS", "linux")
	t.Setenv("GOARCH", "amd64")
	out, err := exec.Command("bash", script, "out").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "Zig 0.17.1 is required") {
		t.Fatalf("wrong Zig was not rejected: %v %s", err, out)
	}
	if _, err := os.Stat("ran-go"); !os.IsNotExist(err) {
		t.Fatal("build used Go fallback")
	}
}

func TestNotes(t *testing.T) {
	got, err := notes(log, "0.1.2")
	if err != nil || got != "### Added\n\n- Tested\n" {
		t.Fatalf("unexpected release notes %q, %v", got, err)
	}
	for _, bad := range []string{
		strings.Replace(log, "Unreleased", "Unreleased\n- Pending changes", 1),
		strings.Replace(log, "12-30", "02-30", 1),
		strings.Replace(log, "0.1.2", "0.1.3", 1),
		strings.Replace(log, "- Tested", "No changes", 1),
	} {
		if _, err := notes(bad, "0.1.2"); err == nil {
			t.Errorf("unexpectedly accepted %q", bad)
		}
	}
}

func write(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0700); err != nil {
		t.Fatal(err)
	}
}

func TestCandidate(t *testing.T) {
	for _, key := range []string{"DIRTY", "SHALLOW", "HEAD_SHA", "UNMERGED", "NEWER"} {
		t.Setenv(key, "")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("PATH", dir)
	write(t, "CHANGELOG.md", log)
	write(t, "git", `#!/bin/sh
case "$*" in
    status*) echo "$DIRTY" ;;
    'rev-parse --is-shallow-repository') echo "${SHALLOW:-false}" ;;
    'rev-parse --verify refs/tags/v0.1.2^{commit}') echo "${HEAD_SHA:-123}" ;;
    'merge-base --is-ancestor 123 refs/remotes/origin/main') test -z "$UNMERGED" ;;
    for-each-ref*) echo "$NEWER v0.1.2 v0.1.1" ;;
    *) exit 1 ;;
esac
`)
	c := candidate{version: "0.1.2", commit: "123", tagged: true}
	if _, err := c.checkTag("v0.1.2"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.checkTag("v0.1.3"); err == nil {
		t.Fatal("accepted a tag that differs from VERSION")
	}
	for k, v := range map[string]string{"DIRTY": "modified", "SHALLOW": "true", "HEAD_SHA": "456", "UNMERGED": "yes", "NEWER": "v0.2.0"} {
		t.Run(k, func(t *testing.T) {
			t.Setenv(k, v)
			if _, err := c.checkTag("v0.1.2"); err == nil {
				t.Fatalf("accepted %s=%s", k, v)
			}
		})
	}
}

func TestPublishUsesOriginalTag(t *testing.T) {
	script, err := filepath.Abs("../publish.sh")
	if err != nil {
		t.Fatal(err)
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("PATH", dir)
	t.Setenv("GITHUB_REPOSITORY", "example/gust")
	t.Setenv("GITHUB_REF_NAME", "v0.1.2")
	t.Setenv("GITHUB_REF", "refs/tags/v0.1.2")
	t.Setenv("GITHUB_SHA", "123")
	t.Setenv("GITHUB_EVENT_NAME", "push")
	t.Setenv("RUNNER_TEMP", dir)
	write(t, "VERSION", "0.1.2\n")
	write(t, "git", `#!/bin/sh
case "$*" in
    'rev-parse HEAD'|'rev-parse refs/tags/v0.1.2^{commit}') echo 123 ;;
    'rev-parse refs/tags/v0.1.2') echo annotation ;;
    *) exit 1 ;;
esac
`)
	write(t, "gh", `#!/bin/sh
case "$*" in
    'api repos/example/gust/git/ref/tags/v0.1.2 --jq .object.sha') echo "$REMOTE_TAG" ;;
    'release create v0.1.2 --repo example/gust --verify-tag '*) echo published > result ;;
    *) exit 1 ;;
esac
`)
	t.Setenv("REMOTE_TAG", "changed")
	if err := exec.Command(bash, script).Run(); err == nil {
		t.Fatal("accepted a retagged commit")
	}
	if _, err := os.Stat("result"); !os.IsNotExist(err) {
		t.Fatal("published despite a changed tag")
	}
	t.Setenv("REMOTE_TAG", "annotation")
	if out, err := exec.Command(bash, script).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if _, err := os.Stat("result"); err != nil {
		t.Fatal("expected publication through the recording CLI")
	}
}

func TestVerifiedInstall(t *testing.T) {
	installer, err := filepath.Abs("../release-install.sh")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	dest := filepath.Join(dir, "install dir")
	t.Setenv("BINDIR", dest)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TEST_CAPTURE", filepath.Join(dir, "download"))
	// Both tools serve the same fixture. The recorded source shows which one
	// supplied the files. Neither can reach the network.
	write(t, filepath.Join(dir, "serve"), `#!/bin/sh
set -eu
file=$1 out=$2
echo trusted > "$out/$file"
cd "$out"
if command -v sha256sum >/dev/null; then sha256sum "$file"; else shasum -a 256 "$file"; fi > checksums.txt
case "$CASE" in
    corrupt) echo damaged > "$file" ;;
    absent) echo > checksums.txt ;;
    duplicate) cat checksums.txt checksums.txt > dup && mv dup checksums.txt ;;
esac
`)
	write(t, filepath.Join(dir, "gh"), `#!/bin/sh
set -eu
case "$1 $2" in
    "release view") echo v1.2.3 ;;
    "release download")
        test "$4 $5 $6 $8 $9 ${10}" = "--repo ywy50/gust --pattern --pattern checksums.txt --dir"
        echo "gh $3" > "$TEST_CAPTURE"
        serve "$7" "${11}" ;;
    *) exit 1 ;;
esac
`)
	write(t, filepath.Join(dir, "curl"), `#!/bin/sh
set -eu
test "$1" = -q
case "$*" in *"--proto =https"*) ;; *) exit 90 ;; esac
case "$CASE" in fallback) exit 22 ;; esac
out=
for arg; do
    if test "${previous-}" = --output; then out=$arg; fi
    previous=$arg
done
base=https://github.com/ywy50/gust/releases
case "$arg" in
    "$base/latest") echo "$base/tag/v1.2.3" ;;
    "$base/download/"*/checksums.txt) test -s "$out" || test "$CASE" = absent ;;
    "$base/download/"*)
        tag=${arg#"$base/download/"}
        echo "curl ${tag%%/*}" > "$TEST_CAPTURE"
        serve "${arg##*/}" "${out%/*}" ;;
    *) exit 91 ;;
esac
`)
	for _, test := range []struct {
		scenario, tag, want string
	}{
		{"latest", "", "curl v1.2.3"},
		{"pinned", "v0.3.4", "curl v0.3.4"},
		{"piped", "", "curl v1.2.3"},
		{"fallback", "", "gh v1.2.3"},
		{"corrupt", "", ""},
		{"absent", "", ""},
		{"duplicate", "", ""},
		{"invalid", "v1.2.3/extra", ""},
	} {
		t.Run(test.scenario, func(t *testing.T) {
			t.Setenv("CASE", test.scenario)
			if err := os.MkdirAll(dest, 0700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dest, "gust")
			write(t, path, "previous")
			args := []string{installer}
			if test.tag != "" {
				args = append(args, test.tag)
			}
			cmd := exec.Command("bash", args...)
			if test.scenario == "piped" {
				script, err := os.Open(installer)
				if err != nil {
					t.Fatal(err)
				}
				defer script.Close()
				cmd = exec.Command("bash")
				cmd.Stdin = script
			}
			out, err := cmd.CombinedOutput()
			if (err == nil) != (test.want != "") {
				t.Fatalf("unexpected result %v: %s", err, out)
			}
			expected := "previous"
			if test.want != "" {
				expected = "trusted\n"
				tag, err := os.ReadFile(os.Getenv("TEST_CAPTURE"))
				if err != nil || strings.TrimSpace(string(tag)) != test.want {
					t.Fatalf("expected %q, downloaded %q: %v", test.want, tag, err)
				}
			}
			if contents, err := os.ReadFile(path); err != nil || string(contents) != expected {
				t.Fatalf("installed %q: %v", contents, err)
			}
		})
	}
}

func TestInstallFromLocalRelease(t *testing.T) {
	installer, err := filepath.Abs("../release-install.sh")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("PATH", root+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GH_PROBE", filepath.Join(root, "unexpected-gh"))
	write(t, filepath.Join(root, "gh"), "#!/bin/sh\necho unexpected > \"$GH_PROBE\"\nexit 99\n")
	c := candidate{version: "1.23.4"}
	name := c.binary(runtime.GOOS + "_" + runtime.GOARCH)
	const payload = "binary\x00bytes\n"
	for _, scenario := range []string{
		"success", "shasum", "missing tag", "empty tag", "invalid tag", "missing directory",
		"missing binary", "missing checksums", "wrong name", "invalid digest",
		"extra field", "corrupt binary", "duplicate entry", "linked source",
		"linked checksums", "symlink", "dangling symlink", "directory",
	} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			stage := filepath.Join(dir, "release files")
			dest := filepath.Join(dir, "native bin")
			t.Setenv("BINDIR", dest)
			for _, d := range []string{stage, dest} {
				if err := os.Mkdir(d, 0700); err != nil {
					t.Fatal(err)
				}
			}
			asset := filepath.Join(stage, name)
			manifest := filepath.Join(stage, "checksums.txt")
			installed := filepath.Join(dest, "gust")
			original := filepath.Join(dir, "original")
			write(t, original, "previous")
			write(t, asset, payload)
			sums, err := checksums(stage, []string{name})
			if err != nil {
				t.Fatal(err)
			}
			sum := string(sums)
			args := []string{"--from", stage, "v" + c.version}
			switch scenario {
			case "shasum":
				// Force the portable checksum path even where GNU sha256sum is installed.
				tools := t.TempDir()
				for _, tool := range []string{"awk", "bash", "cat", "chmod", "gh", "mkdir", "mktemp", "mv", "rm", "uname"} {
					path, err := exec.LookPath(tool)
					if err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(path, filepath.Join(tools, tool)); err != nil {
						t.Fatal(err)
					}
				}
				t.Setenv("PATH", tools)
				t.Setenv("EXPECTED_ENTRY", strings.TrimSpace(sum))
				write(t, filepath.Join(tools, "shasum"), `#!/bin/sh
set -eu
test "$*" = "-a 256 -c selected.txt"
test "$(cat selected.txt)" = "$EXPECTED_ENTRY"
`)
			case "missing tag":
				args = args[:2]
			case "empty tag":
				args[2] = ""
			case "invalid tag":
				args[2] = "v01.23.4"
			case "missing directory":
				args[1] = filepath.Join(dir, "missing")
			case "missing binary":
				if err := os.Remove(asset); err != nil {
					t.Fatal(err)
				}
			case "wrong name":
				sum = strings.Replace(sum, name, "other-target", 1)
			case "invalid digest":
				sum = strings.Repeat("z", 64) + "  " + name + "\n"
			case "extra field":
				sum = strings.TrimSuffix(sum, "\n") + " trailing\n"
			case "corrupt binary":
				write(t, asset, "corrupt")
			case "duplicate entry":
				sum += sum
			}
			if scenario != "missing checksums" {
				write(t, manifest, sum)
			}
			link := func(target, path string) {
				t.Helper()
				if err := os.Symlink(target, path); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "linked source" || scenario == "linked checksums" {
				path := asset
				if scenario == "linked checksums" {
					path = manifest
				}
				if err := os.Rename(path, path+".real"); err != nil {
					t.Fatal(err)
				}
				link(path+".real", path)
			}
			switch scenario {
			case "symlink":
				link(original, installed)
			case "dangling symlink":
				link(original+".missing", installed)
			case "directory":
				if err := os.Mkdir(installed, 0700); err != nil {
					t.Fatal(err)
				}
			default:
				write(t, installed, "previous")
			}
			cmd := exec.CommandContext(t.Context(), "bash", append([]string{installer}, args...)...)
			output, err := cmd.CombinedOutput()
			if _, probe := os.Stat(os.Getenv("GH_PROBE")); !os.IsNotExist(probe) {
				t.Fatal("local mode called the GitHub CLI")
			}
			success := scenario == "success" || scenario == "shasum"
			if (err == nil) != success {
				t.Fatalf("unexpected status %v: %s", err, output)
			}
			if files, err := os.ReadDir(dest); err != nil || len(files) != 1 {
				t.Fatalf("staging files left behind: %v %v", files, err)
			}
			if data, err := os.ReadFile(original); err != nil || string(data) != "previous" {
				t.Fatal("changed symlink target")
			}
			switch scenario {
			case "symlink", "dangling symlink":
				if _, err := os.Readlink(installed); err != nil {
					t.Fatal("replaced symlink")
				}
			case "directory":
				if files, err := os.ReadDir(installed); err != nil || len(files) != 0 {
					t.Fatal("changed destination directory")
				}
			default:
				expected := "previous"
				if success {
					expected = payload
					if st, err := os.Stat(installed); err != nil || st.Mode().Perm() != 0755 {
						t.Fatal("missing executable permissions")
					}
					if data, err := os.ReadFile(asset); err != nil || string(data) != payload {
						t.Fatal("moved or changed staged binary")
					}
				}
				if got, err := os.ReadFile(installed); err != nil || string(got) != expected {
					t.Fatalf("installed %q, wanted %q: %v", got, expected, err)
				}
			}
		})
	}
}

func TestAssetGuards(t *testing.T) {
	dir := t.TempDir()
	c := candidate{version: "0.1.0", tagged: true}
	for _, target := range targets {
		write(t, filepath.Join(dir, c.binary(target)), "test")
	}
	write(t, filepath.Join(dir, "checksums.txt"), "")
	reject := func(reason string) {
		t.Helper()
		if err := c.manifests(dir, false); err == nil || !strings.Contains(err.Error(), reason) {
			t.Fatalf("wanted %q, got %v", reason, err)
		}
	}
	reject("number of release files")
	link := filepath.Join(dir, "build-info.json")
	if err := os.Symlink("checksums.txt", link); err != nil {
		t.Fatal(err)
	}
	reject("unexpected release entry")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	write(t, link, "")
	if err := c.manifests(dir, false); err == nil {
		t.Fatal("accepted a non-Go executable")
	}
	got, err := checksums(dir, []string{"checksums.txt", "build-info.json"})
	const empty = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	if err != nil || string(got) != empty+"  build-info.json\n"+empty+"  checksums.txt\n" {
		t.Fatalf("unexpected checksum list %q, %v", got, err)
	}
}

func TestVersionSyntax(t *testing.T) {
	for _, s := range []string{"0.1.0", "1.12.34", "109.100.10"} {
		if !versionPattern.MatchString(s) {
			t.Fatalf("incorrectly rejected %s", s)
		}
	}
	for _, s := range []string{"", "v1.2.3", "01.1.2", "1.2.3-rc.1", "1.2.3/extra", "1.2"} {
		if versionPattern.MatchString(s) {
			t.Fatalf("incorrectly accepted %s", s)
		}
	}
}

func TestToolchainPin(t *testing.T) {
	read := func(name string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join("../..", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	ci := read(".github/workflows/release.yml")
	setups := strings.Count(ci, "actions/setup-go@")
	if !strings.Contains(read("go.mod"), "\ngo "+strings.TrimPrefix(toolchain, "go")+"\n") ||
		setups == 0 || strings.Count(ci, "go-version-file: go.mod") != setups || strings.Contains(ci, "go-version:") {
		t.Fatal("source, release and CI Go pins must agree")
	}
}

func TestCIBuildReuse(t *testing.T) {
	data, err := os.ReadFile("../../.github/workflows/release.yml")
	if err != nil {
		t.Fatal(err)
	}
	build, publish, ok := strings.Cut(string(data), "\n  publish:")
	if !ok || !strings.Contains(publish, "cache: false") ||
		!strings.Contains(build, "cache: ${{ github.ref_type != 'tag' }}") {
		t.Fatal("release and publication must use fresh Go caches")
	}
	expire := strings.Index(build, "run: go clean -testcache")
	if expire < 0 || expire > strings.Index(build, "make check") {
		t.Fatal("expire restored Go test results before the suite")
	}
	const group = "enginecheck fleetcheck ccodecheck projectcheck reprocheck"
	if !strings.Contains(build, "make -j1 "+group) {
		t.Fatal("the main push must run all five checks serially")
	}
	cmd := exec.Command("make", append([]string{"-n", "-j1"}, strings.Fields(group)...)...)
	cmd.Dir = "../.."
	out, err := cmd.CombinedOutput()
	if err != nil || strings.Count(string(out), "scripts/build.sh bin/gust") != 1 {
		t.Fatalf("expected exactly one prerequisite build, got %v\n%s", err, out)
	}
}

func TestLatestGo(t *testing.T) {
	ok := `{"version":"` + toolchain + `","stable":true}`
	for _, check := range []struct {
		data  string
		valid bool
	}{
		{"[" + ok + "]", true},
		{`[{"version":"go1.26.2","stable":true},` + ok + `,{"version":"go1.99rc1","stable":false}]`, true},
		{"[]", false},
		{`[{"version":"go1.99.1","stable":true},` + ok + "]", false},
		{`[{"version":"bogus","version":"` + toolchain + `","stable":true}]`, false},
		{`[{"stable":true,"version":"\xff"}]`, false},
		{`[{}]truncated`, false},
	} {
		if err := checkLatest(strings.NewReader(check.data)); (err == nil) != check.valid {
			t.Errorf("%q: %v", check.data, err)
		}
	}
}
