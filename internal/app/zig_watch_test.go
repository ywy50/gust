//go:build linux

package app

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"gust/internal/store"
)

// Every wait ends at an observable event. The limit only stops a broken build.
const watchLimit = 90 * time.Second

var watchProject = map[string]string{
	"build.zig": `const std = @import("std");
pub fn build(b: *std.Build) void {
    const target = b.standardTargetOptions(.{});
    const optimize = b.standardOptimizeOption(.{});
    const obj = b.addObject(.{ .name = "obj", .root_module = b.createModule(.{ .root_source_file = b.path("src/obj.zig"), .target = target, .optimize = optimize }) });
    const options = b.addOptions();
    options.addOption(u32, "scale", 1);
    const app = b.createModule(.{ .root_source_file = b.path("src/main.zig"), .target = target, .optimize = optimize });
    app.addOptions("options", options);
    app.addObject(obj);
    b.installArtifact(b.addExecutable(.{ .name = "app", .root_module = app }));
}
`,
	"src/obj.zig": "export fn twice(a: c_int) c_int {\n    return 2 * a;\n}\n",
	"src/main.zig": `const std = @import("std");
const value: c_int = @import("value.zig").value;
extern fn twice(c_int) c_int;
pub fn main() void {
    std.debug.print("{d}", .{twice(value) * @as(c_int, @import("options").scale)});
}
`,
}

func value(n int) string { return fmt.Sprintf("pub const value = %d;\n", n) }

// watching is a running build. A shell gives a command a process group, so
// that Ctrl+C reaches all of it.
type watching struct {
	*zigProject
	cmd    *exec.Cmd
	done   chan struct{}
	mu     sync.Mutex
	log    bytes.Buffer
	events []event
}

func (p *zigProject) start(tool string, args ...string) *watching {
	p.t.Helper()
	w := &watching{zigProject: p, cmd: p.command(tool, args...), done: make(chan struct{})}
	w.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	in, out, err := os.Pipe()
	if err != nil {
		p.t.Fatal(err)
	}
	w.cmd.Stderr = out
	if err := w.cmd.Start(); err != nil {
		p.t.Fatal(err)
	}
	out.Close()
	go func() {
		defer in.Close()
		for lines := bufio.NewReader(in); ; {
			line, err := lines.ReadBytes('\n')
			w.mu.Lock()
			w.log.Write(line)
			if bytes.HasPrefix(line, []byte(`{"event"`)) {
				var e event
				if json.Unmarshal(line, &e) == nil {
					w.events = append(w.events, e)
				}
			}
			w.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	go func() {
		_ = w.cmd.Wait()
		close(w.done)
	}()
	p.t.Cleanup(func() {
		for _, pid := range append(descendants(w.cmd.Process.Pid), w.cmd.Process.Pid) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		<-w.done
	})
	return w
}

func (w *watching) text() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.log.String()
}

// steps lists what happened to compile steps since an earlier call.
func (w *watching) steps(from int) []event {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.events[from:])
}

func (w *watching) until(what string, ok func() bool) {
	w.t.Helper()
	if err := w.reach(what, ok); err != nil {
		w.t.Fatalf("%v\n%s", err, w.text())
	}
}

func (w *watching) reach(what string, ok func() bool) error {
	for limit := time.Now().Add(watchLimit); !ok(); time.Sleep(5 * time.Millisecond) {
		select {
		case <-w.done:
			return fmt.Errorf("the build ended before %s", what)
		default:
		}
		if time.Now().After(limit) {
			return fmt.Errorf("no %s", what)
		}
	}
	return nil
}

func (w *watching) prints(want string) {
	w.t.Helper()
	w.until("program that prints "+want, w.printed(want))
}

func (w *watching) printed(want string) func() bool {
	return func() bool {
		out, err := exec.CommandContext(w.t.Context(), filepath.Join(w.root, "project/zig-out/bin/app")).CombinedOutput()
		return err == nil && string(out) == want
	}
}

