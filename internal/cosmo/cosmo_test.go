package cosmo

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gust/internal/store"
)

func TestIdentifyAndMangle(t *testing.T) {
	for _, tc := range []struct {
		path string
		ok   bool
		fat  bool
		arch string
		cxx  bool
	}{
		{"/opt/cosmo/bin/cosmocc", true, true, "", false},
		{"cosmoc++", true, true, "", true},
		{"unknown-unknown-cosmo-cc", true, true, "", false},
		{"unknown-unknown-cosmo-c++", true, true, "", true},
		{"x86_64-unknown-cosmo-cc", true, false, "x86_64", false},
		{"x86_64-unknown-cosmo-c++", true, false, "x86_64", true},
		{"aarch64-unknown-cosmo-cc", true, false, "aarch64", false},
		{"aarch64-unknown-cosmo-c++", true, false, "aarch64", true},
		{"gcc", false, false, "", false},
		{"clang++", false, false, "", false},
	} {
		d, ok := Identify(tc.path)
		if ok != tc.ok || d.Fat != tc.fat || d.Arch != tc.arch || d.CXX != tc.cxx {
			t.Errorf("Identify(%q) = (%+v, %v), want ok=%v fat=%v arch=%q cxx=%v",
				tc.path, d, ok, tc.ok, tc.fat, tc.arch, tc.cxx)
		}
		if IsDriver(tc.path) != tc.ok {
			t.Errorf("IsDriver(%q) = %v, want %v", tc.path, !tc.ok, tc.ok)
		}
	}

	for _, tc := range []struct{ in, want string }{
		{"foo.o", ".aarch64/foo.o"},
		{"build/foo.o", "build/.aarch64/foo.o"},
		{"/abs/build/foo.o", "/abs/build/.aarch64/foo.o"},
	} {
		if got := MangleArchPath(tc.in, "aarch64"); got != tc.want {
			t.Errorf("MangleArchPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestParse(t *testing.T) {
	fat, _ := Identify("cosmocc")
	x86, _ := Identify("x86_64-unknown-cosmo-cc")
	arm, _ := Identify("aarch64-unknown-cosmo-c++")

	inv, err := Parse(fat, "/work", []string{"-O2", "-mcosmo", "-mtiny", "-Xx86_64-msse3", "-Xaarch64-DARM_ONLY=1", "-MMD", "-MT", "out/a.o", "-MF", "out/a.d", "-c", "-o", "out/a.o", "src/a.c"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if inv.PrimaryObj != "/work/out/a.o" || inv.CompanionObj != "/work/out/.aarch64/a.o" {
		t.Fatalf("unexpected objects: %q %q", inv.PrimaryObj, inv.CompanionObj)
	}
	if inv.PrimaryDep != "/work/out/a.d" || inv.CompanionDep != "/work/out/.aarch64/a.d" || !inv.DepRequired {
		t.Fatalf("unexpected depfiles: %q %q req=%v", inv.PrimaryDep, inv.CompanionDep, inv.DepRequired)
	}
	if !inv.MCosmo || inv.Mode != "tiny" || inv.Opt != "-O2" {
		t.Fatalf("unexpected mode/opt: %+v", inv)
	}
	if !slices.Equal(inv.X86PrepFlags, []string{"-msse3"}) || !slices.Equal(inv.ArmPrepFlags, []string{"-DARM_ONLY=1"}) {
		t.Fatalf("unexpected arch flags: x86=%v arm=%v", inv.X86PrepFlags, inv.ArmPrepFlags)
	}

	// Default output path & default depfile on fat driver with -o vs without -o.
	inv2, err := Parse(fat, "/work", []string{"-c", "-MD", "src/foo.c"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if inv2.PrimaryObj != "/work/foo.o" || inv2.PrimaryDep != "/work/foo.d" || inv2.CompanionDep != "/work/.aarch64/foo.d" {
		t.Fatalf("unexpected default paths: %+v", inv2)
	}
	inv3, err := Parse(fat, "/work", []string{"-c", "-MD", "-o", "obj/foo.o", "src/foo.c"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if inv3.PrimaryDep != "/work/obj/foo.o.d" || inv3.CompanionDep != "/work/obj/.aarch64/foo.o.d" {
		t.Fatalf("unexpected -o default dep paths: %+v", inv3)
	}

	// Single-arch drivers.
	invX86, err := Parse(x86, "/work", []string{"-c", "-MD", "-o", "a.o", "a.c"}, []string{"COSMOS=/opt/cosmos"})
	if err != nil {
		t.Fatal(err)
	}
	if invX86.CompanionObj != "" || invX86.Cosmos != "/opt/cosmos" || invX86.DepRequired {
		t.Fatalf("unexpected x86 inv: %+v", invX86)
	}
	invArm, err := Parse(arm, "/work", []string{"-c", "-MD", "-o", "a.o", "a.cc"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !invArm.CXX || !invArm.DepRequired || invArm.PrimaryDep != "/work/a.d" {
		t.Fatalf("unexpected arm inv: %+v", invArm)
	}

	// Ineligible cases must all be rejected so they pass through.
	for _, tc := range []struct {
		name   string
		driver Driver
		args   []string
		env    []string
	}{
		{"link", fat, []string{"-o", "app", "a.o"}, nil},
		{"compile-and-link", fat, []string{"-o", "app", "a.c"}, nil},
		{"preprocess", fat, []string{"-E", "a.c"}, nil},
		{"deps-only", fat, []string{"-M", "a.c"}, nil},
		{"asm", fat, []string{"-S", "-c", "a.c"}, nil},
		{"stdin", fat, []string{"-c", "-x", "c", "-o", "a.o", "-"}, nil},
		{"response-file", fat, []string{"-c", "@args.rsp", "a.c"}, nil},
		{"space-in-fat-arg", fat, []string{"-c", "-DMSG=hello world", "a.c"}, nil},
		{"mq-fat", fat, []string{"-c", "-MD", "-MQ", "a.o", "a.c"}, nil},
		{"march-native", fat, []string{"-c", "-march=native", "a.c"}, nil},
		{"unknown-flag", fat, []string{"-c", "-fplugin=evil.so", "a.c"}, nil},
		{"objc", fat, []string{"-c", "-ObjC", "a.c"}, nil},
		{"wa-flag", fat, []string{"-c", "-Wa,-I,foo", "a.c"}, nil},
		{"buildlog", fat, []string{"-c", "a.c"}, []string{"BUILDLOG=/tmp/log"}},
		{"deps-output-env", fat, []string{"-c", "a.c"}, []string{"DEPENDENCIES_OUTPUT=/tmp/d"}},
		{"multi-source", fat, []string{"-c", "a.c", "b.c"}, nil},
		{"clock-macro-define", fat, []string{"-c", "-DWHEN=__DATE__", "a.c"}, nil},
		{"mclang-on-cross", x86, []string{"-c", "-mclang", "a.c"}, nil},
	} {
		if _, err := Parse(tc.driver, "/work", tc.args, tc.env); err == nil {
			t.Errorf("%s: expected ineligible error, got nil", tc.name)
		}
	}
}

func TestParseDepfile(t *testing.T) {
	raw := []byte("out/main.o: src/main.c \\\n  include/foo\\ bar.h \\\r\n  /abs/sys.h include/dollar$$.h\n# comment\n")
	got, err := ParseDepfile(raw, "/proj")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"/abs/sys.h",
		"/proj/include/dollar$.h",
		"/proj/include/foo bar.h",
		"/proj/src/main.c",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("ParseDepfile = %q, want %q", got, want)
	}
}

// mockToolchain installs a self-contained fake Cosmopolitan toolchain layout
// under root so unit tests exercise fingerprinting, two-leg discovery, caching,
// invalidation, error handling and corruption recovery offline.
type mockToolchain struct {
	t      *testing.T
	root   string
	bin    string
	calls  string
	script string
}

func newMockToolchain(t *testing.T) *mockToolchain {
	t.Helper()
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	for _, d := range []string{
		bin,
		filepath.Join(root, "include"),
		filepath.Join(root, "libexec", "gcc", "x86_64-linux-cosmo", "16.2.0"),
		filepath.Join(root, "libexec", "gcc", "aarch64-linux-cosmo", "16.2.0"),
	} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	m := &mockToolchain{
		t:     t,
		root:  root,
		bin:   bin,
		calls: filepath.Join(root, "calls.log"),
	}
	// Dummy helper & backend binaries for fingerprinting.
	for _, p := range []string{
		filepath.Join(bin, "fixupobj"),
		filepath.Join(bin, "tlscc"),
		filepath.Join(bin, "mktemper"),
		filepath.Join(root, "libexec", "clang"),
		filepath.Join(root, "libexec", "gcc", "x86_64-linux-cosmo", "16.2.0", "cc1"),
		filepath.Join(root, "libexec", "gcc", "x86_64-linux-cosmo", "16.2.0", "cc1plus"),
		filepath.Join(root, "libexec", "gcc", "x86_64-linux-cosmo", "16.2.0", "as"),
		filepath.Join(root, "libexec", "gcc", "aarch64-linux-cosmo", "16.2.0", "cc1"),
		filepath.Join(root, "libexec", "gcc", "aarch64-linux-cosmo", "16.2.0", "cc1plus"),
		filepath.Join(root, "libexec", "gcc", "aarch64-linux-cosmo", "16.2.0", "as"),
	} {
		if err := os.WriteFile(p, []byte("bin:"+filepath.Base(p)), 0755); err != nil {
			t.Fatal(err)
		}
	}

	// Underlying probe compilers: emit arch-specific headers in -MF depfile.
	probeBody := func(arch string) string {
		return `#!/bin/sh
set -eu
mf=""
src=""
while [ $# -gt 0 ]; do
  case "$1" in
    -MF) mf=$2; shift 2 ;;
    -M|-D*|-U*|-std=*|-nostdinc|-mno-*|-mlong-*|-fsigned-char|--target=*|-O*) shift ;;
    -include|-isystem|-I|-iquote|-idirafter|-imacros|-x) shift 2 ;;
    -*) shift ;;
    *) src=$1; shift ;;
  esac
done
deps="$src"
if [ -f "common.h" ]; then deps="$deps common.h"; fi
if [ "` + arch + `" = "x86_64" ] && [ -f "x86_only.h" ]; then deps="$deps x86_only.h"; fi
if [ "` + arch + `" = "aarch64" ] && [ -f "arm_only.h" ]; then deps="$deps arm_only.h"; fi
printf 'obj.o: %s\n' "$deps" > "$mf"
`
	}
	for _, name := range []string{"x86_64-linux-cosmo-gcc", "x86_64-linux-cosmo-g++"} {
		m.writeExec(filepath.Join(bin, name), probeBody("x86_64"))
	}
	for _, name := range []string{"aarch64-linux-cosmo-gcc", "aarch64-linux-cosmo-g++"} {
		m.writeExec(filepath.Join(bin, name), probeBody("aarch64"))
	}
	// Fake clang probe checks --target=...
	m.writeExec(filepath.Join(root, "libexec", "clang"), `#!/bin/sh
set -eu
arch=x86_64
mf=""
src=""
while [ $# -gt 0 ]; do
  case "$1" in
    --target=*) arch=${1#--target=}; shift ;;
    -MF) mf=$2; shift 2 ;;
    -include|-isystem|-I|-iquote|-idirafter|-imacros|-x) shift 2 ;;
    -*) shift ;;
    *) src=$1; shift ;;
  esac
done
deps="$src"
if [ -f "common.h" ]; then deps="$deps common.h"; fi
if [ "$arch" = "x86_64" ] && [ -f "x86_only.h" ]; then deps="$deps x86_only.h"; fi
if [ "$arch" = "aarch64" ] && [ -f "arm_only.h" ]; then deps="$deps arm_only.h"; fi
printf 'obj.o: %s\n' "$deps" > "$mf"
`)

	// Fake fat cosmocc driver.
	m.writeExec(filepath.Join(bin, "cosmocc"), `#!/bin/sh
set -eu
printf 'call:%s:%s\n' "${0##*/}" "$*" >> "`+m.calls+`"
out=""
mf=""
md=0
src=""
fail=0
warn=0
mode="${MODE:-}"
while [ $# -gt 0 ]; do
  case "$1" in
    -o) out=$2; shift 2 ;;
    -o*) out=${1#-o}; shift ;;
    -MF) mf=$2; shift 2 ;;
    -MD|-MMD) md=1; shift ;;
    -MT) shift 2 ;;
    -mtiny) mode=tiny; shift ;;
    -DFAIL=1) fail=1; shift ;;
    -DWARN=1) warn=1; shift ;;
    -*) shift ;;
    *) src=$1; shift ;;
  esac
done
if [ "$fail" -eq 1 ]; then
  echo "mock compiler error" >&2
  exit 7
fi
if [ "$warn" -eq 1 ]; then
  echo "mock compiler warning" >&2
fi
if [ -z "$out" ]; then out="${src%.*}.o"; fi
dir=$(dirname "$out")
base=$(basename "$out")
mkdir -p "$dir/.aarch64"
x86h=""; [ -f x86_only.h ] && x86h=$(cat x86_only.h)
armh=""; [ -f arm_only.h ] && armh=$(cat arm_only.h)
printf 'x86:%s:%s:%s' "$mode" "$(cat "$src")" "$x86h" > "$out"
printf 'arm:%s:%s:%s' "$mode" "$(cat "$src")" "$armh" > "$dir/.aarch64/$base"
if [ "$md" -eq 1 ]; then
  dep=${mf:-"$out.d"}
  ddir=$(dirname "$dep")
  dbase=$(basename "$dep")
  mkdir -p "$ddir/.aarch64"
  printf '%s: %s x86_only.h\n' "$out" "$src" > "$dep"
  printf '%s: %s arm_only.h\n' "$out" "$src" > "$ddir/.aarch64/$dbase"
fi
`)
	if err := os.Symlink("cosmocc", filepath.Join(bin, "cosmoc++")); err != nil {
		t.Fatal(err)
	}

	// Fake single-arch cosmocross driver.
	m.writeExec(filepath.Join(bin, "cosmocross"), `#!/bin/sh
set -eu
printf 'call:%s:%s\n' "${0##*/}" "$*" >> "`+m.calls+`"
out=""
src=""
while [ $# -gt 0 ]; do
  case "$1" in
    -o) out=$2; shift 2 ;;
    -o*) out=${1#-o}; shift ;;
    -*) shift ;;
    *) src=$1; shift ;;
  esac
done
if [ -z "$out" ]; then out="${src%.*}.o"; fi
mkdir -p "$(dirname "$out")"
printf 'single:%s:%s:%s' "${0##*/}" "${COSMOS:-}" "$(cat "$src")" > "$out"
`)
	if err := os.Symlink("cosmocross", filepath.Join(bin, "x86_64-unknown-cosmo-cc")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("cosmocross", filepath.Join(bin, "aarch64-unknown-cosmo-cc")); err != nil {
		t.Fatal(err)
	}
	return m
}

func (m *mockToolchain) writeExec(path, body string) {
	m.t.Helper()
	if err := os.WriteFile(path, []byte(body), 0755); err != nil {
		m.t.Fatal(err)
	}
}

func (m *mockToolchain) callCount() int {
	b, err := os.ReadFile(m.calls)
	if err != nil {
		return 0
	}
	return strings.Count(string(b), "\n")
}

func TestCosmoCacheLifecycleAndInvalidation(t *testing.T) {
	m := newMockToolchain(t)
	s, err := store.Open(filepath.Join(t.TempDir(), "cache"))
	if err != nil {
		t.Fatal(err)
	}
	proj := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(proj, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("main.c", "int main(void){return 0;}\n")
	write("x86_only.h", "X86_V1")
	write("arm_only.h", "ARM_V1")
	if err := os.Mkdir(filepath.Join(proj, "build"), 0o755); err != nil {
		t.Fatal(err)
	}

	run := func(driver string, args, env []string) (int, Outcome, string, string) {
		t.Helper()
		var out, errBuf bytes.Buffer
		code, res := Run(t.Context(), s, proj, filepath.Join(m.bin, driver), args, env, nil, &out, &errBuf)
		return code, res, out.String(), errBuf.String()
	}

	// 1. Cold fat compile with -MMD -MF and warning on stderr.
	args := []string{"-c", "-DWARN=1", "-MMD", "-MT", "build/main.o", "-MF", "build/main.d", "-o", "build/main.o", "main.c"}
	code, res, _, errStr := run("cosmocc", args, nil)
	if code != 0 || res.Event != "local" || !strings.Contains(errStr, "mock compiler warning") {
		t.Fatalf("cold compile: code=%d res=%+v stderr=%q", code, res, errStr)
	}
	if m.callCount() != 1 {
		t.Fatalf("expected 1 compiler call, got %d", m.callCount())
	}
	read := func(name string) []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(proj, name))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	origX86 := read("build/main.o")
	origArm := read("build/.aarch64/main.o")
	origDepX86 := read("build/main.d")
	origDepArm := read("build/.aarch64/main.d")
	if !bytes.Contains(origX86, []byte("X86_V1")) || !bytes.Contains(origArm, []byte("ARM_V1")) ||
		len(origDepX86) == 0 || len(origDepArm) == 0 {
		t.Fatalf("cold compile wrote x86=%q arm=%q dep=%q/%q", origX86, origArm, origDepX86, origDepArm)
	}

	// 2. Clean build directory and verify warm cache hit restores ALL 4 files + warning without invoking compiler!
	if err := os.RemoveAll(filepath.Join(proj, "build")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(proj, "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	code, res2, _, errStr2 := run("cosmocc", args, nil)
	if code != 0 || res2.Event != "hit" || res2.Key != res.Key || errStr2 != errStr {
		t.Fatalf("warm hit: code=%d res=%+v stderr=%q", code, res2, errStr2)
	}
	if m.callCount() != 1 {
		t.Fatalf("compiler should not have run on hit, calls=%d", m.callCount())
	}
	for path, want := range map[string][]byte{
		"build/main.o":          origX86,
		"build/.aarch64/main.o": origArm,
		"build/main.d":          origDepX86,
		"build/.aarch64/main.d": origDepArm,
	} {
		got, err := os.ReadFile(filepath.Join(proj, path))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s mismatch: got=%q err=%v want=%q", path, got, err, want)
		}
	}

	// 3. Edit ONLY the aarch64 header -> must invalidate cache and update .aarch64/main.o!
	write("arm_only.h", "ARM_V2")
	code, resArm, _, _ := run("cosmocc", args, nil)
	if code != 0 || resArm.Event != "local" || resArm.Key == res.Key {
		t.Fatalf("aarch64 header edit did not miss: code=%d res=%+v", code, resArm)
	}
	gotArm := read("build/.aarch64/main.o")
	if !strings.Contains(string(gotArm), "ARM_V2") {
		t.Fatalf("expected updated aarch64 object, got %q", gotArm)
	}

	// 4. Edit ONLY the x86_64 header -> must invalidate cache!
	write("x86_only.h", "X86_V2")
	code, resX86, _, _ := run("cosmocc", args, nil)
	if code != 0 || resX86.Event != "local" || resX86.Key == resArm.Key {
		t.Fatalf("x86_64 header edit did not miss: code=%d res=%+v", code, resX86)
	}
	if gotX86 := read("build/main.o"); !bytes.Contains(gotX86, []byte("X86_V2")) {
		t.Fatalf("expected updated x86_64 object, got %q", gotX86)
	}

	// 5. MODE env change -> must produce distinct cache key!
	code, resMode, _, _ := run("cosmocc", args, []string{"MODE=tiny"})
	if code != 0 || resMode.Event != "local" || resMode.Key == resX86.Key {
		t.Fatalf("MODE env change did not miss: code=%d res=%+v", code, resMode)
	}
	if gotMode := read("build/main.o"); !bytes.Contains(gotMode, []byte("tiny")) {
		t.Fatalf("expected MODE=tiny object, got %q", gotMode)
	}

	// 6. Compiler error -> preserves exit code 7 & stderr, never cached!
	callsBefore := m.callCount()
	code, _, _, errFail := run("cosmocc", []string{"-c", "-DFAIL=1", "-o", "build/fail.o", "main.c"}, nil)
	if code != 7 || !strings.Contains(errFail, "mock compiler error") {
		t.Fatalf("expected exit 7, got %d stderr=%q", code, errFail)
	}
	code, _, _, _ = run("cosmocc", []string{"-c", "-DFAIL=1", "-o", "build/fail.o", "main.c"}, nil)
	if code != 7 || m.callCount() != callsBefore+2 {
		t.Fatalf("failed compile should not be cached: code=%d calls=%d", code, m.callCount())
	}

	// 7. Clock-dependent input -> passes through without caching!
	write("clock.c", `const char *when = __DATE__;`)
	code, resClock, _, _ := run("cosmocc", []string{"-c", "-o", "build/clock.o", "clock.c"}, nil)
	if code != 0 || resClock.Event != "pass" {
		t.Fatalf("clock-dependent input should pass through: code=%d res=%+v", code, resClock)
	}

	// 8. Corrupt cache blob -> recovers by recompiling!
	hitRec, ok := s.Lookup(resX86.Key)
	if !ok {
		t.Fatal("expected resX86 in store")
	}
	if err := os.WriteFile(s.Blob(hitRec.Files[0].Hash), []byte("corrupted!"), 0600); err != nil {
		t.Fatal(err)
	}
	code, resRecover, _, _ := run("cosmocc", args, nil)
	if code != 0 || resRecover.Event != "local" {
		t.Fatalf("expected local recovery after blob corruption: code=%d res=%+v", code, resRecover)
	}

	// 9. Single-arch driver + COSMOS env invalidation!
	code, resCross1, _, _ := run("x86_64-unknown-cosmo-cc", []string{"-c", "-o", "build/single.o", "main.c"}, []string{"COSMOS=/opt/c1"})
	if code != 0 || resCross1.Event != "local" {
		t.Fatalf("single-arch cold: %d %+v", code, resCross1)
	}
	code, resCrossHit, _, _ := run("x86_64-unknown-cosmo-cc", []string{"-c", "-o", "build/single.o", "main.c"}, []string{"COSMOS=/opt/c1"})
	if code != 0 || resCrossHit.Event != "hit" {
		t.Fatalf("single-arch hit: %d %+v", code, resCrossHit)
	}
	code, resCross2, _, _ := run("x86_64-unknown-cosmo-cc", []string{"-c", "-o", "build/single.o", "main.c"}, []string{"COSMOS=/opt/c2"})
	if code != 0 || resCross2.Event != "local" || resCross2.Key == resCross1.Key {
		t.Fatalf("COSMOS change should miss: %d %+v", code, resCross2)
	}

	// 10. Toolchain binary modification invalidates memoized fingerprint!
	if err := os.WriteFile(filepath.Join(m.bin, "fixupobj"), []byte("bin:fixupobj-v2-changed"), 0755); err != nil {
		t.Fatal(err)
	}
	code, resTool, _, _ := run("cosmocc", args, nil)
	if code != 0 || resTool.Event != "local" || resTool.Key == resX86.Key {
		t.Fatalf("toolchain binary change should invalidate cache: %d %+v", code, resTool)
	}
}

func TestColorFlag(t *testing.T) {
	device, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer device.Close()
	file, err := os.Create(filepath.Join(t.TempDir(), "log"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	term, compile := []string{"TERM=xterm"}, []string{"-c", "colors.c"}
	const always = "-fdiagnostics-color=always"
	for _, tc := range []struct {
		name      string
		args, env []string
		stderr    io.Writer
		want      string
	}{
		{"terminal", compile, term, device, always},
		{"file", compile, term, file, ""},
		{"buffer", compile, term, new(bytes.Buffer), ""},
		{"no terminal type", compile, nil, device, ""},
		{"dumb terminal", compile, []string{"TERM=dumb"}, device, ""},
		{"own choice", []string{"-fdiagnostics-color=never", "-c", "a.c"}, term, device, ""},
	} {
		if got := colorFlag(tc.args, tc.env, tc.stderr); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

type closedWriter struct{}

func (closedWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestCosmoHitReportsWriteFailure(t *testing.T) {
	m := newMockToolchain(t)
	s, err := store.Open(filepath.Join(t.TempDir(), "cache"))
	if err != nil {
		t.Fatal(err)
	}
	proj := t.TempDir()
	if err := os.WriteFile(filepath.Join(proj, "main.c"), []byte("int main(void){return 0;}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(proj, "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	args := []string{"-c", "-DWARN=1", "-o", "build/main.o", "main.c"}
	var out, errBuf bytes.Buffer
	code, res := Run(t.Context(), s, proj, filepath.Join(m.bin, "cosmocc"), args, nil, nil, &out, &errBuf)
	if code != 0 || res.Event != "local" {
		t.Fatalf("cold compile: code=%d res=%+v", code, res)
	}
	if err := os.RemoveAll(filepath.Join(proj, "build")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(proj, "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	code, res = Run(t.Context(), s, proj, filepath.Join(m.bin, "cosmocc"), args, nil, nil, io.Discard, closedWriter{})
	if code != 1 || res.Event != "hit" || res.Reason == "" {
		t.Fatalf("hit write failure: code=%d res=%+v", code, res)
	}
}
