package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func put(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0700); err != nil {
		t.Fatal(err)
	}
}

func TestOptions(t *testing.T) {
	if prerequisites("darwin", "arm64") == nil || prerequisites("linux", "arm64") == nil {
		t.Fatal("accepted unsupported survey host")
	}
	if entry(nil, io.Discard, io.Discard) != 1 || entry([]string{"--help"}, io.Discard, io.Discard) != 0 {
		t.Fatal("unexpected command exit status")
	}
	for _, args := range [][]string{nil, {"--project", "x", "--public"}, {"--public-c", "--public"}, {"--public-c", "x"}, {"--public-c", "--check-shared"}, {"--public", "--", "-Dfoo"}, {"--public", "--timeout=0"}, {"--project", "x", "--samples=-1"}, {"--project", "x", "--jobs=0"}, {"--bogus"}} {
		if _, _, err := parse(args, io.Discard); err == nil {
			t.Fatal(args)
		}
	}
	if err := run(t.Context(), []string{"--help"}, io.Discard); !errors.Is(err, flag.ErrHelp) {
		t.Fatal(err)
	}
	for _, line := range []string{"", "ZIGSURVEY 1 2 3 4", "ZIGSURVEY -1 1 2 3 4", "ZIGSURVEY 2 1 2 aaa 4"} {
		if _, err := usageRow([]byte(line)); err == nil {
			t.Fatal(line)
		}
	}
	if got, err := usageRow([]byte("noise\nZIGSURVEY 0.11 0.15 40 10 4\n")); err != nil || strings.Join(strings.Fields(got), ",") != "260,40,5,2" {
		t.Fatal(got, err)
	}
}

func BenchmarkUsageRow(b *testing.B) {
	for _, steps := range []int{8, 256, 10000} {
		data := []byte(strings.Repeat("   +- compile exe part1 ReleaseSmall native success 122ms MaxRSS:79M\n", steps) + "\nZIGSURVEY 0.12 0.34 527000 2 4\n")
		for _, v := range []struct {
			name string
			fn   func([]byte) (string, error)
		}{
			{"split", func(data []byte) (string, error) {
				lines := strings.Split(strings.TrimSpace(string(data)), "\n")
				return formatUsage(lines[len(lines)-1])
			}},
			{"last", usageRow},
		} {
			b.Run(fmt.Sprintf("%d/%s", steps, v.name), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if _, err := v.fn(data); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

// The fake sandbox inspects host-side mounts, simulates the compiler's
// complete output, and refuses stale installs or a borrowed client cache.
const fakeSandbox = `#!/bin/sh
set -eu
test "$GUST_WORKERS" = off
test -z "${PERSONAL_VALUE:-}" || exit 42
case " $* " in *" /gust --local --trace=json zig build "*) route=gust;; *) route=plain;; esac
case " $* " in *" --unshare-all "*" --remount-ro /build --chdir /build -- /usr/bin/time "*) ;; *) exit 10;; esac
case " $* " in *".git "*|*" .scratch "*) exit 11;; esac
while [ "$#" -gt 0 ]; do
 case "$1" in
 --bind)
  case "$3" in
    /cache/gust) cache=$2 ;;
    /build/zig-out) out=$2 ;;
    /build/.zig-cache) work=$2 ;;
  esac;;
 esac
 shift
done
test ! -e "$out/bin"
test ! -e "$work/state"
echo OK >"$work/state"
echo stable >"$out/bin"
__BODY__
echo 'ZIGSURVEY 0.1 0.2 100 2 4'
`
const fakeBuild = `if [ "$route" = gust ]; then
 if [ -e "$cache/state" ]; then
  echo '{"event":"pass","name":"tool","reason":"computed"}'
  echo '{"event":"summary","pass":1}'
  echo '+- compile exe tool small native success 14ms MaxRSS:1M'
 else
  echo OK >"$cache/state"
  echo '{"event":"pass","name":"tool","reason":"computed"}'
  echo '{"event":"summary","pass":1}'
 fi
fi`

func fixture(t *testing.T, body string) string {
	t.Helper()
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("requires Linux amd64")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("GUST_WORKERS", "untrusted")
	t.Setenv("PERSONAL_VALUE", "private")
	put(t, filepath.Join(dir, "zig"), "#!/bin/sh\necho 0.17.1\n")
	put(t, filepath.Join(dir, "zig16"), "#!/bin/sh\nif [ \"$1\" = version ]; then echo 0.16.0; else echo expected; fi\n")
	put(t, filepath.Join(dir, "gust"), "#!/bin/sh\nexit 3\n")
	text := strings.Replace(fakeSandbox, "__BODY__", body, 1)
	put(t, filepath.Join(dir, "bwrap"), text)
	project := filepath.Join(dir, "project")
	put(t, filepath.Join(project, "build.zig"), "fixture")
	put(t, filepath.Join(project, ".git", "config"), "secret")
	put(t, filepath.Join(project, "zig-out", "bin"), "local")
	return project
}

func TestPreparedProject(t *testing.T) {
	p := fixture(t, fakeBuild)
	var out bytes.Buffer
	if err := run(t.Context(), []string{"--gust", "gust", "--project", p, "--samples", "2", "--", "-Doptimize=small"}, &out); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(p, "zig-out", "bin")); err != nil || string(data) != "local" {
		t.Fatal("changed project")
	}
	if !strings.Contains(out.String(), "28ms") || !strings.Contains(out.String(), "2/2") {
		t.Fatal(out.String())
	}
}

func TestBuildFailure(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{"exit 4", "exit status 4"},
		{"rm \"$out/bin\"", "no files"},
		{"echo bad >\"$out/bin\"; if [ \"$route\" = gust ]; then echo stale >\"$out/bin\"; fi", "changed output"},
		{"echo invalid", "summary missing"},
		{`echo '{"event":"hit","name":"a","cached":true,"command":"test","key":"` + strings.Repeat("a", 64) + `"}'
echo '{"event":"summary","hits":1}'`, "unexpected cold"},
		{`echo '{"event":"pass"}'; echo '{"event":"summary","pass":1}'`, "pass without reason"},
		{"echo bad; exit 0", "GNU time"},
	} {
		p := fixture(t, tc.body)
		err := run(t.Context(), []string{"--gust", "gust", "--project", p}, io.Discard)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("expected %q, got %v", tc.want, err)
		}
	}
}

func TestSetupFailure(t *testing.T) {
	p := fixture(t, fakeBuild)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := run(ctx, []string{"--project", p, "--gust", "gust"}, io.Discard); err == nil {
		t.Fatal("canceled run succeeded")
	}
	if err := os.Symlink("build.zig", filepath.Join(p, "link")); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--project", p, "--gust", "gust"}, {"--project", p, "--gust", "missing"}, {"--project", p, "--gust", "gust", "--zig", "missing"}, {"--project", "missing", "--gust", "gust"}, {"--public", "--gust", "gust", "--zig", "zig16"}, {"--public", "--gust", "gust", "--zig16", "missing"}} {
		if err := run(t.Context(), args, io.Discard); err == nil {
			t.Fatal(args)
		}
	}
	t.Setenv("PATH", t.TempDir())
	if err := run(t.Context(), []string{"--project", p}, io.Discard); err == nil {
		t.Fatal("missing sandbox")
	}
}