// ready waits until Zig watches a directory, before an edit there. Zig opens its
// watch after it has installed the program and misses earlier edits. Zig 0.17
// does so again after each edit that build.zig depends on.
func (w *watching) ready(dir string) {
	w.t.Helper()
	w.until("file system watch on "+dir, w.watches(dir))
}

func (w *watching) watches(dir string) func() bool {
	w.t.Helper()
	info, err := os.Stat(filepath.Join(w.root, dir))
	if err != nil {
		w.t.Fatal(err)
	}
	mark := fmt.Appendf(nil, "fanotify ino:%x ", info.Sys().(*syscall.Stat_t).Ino)
	return func() bool {
		// Zig 0.17 replaces itself with its build runner.
		for _, pid := range append(descendants(w.cmd.Process.Pid), w.cmd.Process.Pid) {
			files, _ := filepath.Glob(fmt.Sprintf("/proc/%d/fdinfo/*", pid))
			for _, name := range files {
				if data, err := os.ReadFile(name); err == nil && bytes.Contains(data, mark) {
					return true
				}
			}
		}
		return false
	}
}

func descendants(pid int) (all []int) {
	lists, _ := filepath.Glob(fmt.Sprintf("/proc/%d/task/*/children", pid))
	for _, name := range lists {
		data, _ := os.ReadFile(name)
		for _, field := range strings.Fields(string(data)) {
			if child, err := strconv.Atoi(field); err == nil {
				all = append(append(all, child), descendants(child)...)
			}
		}
	}
	return all
}

func summarize(events []event) string {
	var out []string
	for _, e := range events {
		out = append(out, strings.TrimSpace(e.Event+" "+e.Name))
	}
	slices.Sort(out)
	return strings.Join(out, ", ")
}

