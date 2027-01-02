package app

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"gust/internal/c3compile"
	"gust/internal/store"
)

func TestC3Delegation(t *testing.T) {
	f := newShellFixture(t)
	f.tool("c3c", `printf '%s\n' "$@"; echo warning >&2; exit 17`)
	for _, args := range [][]string{{"c3c", "compile-run", "a b.c3"}, {"--no-cache", "c3c", "compile-run", "a b.c3"}} {
		out, diag := f.run(17, args...)
		if out != "compile-run\na b.c3\n" || diag != "warning\n" {
			t.Fatal(out, diag)
		}
	}
	out, _ := f.run(17, "help", "c3c")
	if out != "--help\n" {
		t.Fatal(out)
	}
}

func c3Invoke(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	dir := t.TempDir()
	output := func(name string) *os.File {
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		return f
	}
	out, diag := output("stdout"), output("stderr")
	prevout, preverr := os.Stdout, os.Stderr
	defer func() { os.Stdout, os.Stderr = prevout, preverr }()
	os.Stdout, os.Stderr = out, diag
	status := Main(t.Context(), args, "dev", "test")
	stdout, _ := os.ReadFile(out.Name())
	stderr, _ := os.ReadFile(diag.Name())
	return status, string(stdout), string(stderr)
}

func TestC3Pass(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("GUST_CACHE_DIR", dir)
	if code, _, _ := c3Invoke(t, "c3c", "build"); code != 127 {
		t.Fatal(code)
	}
	tool := filepath.Join(dir, "c3c")
	if err := os.WriteFile(tool, []byte("#!/bin/sh\nexit 13\n"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{"c3c run", "c3c build", "--no-cache c3c build"} {
		if code, _, _ := c3Invoke(t, strings.Fields(cmd)...); code != 13 {
			t.Fatal(cmd, code)
		}
	}
	t.Setenv("GUST_CACHE_DIR", tool)
	if code, _, _ := c3Invoke(t, "c3c", "build"); code != 13 {
		t.Fatal(code)
	}
	t.Setenv("GUST_CACHE_DIR", "")
	t.Setenv("HOME", "")
	t.Setenv("XDG_CACHE_HOME", "")
	if code, _, _ := c3Invoke(t, "c3c", "build"); code != 13 {
		t.Fatal("no cache home", code)
	}
}

const c3Project = `{"target":"linux-x64","cpu":"generic","output":".","sources":["test.c3"],
 "targets":{"example":{"type":"executable"}},"single-module":true,
 "linker":"builtin","use-stdlib":false,"link-libc":false,"opt":"Os"}`
const c3Source = `module test;
fn int main() => 42;
fn void _start() @export("_start") {}
`
const c3Object = "compile-only test.c3 --use-stdlib=no --emit-only test -g0 --linux-libc=gnu --x86cpu=baseline --threads 1"

func TestC3Release(t *testing.T) {
	exe, err := exec.LookPath("c3c")
	if err != nil || runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("requires static C3 0.8.7")
	}
	if file, err := store.Describe(exe, "c3c"); err != nil || file != c3compile.Compiler() {
		t.Skip("requires static C3 0.8.7")
	}
	worker := gustBinary(t)
	root := t.TempDir()
	dir := filepath.Join(root, "project")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	for _, key := range []string{"GUST_PROVIDER", "GUST_VIA", "GUST_LOCAL_JOBS", "GUST_WORKER_SLOTS", "GUST_TRACE", "BUILD_PATH_PREFIX_MAP", "C3C_LIB"} {
		t.Setenv(key, "")
	}
	t.Setenv("GUST_WORKER_BIN", worker)
	t.Setenv("GUST_CACHE_DIR", filepath.Join(root, "client"))
	t.Setenv("GUST_CONFIG", filepath.Join(root, "config"))
	t.Setenv("SOURCE_DATE_EPOCH", "12345")
	t.Setenv("GUST_KEEPALIVE", "off")
	t.Setenv("GUST_WORKERS", "gust-test")
	t.Setenv("GUST_ROUTE", "remote")
	t.Setenv("C3_WORK", root)
	write := func(path, data string, mode os.FileMode) {
		if err := os.WriteFile(path, []byte(data), mode); err != nil {
			t.Fatal(err)
		}
	}
	provider := filepath.Join(root, "sortie")
	write(provider, `#!/bin/sh
set -eu
test "$#" = 4 && test "$1" = exec && test "$2" = gust-test && test "$3" = --
if test -f "$C3_WORK/touch"; then touch "$C3_WORK/project/test.c3"; fi
exec env -i PATH=/bin:/usr/bin HOME="$C3_WORK/worker" sh -c "$4"
`, 0700)
	t.Setenv("GUST_SORTIE", provider)
	write("project.json", c3Project, 0644)
	write("test.c3", c3Source, 0644)
	read := func(path string) []byte {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	check := func(args, path, want string) event {
		t.Helper()
		argv := strings.Fields(args)
		plain := exec.CommandContext(t.Context(), exe, argv...)
		stdout, err := plain.CombinedOutput()
		if err != nil {
			t.Fatalf("plain %s: %v %s", args, err, stdout)
		}
		wantBytes := read(path)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		status, out, diag := c3Invoke(t, append([]string{"--trace=json", "c3c"}, argv...)...)
		if status != 0 || out != string(stdout) || !bytes.Equal(wantBytes, read(path)) {
			t.Fatalf("%s: exit %d stdout %q want %q stderr %s", args, status, out, stdout, diag)
		}
		var e event
		var events []string
		for line := range strings.Lines(diag) {
			e = event{}
			if err := json.Unmarshal([]byte(line), &e); err != nil {
				t.Fatal(diag)
			}
			events = append(events, e.Event)
		}
		if strings.Join(events, ",") != want || e.Command != "c3c" || e.Name != path {
			t.Fatalf("wanted %s, got %s", want, diag)
		}
		return e
	}
	check("build", "example", "local")
	check("build", "example", "hit")
	write("project.json", c3Project+"\n", 0644)
	check("build", "example", "local")
	const direct = "compile test.c3 --use-stdlib=no --link-libc=no -Os -o demo"
	check(direct, "demo", "local")
	check(direct, "demo", "hit")
	if err := os.Mkdir("sample.c3l", 0755); err != nil {
		t.Fatal(err)
	}
	write("sample.c3l/manifest.json", `{"provides":"sample"}`, 0644)
	write("sample.c3l/sample.c3", "module sample; fn int add() => 42;", 0644)
	write("test.c3", "module test; import sample; fn int main() => sample::add();", 0644)
	const library = "compile-only test.c3 --use-stdlib=no --link-libc=no --single-module=yes --lib sample -g0 -o result.o"
	check(library, "result.o", "local")
	check(library, "result.o", "hit")
	before := read("result.o")
	write("sample.c3l/sample.c3", "module sample; fn int add() => 43;", 0644)
	check(library, "result.o", "local")
	if bytes.Equal(before, read("result.o")) {
		t.Fatal("library edit invisible")
	}
	if err := os.RemoveAll("sample.c3l"); err != nil {
		t.Fatal(err)
	}
	write("test.c3", "invalid C3\n", 0644)
	t.Setenv("GUST_ROUTE", "local")
	pl := exec.CommandContext(t.Context(), exe, strings.Fields(c3Object)...)
	want, err := pl.CombinedOutput()
	if err == nil {
		t.Fatal("compiler unexpectedly succeeded")
	}
	for range 2 {
		code, out, diag := c3Invoke(t, strings.Fields("c3c "+c3Object)...)
		if code != pl.ProcessState.ExitCode() || out+diag != string(want) {
			t.Fatalf("diagnostics %d %q %q, expected %q", code, out, diag, want)
		}
	}
	write("test.c3", c3Source, 0644)
	if code, _, diag := c3Invoke(t, strings.Fields("--trace=json c3c "+strings.Replace(c3Object, "--emit-only test", "--emit-only absent", 1))...); code != 0 || !strings.Contains(diag, "output or inputs changed") {
		t.Fatal("absent module", diag)
	}
	t.Run("terminal", func(t *testing.T) {
		pty, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
		if err != nil {
			t.Skip("no PTY")
		}
		defer pty.Close()
		saved := os.Stdout
		os.Stdout = pty
		defer func() { os.Stdout = saved }()
		if code := runC3(t.Context(), options{local: true}, strings.Fields(c3Object+" -q")); code != 0 {
			t.Fatal("terminal", code)
		}
	})
	t.Setenv("GUST_ROUTE", "invalid")
	if code, _, _ := c3Invoke(t, strings.Fields("c3c "+c3Object)...); code != 2 {
		t.Fatal(code)
	}
	t.Setenv("GUST_ROUTE", "remote")
	obj := "obj/linux-x64/test.o"
	if err := exec.Command("/usr/bin/bwrap", "--unshare-all", "--ro-bind", "/", "/", "--", "/bin/true").Run(); err != nil {
		t.Skip("Bubblewrap namespaces unavailable")
	}
	e := check(c3Object, obj, "remote")
	if e.Worker != "gust-test" || e.Cached || e.Sent != int64(len(c3Source)) || e.ToolSent != c3compile.Compiler().Size {
		t.Fatalf("wrong placement %+v", e)
	}
	check(c3Object, obj, "hit")
	t.Setenv("GUST_CACHE_DIR", filepath.Join(root, "another"))
	e = check(c3Object, obj, "remote")
	if !e.Cached || e.Sent != 0 || e.ToolSent != 0 {
		t.Fatal("missed worker hit")
	}
	t.Setenv("GUST_CACHE_DIR", filepath.Join(root, "blocked-cache"))
	blocked := filepath.Join(root, "blocked-cache", "actions")
	if err := os.MkdirAll(blocked, 0700); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(blocked, e.Key[:2]), "blocked", 0600)
	if e := check(c3Object, obj, "remote"); e.Reason != "cache write failed" {
		t.Fatal("missed cache failure")
	}
	t.Setenv("GUST_CACHE_DIR", filepath.Join(root, "during-edit"))
	write(filepath.Join(root, "touch"), "", 0600)
	check(c3Object, obj, "retry,local")
	if err := os.Remove(filepath.Join(root, "touch")); err != nil {
		t.Fatal(err)
	}
	write("test.c3", strings.Replace(c3Source, "42", "52", 1), 0644)
	e = check(c3Object, obj, "remote")
	if e.Cached || e.ToolSent != 0 {
		t.Fatal("stale edit")
	}
	write(provider, "#!/bin/sh\nexit 4\n", 0700)
	write("test.c3", strings.Replace(c3Source, "42", "53", 1), 0644)
	check(c3Object, obj, "retry,local")
	code, out, _ := c3Invoke(t, slices.Concat([]string{"--local", "c3c"}, strings.Fields(c3Object))...)
	if code != 0 || out == "" {
		t.Fatal("local bypass")
	}
}
