package app

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReprotestEligible(t *testing.T) {
	for _, tc := range []struct {
		args   []string
		want   bool
		reason string
	}{
		{[]string{"make -j4", "build/*"}, true, ""},
		{[]string{"--vary=-build_path", "zig build", "zig-out/bin/*"}, true, ""},
		{[]string{"make", "a.o", "--", "null"}, true, ""},
		{[]string{"make", "a.o", "--", "null", "-d"}, true, ""},
		{[]string{"make", "a.o", "--"}, true, ""},
		{[]string{"--auto-build", "."}, true, ""},
		{[]string{"--help"}, false, "help or version"},
		{[]string{"-h"}, false, "help or version"},
		{[]string{"--version"}, false, "help or version"},
		{[]string{"make", "a.o", "--", "chroot", "/srv/sid"}, false, "virtual server chroot"},
		{[]string{"make", "a.o", "--", "qemu", "vm.img"}, false, "virtual server qemu"},
		{[]string{"make", "a.o", "--", "ssh", "builder"}, false, "virtual server ssh"},
		{[]string{"--", "lxc", "debian"}, false, "virtual server lxc"},
	} {
		got, reason := reprotestEligible(tc.args)
		if got != tc.want || reason != tc.reason {
			t.Errorf("reprotestEligible(%q) = (%v, %q), want (%v, %q)", tc.args, got, reason, tc.want, tc.reason)
		}
	}
}

func TestReprotestHelper(t *testing.T) {
	if os.Getenv("GUST_TEST_REPROTEST_HELPER") != "1" {
		return
	}
	for i, arg := range os.Args {
		if arg == "--" && i+1 < len(os.Args) {
			os.Exit(Main(t.Context(), os.Args[i+1:], "test", "test"))
		}
	}
	t.Fatal("missing helper args")
}