func scratchOn(t *testing.T, tmpfs bool) string {
	t.Helper()
	parent, err := os.UserCacheDir()
	if tmpfs {
		parent, err = "/dev/shm", nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var fs syscall.Statfs_t
	if err := syscall.Statfs(parent, &fs); err != nil || (fs.Type == 0x01021994) != tmpfs {
		t.Skipf("%s has another file system", parent)
	}
	dir, err := os.MkdirTemp(parent, "gust-watch-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestZigWatch(t *testing.T) {
	t.Parallel()
	for _, tmpfs := range []bool{false, true} {
		for _, plain := range []bool{true, false} {
			t.Run(fmt.Sprintf("tmpfs=%t/plain=%t", tmpfs, plain), func(t *testing.T) {
				t.Parallel()
				p := newZigProject(t, scratchOn(t, tmpfs), watchProject)
				p.write("src/value.zig", value(1))
				tool, args := p.zig, []string{"build", "--watch"}
				if !plain {
					tool, args = gustBinary(t), append([]string{"--trace=json", "zig"}, args...)
				}
				w := p.start(tool, args...)
				seen := 0
				// expect waits for the program and compares the steps that led to it.
				expect := func(what, prints, steps string) {
					t.Helper()
					w.prints(prints)
					now := w.steps(seen)
					seen += len(now)
					if got := summarize(now); !plain && got != steps {
						t.Errorf("%s: %q, want %q\n%s", what, got, steps, w.text())
					}
				}
				script := ""
				if strings.HasPrefix(p.version, "0.17.") {
					script = ", script configurer"
				}
				expect("first build", "2", "local app, local obj"+script)
				w.ready("project/src")
				p.write("src/value.zig", value(2))
				expect("edit", "4", "local app")
				p.write("src/value.zig", value(1))
				expect("undone edit", "2", "hit app")
				p.write("src/obj.zig", "export fn twice(a: c_int) c_int {\n    return 3 * a;\n}\n")
				expect("edited object", "3", "local app, local obj")
				p.write("src/obj.zig", watchProject["src/obj.zig"])
				expect("undone object", "2", "hit app, hit obj")

				p.write("src/value.zig", "pub const value = missing;\n")
				w.until("compile error", func() bool {
					return strings.Contains(w.text(), "use of undeclared identifier 'missing'")
				})
				p.write("src/value.zig", value(5))
				expect("fix", "10", "local app, pass app")

				if script != "" { // Zig 0.16 does not watch build.zig.
					p.write("build.zig", strings.Replace(watchProject["build.zig"], `"scale", 1`, `"scale", 7`, 1))
					expect("changed build.zig", "70", "hit obj, local app, script configurer")
					w.ready("project")
					p.write("build.zig", watchProject["build.zig"])
					expect("undone build.zig", "10", "hit app, hit obj, script configurer")
				}
				if !plain {
					w.interrupt()
				}
			})
		}
	}
}

// interrupt does what Ctrl+C does and checks that nothing survives.
func (w *watching) interrupt() {
	w.t.Helper()
	w.stop(-w.cmd.Process.Pid, syscall.SIGINT)
}

func (w *watching) stop(target int, signal syscall.Signal) {
	w.t.Helper()
	children := descendants(w.cmd.Process.Pid)
	w.t.Cleanup(func() {
		for _, pid := range children { // only survivors, which already failed the test
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	if err := syscall.Kill(target, signal); err != nil {
		w.t.Fatal(err)
	}
	select {
	case <-w.done:
	case <-time.After(watchLimit):
		w.t.Fatalf("the build ignored the signal\n%s", w.text())
	}
	if code := w.cmd.ProcessState.ExitCode(); code != 130 {
		w.t.Errorf("exit code %d\n%s", code, w.text())
	}
	for limit := time.Now().Add(watchLimit); ; time.Sleep(5 * time.Millisecond) {
		children = slices.DeleteFunc(children, func(pid int) bool { return syscall.Kill(pid, 0) != nil })
		if len(children) == 0 {
			break
		}
		if time.Now().After(limit) {
			out, _ := exec.Command("ps", "-o", "pid,args", "-p", strings.Trim(strings.Join(strings.Fields(fmt.Sprint(children)), ","), "[]")).Output()
			w.t.Fatalf("still running: %s", out)
		}
	}
	if events := w.steps(0); events[len(events)-1].Event != "summary" {
		w.t.Errorf("no summary\n%s", w.text())
	}
}

// compiler waits for the real compiler of one step, not for its shim.
func (w *watching) compiler(step string) (pid int) {
	w.t.Helper()
	name := []byte("\x00--name\x00" + step + "\x00")
	w.until("compiler for "+step, func() bool {
		for _, pid = range descendants(w.cmd.Process.Pid) {
			if exe, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid)); err != nil || exe != w.compilerPath() {
				continue
			}
			if args, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid)); err == nil && bytes.Contains(args, name) {
				return true
			}
		}
		return false
	})
	return pid
}

func (p *zigProject) compilerPath() string {
	p.t.Helper()
	path, err := filepath.EvalSymlinks(p.zig)
	if err != nil {
		p.t.Fatal(err)
	}
	return path
}

func TestZigWatchEditDuringCompile(t *testing.T) {
	t.Parallel()
	p := newZigProject(t, scratchOn(t, false), watchProject)
	p.write("src/value.zig", value(1))
	w := p.start(gustBinary(t), "--trace=json", "zig", "build", "--watch")
	w.prints("2")
	w.ready("project/src")
	seen := len(w.steps(0))
	p.write("src/value.zig", value(2))
	pid := w.compiler("app")
	if err := syscall.Kill(pid, syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	p.write("src/value.zig", value(3))
	if err := syscall.Kill(pid, syscall.SIGCONT); err != nil {
		t.Fatal(err)
	}
	w.prints("6")
	// The discarded result must not come back for either content.
	p.write("src/value.zig", value(2))
	w.prints("4")
	p.write("src/value.zig", value(3))
	w.prints("6")
	events := w.steps(seen)
	if events[0].Event != "pass" || !strings.Contains(events[0].Reason, "input changed during compilation") {
		t.Errorf("published a compile of two sources\n%s", w.text())
	}
	w.interrupt()
}

// slowProject needs far longer to compile than any signal takes.
var slowProject = map[string]string{
	"build.zig": `const std = @import("std");
pub fn build(b: *std.Build) void {
    for ([_][]const u8{ "served", "passed" }) |name| {
        b.installArtifact(b.addExecutable(.{ .name = name, .root_module = b.createModule(.{
            .root_source_file = b.path(b.fmt("{s}.zig", .{name})),
            .target = b.graph.host,
        }) }));
    }
}
`,
	"served.zig": `const total = blk: {
    @setEvalBranchQuota(4_000_000_000);
    var sum: u64 = 0;
    for (0..1_000_000_000) |i| sum +%= i *% sum +% 1;
    break :blk sum;
};
pub fn main() void {
    if (total == 0) unreachable;
}
`,
}

func TestZigWatchStopsDuringCompile(t *testing.T) {
	t.Parallel()
	for _, group := range []bool{true, false} {
		t.Run(fmt.Sprintf("group=%t", group), func(t *testing.T) {
			t.Parallel()
			p := newZigProject(t, scratchOn(t, false), slowProject)
			if !group && strings.HasPrefix(p.version, "0.16.") {
				t.Skip("Zig 0.16 leaves its build runner behind when only the zig process gets a signal")
			}
			p.write("passed.zig", "pub fn main() void {}\n")
			if group { // Zig compiles it. Like plain Zig, that compiler only ends with its group.
				if err := errors.Join(os.Remove(filepath.Join(p.root, "project/passed.zig")), os.Symlink("served.zig", filepath.Join(p.root, "project/passed.zig"))); err != nil {
					t.Fatal(err)
				}
			}
			tmp := filepath.Join(p.root, "tmp")
			if err := os.Mkdir(tmp, 0700); err != nil {
				t.Fatal(err)
			}
			p.env = append(p.env, "TMPDIR="+tmp)
			w := p.start(gustBinary(t), "--trace=json", "zig", "build", "--watch")
			w.compiler("served")
			if group {
				w.compiler("passed")
				w.interrupt()
			} else {
				w.until("finished step", func() bool { return strings.Contains(summarize(w.steps(0)), "local passed") })
				w.stop(w.cmd.Process.Pid, syscall.SIGTERM)
			}
			if left, err := os.ReadDir(tmp); err != nil || len(left) != 0 {
				t.Errorf("left %v, %v", left, err)
			}
		})
	}
}

func TestZigWatchLosesWorker(t *testing.T) {
	t.Parallel()
	p := newZigProject(t, scratchOn(t, false), watchProject)
	p.write("src/value.zig", value(1))
	bin := filepath.Join(p.root, "bin")
	if err := os.MkdirAll(filepath.Join(bin, "home"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(p.compilerPath(), filepath.Join(bin, "zig")); err != nil {
		t.Fatal(err)
	}
	// Run the worker on this machine, without network or credentials.
	provider := filepath.Join(bin, "sortie")
	script := "#!/bin/sh\nexec env -i PATH='" + bin + ":/usr/bin:/bin' HOME='" + bin + "/home' sh -c \"$4\"\n"
	if err := os.WriteFile(provider, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	p.env = append(p.env, "GUST_WORKERS=gust-a", "GUST_SORTIE="+provider, "GUST_WORKER_BIN="+gustBinary(t),
		"GUST_ROUTE=remote", "GUST_KEEPALIVE=off", "GUST_CONFIG="+filepath.Join(bin, "workers.json"))
	w := p.start(gustBinary(t), "--trace=json", "zig", "build", "--watch")
	seen := 0
	edit := func(factor int, want string) {
		t.Helper()
		p.write("src/obj.zig", fmt.Sprintf("export fn twice(a: c_int) c_int {\n    return %d * a;\n}\n", factor))
		w.prints(strconv.Itoa(factor))
		now := w.steps(seen)
		seen += len(now)
		if got := summarize(now); got != want {
			t.Errorf("%q, want %q\n%s", got, want, w.text())
		}
	}
	w.prints("2")
	w.ready("project/src")
	if got := summarize(w.steps(0)); !strings.HasPrefix(got, "local app, remote obj") {
		t.Fatalf("%q\n%s", got, w.text())
	}
	seen = len(w.steps(0))
	edit(3, "local app, remote obj")
	killed := 0
	for _, pid := range descendants(w.cmd.Process.Pid) {
		if args, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid)); err == nil && bytes.Contains(args, []byte(bin+"/home")) && syscall.Kill(pid, syscall.SIGKILL) == nil {
			killed++
		}
	}
	if killed == 0 {
		t.Fatal("no worker process")
	}
	edit(4, "local app, local obj, retry obj")
	edit(5, "local app, local obj, retry obj")
	edit(3, "hit app, hit obj")
	w.interrupt()
}

// A watch session can outlive an update or an edit of Zig itself.
func TestZigWatchNoticesAnotherLibrary(t *testing.T) {
	t.Parallel()
	files := map[string]string{"build.zig": watchProject["build.zig"], "src/obj.zig": watchProject["src/obj.zig"],
		"src/value.zig": "pub const value = @import(\"std\").gust_test;\n", "src/main.zig": watchProject["src/main.zig"]}
	p := newZigProject(t, scratchOn(t, false), files)
	dist := filepath.Join(p.root, "zig")
	if out, err := exec.CommandContext(t.Context(), "cp", "-r", "--reflink=auto", filepath.Dir(p.compilerPath()), dist).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	std, err := os.ReadFile(filepath.Join(dist, "lib/std/std.zig"))
	if err != nil {
		t.Fatal(err)
	}
	library := func(n int) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dist, "lib/std/std.zig"), fmt.Appendf(slices.Clip(std), "\npub const gust_test = %d;\n", n), 0600); err != nil {
			t.Fatal(err)
		}
	}
	library(1)
	// Gust compiles Zig's build runner quickly only for an installed compiler.
	time.Sleep(store.Settled + 100*time.Millisecond)
	p.env = append(p.env, "GUST_ZIG="+filepath.Join(dist, "zig"), "ZIG_GLOBAL_CACHE_DIR="+filepath.Join(p.root, "global"))
	w := p.start(gustBinary(t), "--trace=json", "zig", "build", "--watch")
	w.prints("2")
	for _, tc := range []struct {
		library int
		event   string
	}{{2, "pass"}, {1, "hit"}} {
		w.ready("zig/lib/std")
		seen := len(w.steps(0))
		library(tc.library)
		w.prints(strconv.Itoa(2 * tc.library))
		for _, e := range w.steps(seen) {
			if e.Event != tc.event && e.Event != "script" || e.Event == "pass" && e.Reason != "Zig or its library changed since this build started" {
				t.Errorf("library %d: %+v", tc.library, e)
			}
		}
	}
	w.interrupt()
}