func TestOfflinePublicPins(t *testing.T) {
	fixture(t, fakeBuild)
	dir := os.Getenv("PATH")
	put(t, filepath.Join(dir, "curl"), `#!/bin/sh
set -eu
while [ "$1" != "-o" ];do shift;done
printf data >"$2"
`)
	put(t, filepath.Join(dir, "tar"), "#!/bin/sh\necho code >build.zig\n")
	old := pins
	defer func() { pins = old }()
	sha := fmt.Sprintf("%x", sha256.Sum256([]byte("data")))
	p := pin{name: "fixture", revision: "revision", buildSHA: sha, source: "https://example.invalid/dep", sourceSHA: sha, zigHash: "expected", version: "0.17.1"}
	pins = []pin{p}
	if err := run(t.Context(), []string{"--gust", "gust", "--public"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*pin){
		func(p *pin) { p.buildSHA = "incorrect" },
		func(p *pin) { p.sourceSHA = "incorrect" },
		func(p *pin) { p.source = "git+https://example.invalid/x"; p.zigHash = "incorrect" },
	} {
		pins[0] = p
		change(&pins[0])
		if err := run(t.Context(), []string{"--gust", "gust", "--public"}, io.Discard); err == nil {
			t.Fatal("accepted corrupt pin")
		}
	}
	oldC := cPins
	defer func() { cPins = oldC }()
	cPins = []pin{{name: "fixture", revision: "revision", buildSHA: sha, version: "0.16.0"}}
	var out bytes.Buffer
	if err := run(t.Context(), []string{"--gust", "gust", "--public-c"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "2  computed\n") || !strings.Contains(out.String(), "fixture cross/tool") {
		t.Fatal(out.String())
	}
	cPins[0].buildSHA = "incorrect"
	if err := run(t.Context(), []string{"--gust", "gust", "--public-c"}, io.Discard); err == nil {
		t.Fatal("accepted corrupt C pin")
	}
	if _, err := fetchCommand(t.Context(), dir, "gust"); err == nil {
		t.Fatal("accepted failed command")
	}
}

func TestFetchFailure(t *testing.T) {
	fixture(t, fakeBuild)
	dir := os.Getenv("PATH")
	o := options{zig: "zig", zig16: "gust"}
	if _, err := o.publicProjects(t.Context(), dir); err == nil {
		t.Fatal("accepted failed version check")
	}
	p := pin{buildSHA: fmt.Sprintf("%x", sha256.Sum256([]byte("data")))}
	if err := p.fetch(t.Context(), dir, "zig16"); err == nil {
		t.Fatal("reused existing directory")
	}
	for _, script := range []string{"exit 1", "exit 0", "mkdir build.tar.gz", "printf data >build.tar.gz"} {
		put(t, filepath.Join(dir, "curl"), "#!/bin/sh\n"+script+"\n")
		put(t, filepath.Join(dir, "tar"), "#!/bin/sh\nexit 1\n")
		if err := p.fetch(t.Context(), filepath.Join(t.TempDir(), "fetch"), "zig16"); err == nil {
			t.Fatal("ignored failed download or extraction")
		}
	}
	put(t, filepath.Join(dir, "tar"), "#!/bin/sh\nexit 0\n")
	p.source = "git+https://example.invalid"
	if err := p.fetch(t.Context(), filepath.Join(t.TempDir(), "fetch"), "gust"); err == nil {
		t.Fatal("ignored Zig fetch error")
	}
	if os.Geteuid() != 0 {
		// Extraction can leave unreadable subdirectories. Stop before a
		// partially cleaned download directory reaches the build sandbox.
		put(t, filepath.Join(dir, "tar"), "#!/bin/sh\nset -e\nmkdir .cache\ntouch .cache/tmp\nchmod 000 .cache\n")
		work := filepath.Join(t.TempDir(), "fetch")
		t.Cleanup(func() { _ = os.Chmod(filepath.Join(work, ".cache"), 0700) })
		p.zigHash = "expected"
		if err := p.fetch(t.Context(), work, "zig16"); !errors.Is(err, os.ErrPermission) {
			t.Fatalf("expected failed cleanup, got %v", err)
		}
	}
}

func TestRemovedWorkingDirectory(t *testing.T) {
	project := fixture(t, fakeBuild)
	dir := filepath.Dir(project)
	cwd := filepath.Join(dir, "cwd")
	if err := os.Mkdir(cwd, 0700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(cwd)
	if err := os.Remove(cwd); err != nil {
		t.Fatal(err)
	}
	if _, err := executable("../gust"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("resolved relative executable without cwd: %v", err)
	}
	if err := run(t.Context(), []string{"--project", "../project", "--gust", filepath.Join(dir, "gust")}, io.Discard); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("resolved relative input without cwd: %v", err)
	}
}

func TestStorageFailure(t *testing.T) {
	src := fixture(t, fakeBuild)
	invalid := filepath.Join(src, "build.zig")
	o := options{samples: 1}
	if err := o.measure(t.Context(), project{name: "x", dir: src, zig: "zig"}, invalid, ranking{}, coverage{counts{}, counts{}}, io.Discard); err == nil {
		t.Fatal("accepted invalid work directory")
	}
	t.Setenv("TMPDIR", invalid)
	if err := run(t.Context(), []string{"--project", src, "--gust", "gust"}, io.Discard); err == nil {
		t.Fatal("ignored temporary directory failure")
	}
}

func TestReadOnlyWorkDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	src := fixture(t, fakeBuild)
	for _, existing := range []bool{false, true} {
		work := t.TempDir()
		if err := os.Mkdir(filepath.Join(work, "zig"), 0700); err != nil {
			t.Fatal(err)
		}
		if existing {
			put(t, filepath.Join(work, ".zig-cache"), "previous")
		}
		if err := os.Chmod(work, 0500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(work, 0700) })
		err := (options{samples: 1}).measure(t.Context(), project{dir: src, zig: "zig"}, work, ranking{}, coverage{counts{}, counts{}}, io.Discard)
		if !errors.Is(err, os.ErrPermission) {
			t.Fatalf("expected permission error, got %v", err)
		}
	}
}