func TestGustReprotestWrappingAndPassThrough(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	writeExe := func(name, content string) {
		t.Helper()
		p := filepath.Join(bin, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\nset -eu\n"+content+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}

	// Build a real Gust binary so the zig/cargo/rustc wrappers invoke gust directly.
	gustBin := filepath.Join(root, "gust")
	if out, err := exec.Command("go", "build", "-o", gustBin, "../../cmd/gust").CombinedOutput(); err != nil {
		t.Fatalf("build gust: %v\n%s", err, out)
	}

	// Recording ccache and fake cc.
	ccLog := filepath.Join(root, "cc.log")
	writeExe("ccache", `printf 'ccache:%s\n' "${1##*/}" >> "`+ccLog+`"; exec "$@"`)
	writeExe("cc", `printf 'cc:%s:%s\n' "${SOURCE_DATE_EPOCH-unset}" "${TZ-unset}" >> "`+ccLog+`"`)

	// Recording reprotest test double that mimics null server running build_command
	// in two differently-named directories with varied HOME/TZ/LC_ALL/SOURCE_DATE_EPOCH.
	reproLog := filepath.Join(root, "repro.log")
	writeExe("reprotest", `
printf 'ARGS=%s\n' "$*" >> "`+reproLog+`"
case "${1:-}" in
  --help|--version) printf 'reprotest-help\n'; exit 0 ;;
esac
for arg do
  if [ "$arg" = "EXIT37" ]; then exit 37; fi
  if [ "$arg" = "CHECK_CLEAN_ENV" ]; then
    printf 'TRAD=%s|REPRO=%s|FIRST=%s\n' "${GUST_INTERNAL_TRAD_DIR-unset}" "${GUST_INTERNAL_REPRO_DIR-unset}" "$(printf '%s' "$PATH" | cut -d: -f1)" >> "`+reproLog+`"
    exit 0
  fi
done
cmd="$1"
dirA="`+filepath.Join(root, "ctrl")+`"
dirB="`+filepath.Join(root, "much-longer-exp")+`"
mkdir -p "$dirA" "$dirB"
(cd "$dirA" && HOME="`+filepath.Join(root, "homeA")+`" TZ=UTC LC_ALL=C SOURCE_DATE_EPOCH=1000 sh -ec "$cmd")
(cd "$dirB" && HOME="`+filepath.Join(root, "homeB")+`" TZ=Pacific/Auckland LC_ALL=C.UTF-8 SOURCE_DATE_EPOCH=2000 sh -ec "$cmd")
`)

	runGust := func(gustArgs ...string) (int, string, string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, gustBin, gustArgs...)
		cmd.Env = []string{
			"PATH=" + bin + ":/usr/bin:/bin",
			"HOME=" + filepath.Join(root, "host-home"),
			"TMPDIR=" + root,
			"GUST_CACHE_DIR=" + filepath.Join(root, "cache"),
			"GUST_WORKERS=off",
			"LC_ALL=C",
		}
		var out, errBuf bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errBuf
		err := cmd.Run()
		code := 0
		if err != nil {
			if cmd.ProcessState == nil {
				t.Fatalf("failed to start %v: %v", gustArgs, err)
			}
			code = cmd.ProcessState.ExitCode()
		}
		return code, out.String(), errBuf.String()
	}

	// 1. Wraps cc inside reprotest while preserving each run's SOURCE_DATE_EPOCH and TZ.
	_ = os.Remove(ccLog)
	code, _, stderr := runGust("reprotest", "cc -c a.c", "a.o")
	if code != 0 {
		t.Fatalf("gust reprotest cc failed (%d): %s", code, stderr)
	}
	gotCC, err := os.ReadFile(ccLog)
	if err != nil {
		t.Fatal(err)
	}
	wantCC := "ccache:cc\ncc:1000:UTC\nccache:cc\ncc:2000:Pacific/Auckland\n"
	if string(gotCC) != wantCC {
		t.Fatalf("cc log = %q, want %q", gotCC, wantCC)
	}

	// 2. Non-null virtual server passes through without injecting host shims.
	_ = os.Remove(reproLog)
	code, _, stderr = runGust("--trace", "reprotest", "CHECK_CLEAN_ENV", "a.o", "--", "chroot", "/srv/sid")
	if code != 0 {
		t.Fatalf("chroot pass-through failed (%d): %s", code, stderr)
	}
	gotRepro, _ := os.ReadFile(reproLog)
	if !strings.Contains(string(gotRepro), "TRAD=unset|REPRO=unset|FIRST="+bin) || !strings.Contains(stderr, "virtual server chroot") {
		t.Fatalf("chroot leaked shims: log=%q stderr=%q", gotRepro, stderr)
	}

	// 3. --help and --no-cache pass through cleanly.
	code, stdout, _ := runGust("reprotest", "--help")
	if code != 0 || stdout != "reprotest-help\n" {
		t.Fatalf("--help got (%d, %q)", code, stdout)
	}
	_ = os.Remove(reproLog)
	code, _, _ = runGust("--no-cache", "reprotest", "CHECK_CLEAN_ENV", "a.o")
	gotRepro, _ = os.ReadFile(reproLog)
	if code != 0 || !strings.Contains(string(gotRepro), "TRAD=unset|REPRO=unset") {
		t.Fatalf("--no-cache leaked shims: (%d, %q)", code, gotRepro)
	}

	// 4. Exit code propagation.
	code, _, _ = runGust("reprotest", "EXIT37", "a.o")
	if code != 37 {
		t.Fatalf("expected exit 37, got %d", code)
	}

	// 5. Missing reprotest returns 127.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	missingCmd := exec.CommandContext(ctx, exe, "-test.run=^TestReprotestHelper$", "--", "reprotest", "make", "a.o")
	missingCmd.Env = []string{"PATH=" + t.TempDir(), "GUST_TEST_REPROTEST_HELPER=1"}
	_ = missingCmd.Run()
	if missingCmd.ProcessState == nil || missingCmd.ProcessState.ExitCode() != 127 {
		t.Fatalf("expected exit 127 when reprotest missing, got %v", missingCmd.ProcessState)
	}
}

func TestGustReprotestRealZig(t *testing.T) {
	zigExe, err := exec.LookPath("zig")
	if err != nil {
		t.Skip("zig not installed")
	}
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	gustBin := filepath.Join(root, "gust")
	if out, err := exec.Command("go", "build", "-o", gustBin, "../../cmd/gust").CombinedOutput(); err != nil {
		t.Fatalf("build gust: %v\n%s", err, out)
	}
	if err := os.Symlink(zigExe, filepath.Join(bin, "zig")); err != nil {
		t.Fatal(err)
	}

	// Fake reprotest running build_command in two differently-named directories
	// with identical SOURCE_DATE_EPOCH and varied TZ/LC_ALL/HOME/umask, then
	// comparing the resulting object files byte-for-byte.
	reproScript := `#!/bin/sh
set -eu
cmd="$1"
tag="${TEST_TAG:-default}"
dirA="` + root + `/ctrl-$tag"
dirB="` + root + `/much-longer-exp-dir-$tag"
mkdir -p "$dirA" "$dirB"
printf 'pub export fn answer() i32 { return 42; }\n' > "$dirA/mod.zig"
cp "$dirA/mod.zig" "$dirB/mod.zig"
(cd "$dirA" && umask 022 && HOME="` + filepath.Join(root, "hA") + `" TZ=UTC LC_ALL=C SOURCE_DATE_EPOCH=1700000000 sh -ec "$cmd")
(cd "$dirB" && umask 077 && HOME="` + filepath.Join(root, "hB") + `" TZ=Pacific/Auckland LC_ALL=C.UTF-8 SOURCE_DATE_EPOCH=1700000000 sh -ec "$cmd")
cmp "$dirA/mod.o" "$dirB/mod.o"
`
	if err := os.WriteFile(filepath.Join(bin, "reprotest"), []byte(reproScript), 0700); err != nil {
		t.Fatal(err)
	}

	// Both plain `zig` and explicit `gust zig` inside reprotest must succeed,
	// share the cache across varied paths/HOME/TZ/LC_ALL/umask, and produce
	// byte-for-byte identical objects with no recursion.
	zgc := filepath.Join(root, "zgc")
	for _, tc := range []struct {
		name, cmd, wantFirst, wantSecond string
	}{
		{"plain-zig", "zig build-obj mod.zig -Osmall -target x86_64-linux-musl -mcpu baseline -femit-bin=mod.o", `"event":"local"`, `"event":"hit"`},
		{"explicit-gust-zig", filepath.Join(root, "gust") + " zig build-obj mod.zig -Osmall -target x86_64-linux-musl -mcpu baseline -femit-bin=mod.o", `"event":"local"`, `"event":"hit"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, gustBin, "--local", "--trace=json", "reprotest", tc.cmd, "mod.o")
			cmd.Env = []string{
				"PATH=" + bin + ":/usr/bin:/bin",
				"HOME=" + filepath.Join(root, "host-"+tc.name),
				"TMPDIR=" + root,
				"GUST_CACHE_DIR=" + filepath.Join(root, "cache-"+tc.name),
				"ZIG_GLOBAL_CACHE_DIR=" + zgc,
				"GUST_WORKERS=off",
				"LC_ALL=C",
				"TEST_TAG=" + tc.name,
			}
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%s failed: %v\n%s", tc.name, err, out)
			}
			s := string(out)
			if !strings.Contains(s, tc.wantFirst) || !strings.Contains(s, tc.wantSecond) {
				t.Fatalf("%s expected %s and %s in trace:\n%s", tc.name, tc.wantFirst, tc.wantSecond, s)
			}
		})
	}
}