// Zig writes the command of this program to an argument file for each compile.
func TestZigWatchLongCommand(t *testing.T) {
	t.Parallel()
	files := map[string]string{"build.zig": strings.NewReplacer(`"main.zig"`, `"src/main.zig"`, `"parts/`, `"src/`).Replace(longBuild)}
	main, sum := "const std = @import(\"std\");\npub fn main() void {\n    var sum: u32 = 0;\n", 0
	for i := range longModules {
		sum += i
		files[fmt.Sprintf("src/application_component_%d.zig", i)] = value(i)
		main += fmt.Sprintf("    sum += @import(\"application_component_%d\").value;\n", i)
	}
	files["src/main.zig"] = main + "    std.debug.print(\"{d}\", .{sum});\n}\n"
	p := newZigProject(t, scratchOn(t, false), files)
	w := p.start(gustBinary(t), "--trace=json", "zig", "build", "--watch")
	w.prints(strconv.Itoa(sum))
	w.ready("project/src")
	if written, err := filepath.Glob(filepath.Join(p.root, "project/.zig-cache/args/*")); err != nil || len(written) == 0 {
		t.Fatalf("Zig wrote no argument file: %v", err)
	}
	seen := len(w.steps(0))
	for _, tc := range []struct {
		value int
		want  string
	}{{5, "local app"}, {0, "hit app"}} {
		p.write("src/application_component_0.zig", value(tc.value))
		w.prints(strconv.Itoa(sum + tc.value))
		now := w.steps(seen)
		seen += len(now)
		if got := summarize(now); got != tc.want {
			t.Errorf("%q, want %q\n%s", got, tc.want, w.text())
		}
	}
	w.interrupt()
}

