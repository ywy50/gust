package linker

import (
	"bytes"
	"context"
	"debug/elf"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestEligibility(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	header := func(typ elf.Type, machine elf.Machine) string {
		var h [64]byte
		copy(h[:], elf.ELFMAG)
		h[elf.EI_CLASS], h[elf.EI_DATA] = byte(elf.ELFCLASS64), byte(elf.ELFDATA2LSB)
		binary.LittleEndian.PutUint16(h[16:18], uint16(typ))
		binary.LittleEndian.PutUint16(h[18:20], uint16(machine))
		h[elf.EI_VERSION], h[20] = 1, 1
		return string(h[:])
	}
	for name, body := range map[string]string{
		"main.c": "int main(void) { return 0; }", "nested.rsp": "@driver.rsp", "driver.rsp": "-fuse-ld=bfd",
		"object.rsp": "\"one two.o\" -L lib -la -o result", "one two.o": header(elf.ET_REL, host),
		"lib.a": "!<arch>\n", "lib.so.1": header(elf.ET_DYN, host), "ldscript.so": "GROUP(lib.so.1)",
		"cross.o": header(elf.ET_REL, elf.EM_ARM), "misnamed.o": header(elf.ET_DYN, host),
		"thin.o": "BC\xc0\xde1234", "loop.rsp": "@loop.rsp", "short.o": "x", "unsafe.ld": "SECTIONS {}",
	} {
		if err := os.WriteFile(name, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{
		{"main.c"}, {"one two.o", "lib.so.1", "lib.a", "-pthread", "-Wl,-z,now,-z,relro"}, {"@object.rsp"},
		{"main.c", "-Wall", "-Wextra", "-g", "-O2", "-std=c11", "-DVALUE=1", "-lm", "-I.", "-o", "main"},
		{"main.c", "-shared", "-fPIC", "-Wl,-soname,lib.so.1,--as-needed,--version-script=version.map,-rpath,$ORIGIN"},
	} {
		if reason := eligible(args); reason != "" {
			t.Errorf("%q skipped: %s", args, reason)
		}
	}
	for _, arg := range []string{
		"-c", "-M", "-S", "-E", "-fsyntax-only", "-fuse-ld=lld", "--ld-path=/usr/bin/ld", "-Bfoo", "-T",
		"-Wl,-Tscript", "-Wl,-plugin,x", "-Xlinker", "-Wl,-z", "-Wl,-rpath,@secret", "-Wl,--script=xx", "-Wl,@rsp",
		"-static-pie", "-static", "-m32", "-m64", "-specs=x", "-fplugin=xx", "-flto", "--target=arm", "--sysroot=/other", "-r",
		"@nested.rsp", "@loop.rsp", "@missing", "-", "short.o", "thin.o", "unsafe.ld", "ldscript.so", "missing.so", "-o", "--", ".",
		"cross.o", "misnamed.o",
	} {
		if reason := eligible([]string{"main.c", arg}); reason == "" {
			t.Errorf("accepted %s", arg)
		}
	}
	if eligible(nil) == "" {
		t.Fatal("no inputs")
	}
	t.Setenv("LIBRARY_PATH", "")
	for _, args := range [][]string{
		{"lib.a", "one two.o"}, {"lib.a", "main.c"}, {"lib.a", "lib.so.1"},
		{"lib.a", "-lm"}, {"lib.a", "lib.a"}, {"-lm", "main.c"},
		{"-l", ":lib.a", "main.c", "-L", "."},
		{"-Wl,--start-group", "lib.a", "main.c", "-Wl,--end-group"},
		{"-Wl,--whole-archive,--no-whole-archive", "lib.a", "main.c"},
		{"-Wl,--whole-archive", "lib.a", "main.c"},
	} {
		if reason := eligible(args); reason != archiveOrder {
			t.Errorf("%q: expected order guard, got %q", args, reason)
		}
	}
	for _, args := range [][]string{
		{"-l:lib.so.1", "main.c", "-L."},
		{"-Wl,--whole-archive", "lib.a", "-l:lib.a", "-L.", "-Wl,--no-whole-archive", "main.c"},
		{"main.c", "-L.", "-l", ":lib.a", "-o", "app"},
	} {
		if reason := eligible(args); reason != "" {
			t.Errorf("%q skipped: %s", args, reason)
		}
	}
	if eligible([]string{"-L=/lib", "-lm", "main.c"}) == "" || eligible([]string{"-Wl,--whole-archive=1", "lib.a", "main.c"}) == "" {
		t.Fatal("ambiguous archive options")
	}
	t.Setenv("LIBRARY_PATH", ":missing")
	if eligible([]string{"main.c", "-l:ldscript.so"}) != "unsupported project library" ||
		eligible([]string{"-l:lib.so.1", "main.c"}) != archiveOrder {
		t.Fatal("LIBRARY_PATH cannot establish the driver's search order")
	}
	if reason := eligible([]string{"main.c", "-Wl,--dependency-file=link.d"}); reason != "preserve linker dependency file" {
		t.Fatal(reason)
	}
	for _, flag := range []string{"-Wl,libbase.so", "-Wl,@driver.rsp", "-Xlinker", "-Wl,one.o", "-Wl,--unknown", "--foo"} {
		if eligible([]string{"main.c", flag}) == "" {
			t.Fatal("admitted opaque forwarded flag", flag)
		}
	}
	if err := os.WriteFile("gc.rsp", []byte("main.c -Wl,--gc-sections"), 0600); err != nil {
		t.Fatal(err)
	}
	if !gcSections([]string{"@gc.rsp"}) {
		t.Fatal("section collection hidden in response file")
	}
	if gcSections([]string{"main.c", "-Wl,-z,now"}) {
		t.Fatal("spurious section collection")
	}
	if os.Geteuid() != 0 {
		if err := os.Chmod("one two.o", 0000); err != nil {
			t.Fatal(err)
		}
		if linkInput("one two.o") {
			t.Fatal("unreadable input")
		}
	}
}

func clearOverrides(t *testing.T) {
	t.Helper()
	for _, key := range []string{"LD", "LD_PRELOAD", "LD_AUDIT", "LDEMULATION", "GNUTARGET", "COMPILER_PATH", "GCC_EXEC_PREFIX", "CCC_OVERRIDE_OPTIONS", "COLLECT_GCC", "LD_RUN_PATH"} {
		t.Setenv(key, "")
		os.Unsetenv(key)
	}
	t.Setenv("GUST_CACHE_DIR", t.TempDir())
}

func TestRunDecisions(t *testing.T) {
	clearOverrides(t)
	driver, _ := exec.LookPath("gcc")
	ctx := t.Context()
	var trace bytes.Buffer
	opts := Options{Trace: true, TraceWriter: &trace}
	check := func(want int, handled bool, reason string, args ...string) {
		t.Helper()
		trace.Reset()
		got, ok := Run(ctx, driver, args, opts)
		if got != want || ok != handled || !strings.Contains(trace.String(), reason) {
			t.Fatalf("got %v %v %q, want %v %v %q", got, ok, trace.String(), want, handled, reason)
		}
	}
	t.Setenv("GUST_LINKER", "default")
	check(0, false, "")
	t.Setenv("GUST_LINKER", "auto")
	check(0, false, "", "-c", "missing.c")
	check(0, false, "explicit linker", "-fuse-ld=gold")
	source := filepath.Join(t.TempDir(), "main.c")
	if err := os.WriteFile(source, nil, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GUST_LINKER", "mold")
	check(0, false, "mold may retain imports", source, "-Wl,--gc-sections")
	t.Setenv("GUST_LINKER", "auto")
	saved := os.Getenv("PATH")
	t.Setenv("PATH", t.TempDir())
	check(0, false, "mold may retain imports", source, "-Wl,--gc-sections", "-lfoo", "-Wl,-z,relro")
	t.Setenv("PATH", saved)
	opts.Rust = true
	t.Setenv("GUST_LINKER", "wild")
	check(0, false, "Wild cannot preserve external library bindings", "-lbase")
	check(0, false, "Wild cannot preserve external library bindings", "libother.so.1")
	if wildRisk([]string{"-shared", "base.o", "-Wl,-soname,libbase.so", "-o", "libbase.so"}) != "" || wildRisk([]string{"@" + t.TempDir()}) == "" {
		t.Fatal("failed to distinguish output and input libraries")
	}
	response := filepath.Join(t.TempDir(), "objects.rsp")
	if err := os.WriteFile(response, []byte("other.o ./copy.o"), 0600); err != nil {
		t.Fatal(err)
	}
	check(0, false, "Wild merges repeated object paths", "copy.o", "@"+response)
	t.Setenv("GUST_LINKER", "auto")
	t.Setenv("LD", "project-ld")
	check(0, false, "explicit LD")
	t.Setenv("LD", "")
	t.Setenv("GUST_LINKER", "unknown")
	check(2, true, "")
	t.Setenv("GUST_LINKER", "auto")
	t.Setenv("PATH", t.TempDir())
	if _, err := driverKind(ctx, driver); err == nil {
		check(0, false, "no verified linker")
		t.Setenv("GUST_LINKER", "lld")
		check(2, true, "no native ld.lld")
	}
	driver = "/missing"
	check(0, false, "requires a native")
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	ctx = canceled
	check(130, true, "")
}

func TestRunNative(t *testing.T) {
	clearOverrides(t)
	ctx := t.Context()
	driver, _ := exec.LookPath("gcc")
	if _, err := Probe(ctx, driver, "lld"); err != nil {
		t.Skip(err)
	}
	t.Chdir(t.TempDir())
	if err := os.WriteFile("main.c", []byte("int main(void) {return 0;}"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GUST_LINKER", "lld")
	var trace bytes.Buffer
	opts := Options{Trace: true, TraceWriter: &trace}
	if code, ok := Run(ctx, driver, []string{"main.c", "-o", "app"}, opts); !ok || code != 0 || !strings.Contains(trace.String(), "lld   selected") || !native("app") {
		t.Fatal(code, ok, trace.String())
	}
	if err := exec.CommandContext(ctx, "./app").Run(); err != nil {
		t.Fatal(err)
	}
	trace.Reset()
	opts.Rust = true
	t.Setenv("GUST_LINKER", "auto")
	if code, ok := Run(ctx, driver, []string{"main.c", "-o", "second"}, opts); !ok || code != 0 || !strings.Contains(trace.String(), "lld   selected") {
		t.Fatal(code, ok, trace.String())
	}
}

func TestRetry(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GUST_CACHE_DIR", dir)
	driver := filepath.Join(dir, "driver")
	const script = `#!/bin/sh
printf '%s\n' "$*" >> "$LOG"
case "$1" in
	cancel) kill -TERM $$ ;;
	fail) echo original >&2; exit 42 ;;
	pass) echo warning >&2; echo output ;;
	*) echo hidden >&2; echo hidden; exit 1 ;;
esac
`
	if err := os.WriteFile(driver, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		first, second  string
		exit           int
		canceled, rust bool
		want           string
	}{
		{"pass", "", 0, false, false, "pass flag\n"},
		{"cancel", "", 143, false, false, "cancel flag\n"},
		{"fast", "pass", 0, false, true, "fast flag\npass\n"},
		{"fast", "pass", 0, false, false, "fast flag\npass\n"},
		{"fast", "fail", 42, false, false, "fast flag\nfail\n"},
		{"fast", "pass", 130, true, false, ""},
	} {
		log := filepath.Join(t.TempDir(), "calls")
		t.Setenv("LOG", log)
		ctx, cancel := context.WithCancel(t.Context())
		if tc.canceled {
			cancel()
		}
		opts := Options{Original: []string{tc.second}, Rust: tc.rust}
		code := attempt(ctx, driver, []string{tc.first}, "mold", "flag", opts)
		cancel()
		data, _ := os.ReadFile(log)
		if code != tc.exit || string(data) != tc.want {
			t.Fatalf("%+v got %d %s", tc, code, data)
		}
	}
	if code := attempt(t.Context(), driver, []string{"fast"}, "lld", "flag", Options{}); code != 1 {
		t.Fatal(code)
	}
	var trace bytes.Buffer
	if code := attempt(t.Context(), driver, []string{"pass"}, "mold", "flag", Options{
		Rust: true, Original: []string{"fail"}, Trace: true, TraceWriter: &trace,
		Verify: func(name string) error { return errors.New("unverified " + name) },
	}); code != 42 || !strings.Contains(trace.String(), "unverified mold") {
		t.Fatal(code, trace.String())
	}
	if code := attempt(t.Context(), "/missing", nil, "lld", "flag", Options{}); code != 126 {
		t.Fatal(code)
	}
	t.Setenv("TMPDIR", filepath.Join(dir, "missing"))
	if code := attempt(t.Context(), driver, []string{"fail"}, "lld", "flag", Options{}); code != 42 {
		t.Fatal(code)
	}
}