func TestZigWatchCSources(t *testing.T) {
	t.Parallel()
	p := newZigProject(t, scratchOn(t, false), map[string]string{
		"build.zig": `const std = @import("std");
pub fn build(b: *std.Build) void {
    const mod = b.createModule(.{ .root_source_file = b.path("src/main.zig"), .target = b.graph.host, .optimize = b.standardOptimizeOption(.{}), .link_libc = true });
    mod.addCSourceFile(.{ .file = b.path("src/c.c"), .flags = &.{} });
    b.installArtifact(b.addExecutable(.{ .name = "app", .root_module = mod }));
}
`,
		"src/main.zig": "const std = @import(\"std\");\nextern fn answer() c_int;\npub fn main() void {\n    std.debug.print(\"{d}\", .{answer()});\n}\n",
		"src/c.c":      "#include \"c.h\"\nint answer(void) { return ANSWER; }\n",
		"src/c.h":      "#define ANSWER 1\n",
	})
	args := []string{"--trace=json", "zig", "build", "--watch"}
	if strings.HasPrefix(p.version, "0.16.") {
		args = append(args, "-Doptimize=ReleaseFast") // Its own linker rejects newer C libraries.
	}
	w := p.start(gustBinary(t), args...)
	w.prints("1")
	w.ready("project/src")
	for _, tc := range []struct{ file, text, prints string }{
		{"src/c.h", "#define ANSWER 2\n", "2"},
		{"src/c.c", "#include \"c.h\"\nint answer(void) { return ANSWER + 5; }\n", "7"},
		{"src/c.h", "#define ANSWER 1\n", "6"},
		{"src/c.c", "#include \"c.h\"\nint answer(void) { return ANSWER; }\n", "1"},
	} {
		p.write(tc.file, tc.text)
		w.prints(tc.prints)
	}
	w.interrupt()
}

// A browser sends the same request and message for its Rebuild button.
func TestZigWebInterfaceRebuild(t *testing.T) {
	t.Parallel()
	p := newZigProject(t, scratchOn(t, false), watchProject)
	p.write("src/value.zig", value(1))
	w := p.start(gustBinary(t), "--trace=json", "zig", "build", "--webui=127.0.0.1:0")
	w.prints("2")
	conn, err := net.Dial("tcp", regexp.MustCompile(`http://(127\.0\.0\.1:\d+)/`).FindStringSubmatch(w.text())[1])
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprint(conn, "GET / HTTP/1.1\r\nHost: localhost\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: AAAAAAAAAAAAAAAAAAAAAA==\r\n\r\n")
	reply, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil || !strings.Contains(reply, " 101 ") {
		t.Fatalf("%q %v", reply, err)
	}
	seen := len(w.steps(0))
	rebuild := func(want string) {
		t.Helper()
		if _, err := conn.Write([]byte{0x82, 0x81, 0, 0, 0, 0, 0}); err != nil { // one masked byte
			t.Fatal(err)
		}
		w.until(want, func() bool { return len(w.steps(seen)) >= 2 })
		now := w.steps(seen)
		seen += len(now)
		if got := summarize(now); got != want {
			t.Errorf("%q, want %q\n%s", got, want, w.text())
		}
	}
	rebuild("hit app, hit obj")
	p.write("src/value.zig", value(4))
	rebuild("hit obj, local app")
	w.prints("8")
	w.interrupt()
}

// Zig compiles the tests twice. Only the second program has the instructions
// for fuzzing, and Gust leaves it to Zig.
func TestZigFuzz(t *testing.T) {
	t.Parallel()
	p := newZigProject(t, scratchOn(t, false), map[string]string{
		"build.zig": `const std = @import("std");
pub fn build(b: *std.Build) void {
    const tests = b.addTest(.{ .name = "tests", .use_llvm = true, .root_module = b.createModule(.{ .root_source_file = b.path("main.zig"), .target = b.graph.host }) });
    b.step("test", "Run tests").dependOn(&b.addRunArtifact(tests).step);
}
`,
		"main.zig": `const std = @import("std");
fn check(_: void, smith: *std.testing.Smith) anyerror!void {
    _ = smith.value(u8);
}
test "fuzz" {
    try std.testing.fuzz({}, check, .{});
}
`,
	})
	// Plain Zig 0.16.0 cannot compile its own fuzzing code in debug mode.
	script, exit := "", 1
	if strings.HasPrefix(p.version, "0.17.") {
		script, exit = "script configurer, ", 0
	}
	for _, want := range []string{"local tests, pass tests, " + script + "summary", "hit tests, pass tests, " + script + "summary"} {
		if err := os.RemoveAll(filepath.Join(p.root, "project/.zig-cache")); err != nil {
			t.Fatal(err)
		}
		w := p.start(gustBinary(t), "--trace=json", "zig", "build", "test", "--fuzz=100")
		select {
		case <-w.done:
		case <-time.After(watchLimit):
			t.Fatalf("still fuzzing\n%s", w.text())
		}
		if code := w.cmd.ProcessState.ExitCode(); code != exit || summarize(w.steps(0)) != want {
			t.Errorf("exit %d, %q, want %q\n%s", code, summarize(w.steps(0)), want, w.text())
		}
	}
}

// Editors speak this protocol on standard input and output. Zig 0.17.1 reuses a
// closed queue after it has read a build request. If the reading task has not
// ended by then, Zig panics, with or without Gust. Only that panic is retried.
func TestZigBuildServer(t *testing.T) {
	t.Parallel()
	p := newZigProject(t, scratchOn(t, false), watchProject)
	if strings.HasPrefix(p.version, "0.16.") {
		t.Skip("Zig 0.16 has no build server")
	}
	for attempt := 1; ; attempt++ {
		w, err := p.serveBuilds(gustBinary(t), attempt)
		if err == nil {
			return
		}
		if attempt == 5 || !strings.Contains(w.text(), "panic: attempt to unwrap error: Closed") {
			t.Fatalf("%v\n%s", err, w.text())
		}
		t.Logf("Zig's build server panicked: %v", err)
	}
}

func (p *zigProject) serveBuilds(gust string, attempt int) (*watching, error) {
	p.t.Helper()
	p.write("src/value.zig", value(1))
	in, out, err := os.Pipe()
	if err != nil {
		p.t.Fatal(err)
	}
	defer out.Close()
	p.stdin = in
	w := p.start(gust, "--trace=json", "zig", "build", "--listen=-")
	in.Close()
	// Build step 0, which is install, and keep watching.
	if err := binary.Write(out, binary.LittleEndian, []uint32{0x80000000, 12, 1, 1, 0}); err != nil {
		return w, err
	}
	if err := w.reach("first program", w.printed("2")); err != nil {
		return w, err
	}
	if err := w.reach("file system watch", w.watches("project/src")); err != nil {
		return w, err
	}
	seen := len(w.steps(0))
	for _, n := range []int{10 + attempt, 1} { // No earlier attempt has compiled the edit.
		p.write("src/value.zig", value(n))
		if err := w.reach(fmt.Sprintf("program for value %d", n), w.printed(strconv.Itoa(2*n))); err != nil {
			return w, err
		}
	}
	if got := summarize(w.steps(seen)); got != "hit app, local app" {
		return w, fmt.Errorf("events %q", got)
	}
	if err := binary.Write(out, binary.LittleEndian, []uint32{0, 0}); err != nil { // exit
		return w, err
	}
	select {
	case <-w.done:
	case <-time.After(watchLimit):
		return w, errors.New("the build server ignored exit")
	}
	if code := w.cmd.ProcessState.ExitCode(); code != 0 {
		return w, fmt.Errorf("exit code %d", code)
	}
	return w, nil
}
