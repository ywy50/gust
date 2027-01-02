package worker

import (
	"bytes"
	"context"
	"debug/elf"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"gust/internal/store"
	"gust/internal/zig"
)

func TestLibraryCacheAvoidsGeneratedInputs(t *testing.T) {
	dir := t.TempDir()
	first, err := libraryCache(dir)
	if err != nil || first != filepath.Join(dir, ".zig-cache") {
		t.Fatal(first, err)
	}
	if err := os.WriteFile(first+"-1", []byte("source"), 0600); err != nil {
		t.Fatal(err)
	}
	second, err := libraryCache(dir)
	if err != nil || second != first+"-2" {
		t.Fatal(second, err)
	}
}

func TestBadHandshake(t *testing.T) {
	for _, h := range []Hello{
		{Protocol: Protocol + 1, Version: "0.17.1", ToolID: store.Sum(nil)},
		{Protocol: Protocol, Version: "0.17.1", ToolID: "../invalid"},
		{Protocol: Protocol, Version: "../../bad", ToolID: store.Sum(nil)},
	} {
		var result bytes.Buffer
		if err := Serve(t.Context(), testStore(t), bytes.NewReader(packet(t, h)), &result); err != nil {
			t.Fatal(err)
		}
		var ready Ready
		if err := NewConn(&result, nil).recv(&ready); err != nil || ready.Error == "" || ready.ToolID != "" {
			t.Fatalf("bad handshake: %+v %v", ready, err)
		}
	}
	h := Hello{Protocol: Protocol, Version: "0.17.1", ToolID: store.Sum(nil)}
	for _, ready := range []Ready{{ToolID: "wrong"}, {Error: "failed", ToolID: h.ToolID}} {
		if err := NewConn(bytes.NewReader(packet(t, ready)), io.Discard).Start(h); err == nil {
			t.Fatalf("accepted mismatched worker %+v", ready)
		}
	}
}

func clearToolEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{"ZIG_LIBC", "CPATH", "C_INCLUDE_PATH", "CPLUS_INCLUDE_PATH", "LIBRARY_PATH", "HOMEBREW_PREFIX", "NIX_CFLAGS_COMPILE", "NIX_CFLAGS_LINK", "NIX_LDFLAGS", "ZIG_LOCAL_CACHE_DIR"} {
		t.Setenv(name, "") // Restore the caller's value after the test.
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
}

func pair(t *testing.T, server *store.Store, h Hello) *Conn {
	t.Helper()
	left, right := net.Pipe()
	deadline := time.Now().Add(30 * time.Second)
	if err := left.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	if err := right.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	done := make(chan error, 1)
	go func() {
		defer right.Close()
		done <- Serve(ctx, server, right, right)
	}()
	t.Cleanup(func() {
		_ = left.Close()
		defer cancel()
		if err := <-done; err != nil {
			t.Errorf("worker failed at shutdown: %v", err)
		}
	})
	conn := NewConn(left, left)
	if err := conn.Start(h); err != nil {
		t.Fatal(err)
	}
	return conn
}

// Supply a closed local toolchain fixture. Loading a real compiler or contacting
// a download service is never required by the transport tests.
func fakeTool(t *testing.T, s *store.Store) (Hello, string) {
	t.Helper()
	t.Setenv("PATH", "/usr/bin:/bin")
	clearToolEnv(t)
	h := Hello{Protocol: Protocol, Version: "0.17.1"}
	base := filepath.Join(s.Dir, "tools", h.Version)
	lib := filepath.Join(base, "lib")
	if err := os.MkdirAll(lib, 0700); err != nil {
		t.Fatal(err)
	}
	const compiler = `#!/bin/sh
set -eu
if test "$1" = version; then echo 0.17.1; exit 0; fi
test "$1" = build-obj
while test "$1" != --cache-dir; do shift; done
out="$2/o/00000000000000000000000000000000"
mkdir -p "$out"
cat >/dev/null
printf 'object' > "$out/unit.o"
printf 'x' >> "${0%/*}/compiled"
cat "${0%/*}/reply"
`
	exe := filepath.Join(base, "zig")
	if err := os.WriteFile(exe, []byte(compiler), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "reply"), zigReply(h.Version, "\x05main.zig"), 0600); err != nil {
		t.Fatal(err)
	}
	tool := zig.Tool{Exe: exe, Lib: lib, Version: h.Version}
	id, err := tool.Fingerprint(s.Dir)
	if err != nil {
		t.Fatal(err)
	}
	h.ToolID = id
	return h, filepath.Join(base, "compiled")
}

func TestWorkerCacheRecovery(t *testing.T) {
	client, server := testStore(t), testStore(t)
	h, log := fakeTool(t, server)
	conn := pair(t, server, h)
	p := plan(t)
	p.ToolID = h.ToolID
	object := artifact("unit.o", "object")
	submit := func(hit bool, sent int64, count int) {
		t.Helper()
		out, err := conn.Submit(client, p)
		if err != nil {
			t.Fatalf("compile: %v", err)
		}
		if out.Cached != hit || out.Sent != sent || out.Received != object.Size || len(out.Result.Files) != 1 || out.Result.Files[0] != object {
			t.Fatalf("unexpected compile: hit=%v sent=%d received=%d outputs=%v", out.Cached, out.Sent, out.Received, out.Result.Files)
		}
		recorded, err := os.ReadFile(log)
		if err != nil || len(recorded) != count {
			t.Fatalf("expected %d compiler calls, got %q: %v", count, recorded, err)
		}
	}
	submit(false, 6, 1)
	submit(true, 0, 1)

	// A fully framed rejection must leave the next request usable.
	bad := p
	bad.Args = []string{"build-obj", "main.zig", "-fincremental"}
	if _, err := conn.Submit(client, bad); !errors.Is(err, ErrAction) {
		t.Fatalf("expected compile rejection: %v", err)
	}
	submit(true, 0, 1)

	// Equal lengths defeat a stat-only test. The first following request
	// should recompile or refetch, without shipping bad data to the client.
	if err := os.WriteFile(server.Blob(object.Hash), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	submit(false, 0, 2)
	submit(true, 0, 2)
	if err := os.WriteFile(server.Blob(p.Files[0].Hash), []byte("stale!"), 0600); err != nil {
		t.Fatal(err)
	}
	p.Args = append(p.Args, "-Odebug")
	submit(false, 6, 3)
	submit(true, 0, 3)
	// A perfectly checksummed record can still be unsuitable for an action.
	if err := server.Save(p.Key(), store.Result{Reply: zigReply(p.Version, "\x05other.zig"), Files: []store.File{object}}); err != nil {
		t.Fatal(err)
	}
	submit(false, 0, 4)
}

// A connection can stay open for hours while somebody updates Zig.
func TestWorkerNoticesAnotherLibrary(t *testing.T) {
	client, server := testStore(t), testStore(t)
	h, _ := fakeTool(t, server)
	conn := pair(t, server, h)
	p := plan(t)
	p.ToolID = h.ToolID
	library := filepath.Join(server.Dir, "tools", h.Version, "lib", "std.zig")
	if err := os.WriteFile(library, []byte("edited"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Submit(client, p); !errors.Is(err, ErrAction) {
		t.Fatalf("accepted a compile with another library: %v", err)
	}
	if _, saved := server.Lookup(p.Key()); saved {
		t.Fatal("saved a result of another library")
	}
	if err := os.Remove(library); err != nil {
		t.Fatal(err)
	}
	if out, err := conn.Submit(client, p); err != nil || out.Cached {
		t.Fatalf("the original library: %+v %v", out, err)
	}
}

func TestLargeSource(t *testing.T) {
	data := strings.Repeat("text", 1<<19)
	raw := artifact("embed.bin", data)
	s := testStore(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, raw.Path), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	var wire bytes.Buffer
	c := NewConn(nil, &wire)
	if err := c.upload(s, root, raw); err != nil {
		t.Fatal(err)
	}
	if err := c.out.Flush(); err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(filepath.Join(s.Dir, "tmp"))
	if err != nil || len(files) != 0 || s.Has(raw) {
		t.Fatalf("client retained upload: %v %v", files, err)
	}
	if err := NewConn(&wire, nil).readFile(testStore(t), raw); err != nil {
		t.Fatal(err)
	}
}

func TestWorkerRealCompiler(t *testing.T) {
	exe := os.Getenv("GUST_TEST_ZIG")
	if exe == "" {
		t.Skip("set GUST_TEST_ZIG for a real worker")
	}
	clearToolEnv(t)
	client, server := testStore(t), testStore(t)
	resolved, err := exec.LookPath(exe)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err = filepath.Abs(resolved)
	if err != nil {
		t.Fatal(err)
	}
	tool, err := zig.Discover(t.Context(), resolved, client.Dir)
	if err != nil {
		t.Fatal(err)
	}
	id, err := tool.Fingerprint(client.Dir)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	fixtures := map[string]string{
		"main.zig":                           `const v = @import("opts"); export fn count() usize { return v.value.len; }`,
		".zig-cache/o/generator/options.zig": `pub const value = @embedFile("data.txt");`,
		".zig-cache/o/generator/data.txt":    "gust",
	}
	for path, data := range fixtures {
		path = filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// The exact host compiler is the only program on PATH. This test cannot
	// fetch anything, even if there is a version or fingerprint mismatch.
	bin := t.TempDir()
	if err := os.Symlink(tool.Exe, filepath.Join(bin, "zig")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	h := Hello{Protocol: Protocol, Version: tool.Version, ToolID: id}
	c := pair(t, server, h)
	args := []string{"build-obj", "--dep", "opts", "-Mroot=main.zig", "-Mopts=.zig-cache/o/generator/options.zig", "--name", "unit", "--listen=-"}
	p, err := zig.PlanCompile(tool, id, dir, args, true)
	if err != nil {
		t.Fatal(err)
	}
	cold, err := c.Submit(client, p)
	if err != nil {
		t.Fatal(err)
	}
	warm, err := c.Submit(testStore(t), p)
	if err != nil {
		t.Fatal(err)
	}
	if cold.Cached || !warm.Cached || warm.Sent != 0 || cold.Sent == 0 || warm.Received == 0 || !bytes.Equal(cold.Result.Reply, warm.Result.Reply) {
		t.Fatal("invalid replay")
	}
	// Changing targets must fetch a new object but reuse staged inputs.
	// Inspect the ELF header without executing the cross-target artifact.
	crossArgs := []string{"build-obj", "-target", "aarch64-linux-musl", "--dep", "opts", "-Mroot=main.zig",
		"-target", "aarch64-linux-musl", "-Mopts=.zig-cache/o/generator/options.zig", "--name", "unit", "--listen=-"}
	cross, err := zig.PlanCompile(tool, id, dir, crossArgs, true)
	if err != nil {
		t.Fatal(err)
	}
	result, err := c.Submit(client, cross)
	if err != nil {
		t.Fatal(err)
	}
	if result.Cached || result.Sent != 0 {
		t.Fatalf("target change reused a native object or resent %d bytes", result.Sent)
	}
	file, err := cross.Primary(result.Result.Files)
	if err != nil {
		t.Fatal(err)
	}
	obj, err := elf.Open(client.Blob(file.Hash))
	if err != nil {
		t.Fatal(err)
	}
	defer obj.Close()
	if obj.Type != elf.ET_REL || obj.Machine != elf.EM_AARCH64 {
		t.Fatalf("wrong object: %v %v", obj.Type, obj.Machine)
	}
}

func TestWorkerDeltaAndExactDedupWireReduction(t *testing.T) {
	client, server := testStore(t), testStore(t)
	h, _ := fakeTool(t, server)

	baseDir := t.TempDir()
	art1 := make([]byte, 2<<20)
	var state uint64 = 0x123456789abcdef0
	for i := range art1 {
		state ^= state << 13
		state ^= state >> 7
		state ^= state << 17
		art1[i] = byte(state)
	}
	art2 := bytes.Clone(art1)
	copy(art2[100_000:], []byte("edited-symbol-payload"))
	art1Path := filepath.Join(baseDir, "art1.o")
	art2Path := filepath.Join(baseDir, "art2.o")
	if err := os.WriteFile(art1Path, art1, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(art2Path, art2, 0600); err != nil {
		t.Fatal(err)
	}

	compiler := `#!/bin/sh
set -eu
if test "$1" = version; then echo 0.17.1; exit 0; fi
test "$1" = build-obj
while test "$1" != --cache-dir; do shift; done
out="$2/o/00000000000000000000000000000000"
mkdir -p "$out"
cat >/dev/null
if grep -q v2 main.zig; then
  cp "` + art2Path + `" "$out/unit.o"
else
  cp "` + art1Path + `" "$out/unit.o"
fi
cat "${0%/*}/reply"
`
	base := filepath.Join(server.Dir, "tools", h.Version)
	exe := filepath.Join(base, "zig")
	if err := os.WriteFile(exe, []byte(compiler), 0700); err != nil {
		t.Fatal(err)
	}
	tool := zig.Tool{Exe: exe, Lib: filepath.Join(base, "lib"), Version: h.Version}
	id, err := tool.Fingerprint(server.Dir)
	if err != nil {
		t.Fatal(err)
	}
	h.ToolID = id
	conn := pair(t, server, h)

	p1 := plan(t)
	p1.ToolID = h.ToolID
	out1, err := conn.Submit(client, p1)
	if err != nil {
		t.Fatalf("v1 submit: %v", err)
	}
	got1, err := os.ReadFile(client.Blob(out1.Result.Files[0].Hash))
	if err != nil || !bytes.Equal(got1, art1) {
		t.Fatalf("v1 output mismatch: %v", err)
	}

	p1Dup := p1
	p1Dup.Args = append(slices.Clone(p1.Args), "-Odebug")
	outDup, err := conn.Submit(client, p1Dup)
	if err != nil {
		t.Fatalf("dup submit: %v", err)
	}
	if outDup.WireReceived == 0 || outDup.WireReceived >= 2048 {
		t.Fatalf("exact output blob dedup failed: WireReceived=%d for %d-byte blob", outDup.WireReceived, len(art1))
	}

	p2 := plan(t)
	p2.ToolID = h.ToolID
	if err := os.WriteFile(filepath.Join(p2.Dir, "main.zig"), []byte("source v2"), 0600); err != nil {
		t.Fatal(err)
	}
	p2.Files = []store.File{artifact("main.zig", "source v2")}
	out2, err := conn.Submit(client, p2)
	if err != nil {
		t.Fatalf("v2 submit: %v", err)
	}
	got2, err := os.ReadFile(client.Blob(out2.Result.Files[0].Hash))
	if err != nil || !bytes.Equal(got2, art2) {
		t.Fatalf("v2 output mismatch: %v", err)
	}
	if out2.WireSent == 0 || out2.WireReceived == 0 || out2.WireReceived > int64(len(art2))/100 {
		t.Fatalf("expected >99%% wire reduction on delta edit: WireSent=%d WireReceived=%d, raw=%d (v1 WireReceived=%d)", out2.WireSent, out2.WireReceived, len(art2), out1.WireReceived)
	}
}

func TestLargeReplyDeltaAndInvalidRejection(t *testing.T) {
	client, server := testStore(t), testStore(t)
	h, _ := fakeTool(t, server)

	var inputs []string
	inputs = append(inputs, "\x05main.zig")
	for i := range 400 {
		inputs = append(inputs, "\x02std/module_"+strings.Repeat("x", 16)+string(rune('a'+(i%26)))+string(rune('0'+(i/26)))+".zig")
	}
	reply1 := zigReply(h.Version, inputs...)
	reply2 := bytes.Clone(reply1)
	reply2[len(reply2)-18] ^= 0x55
	badReply := zigReply(h.Version, append(slices.Clone(inputs), "\x05undeclared.zig")...)

	base := filepath.Join(server.Dir, "tools", h.Version)
	if err := os.WriteFile(filepath.Join(base, "reply1"), reply1, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "reply2"), reply2, 0600); err != nil {
		t.Fatal(err)
	}
	const compiler = `#!/bin/sh
set -eu
if test "$1" = version; then echo 0.17.1; exit 0; fi
test "$1" = build-obj
while test "$1" != --cache-dir; do shift; done
cat >/dev/null
if grep -q v2 main.zig; then
  out="$2/o/00000000000000000000000000005500"
  mkdir -p "$out"
  printf 'object' > "$out/unit.o"
  cat "${0%/*}/reply2"
else
  out="$2/o/00000000000000000000000000000000"
  mkdir -p "$out"
  printf 'object' > "$out/unit.o"
  cat "${0%/*}/reply1"
fi
`
	exe := filepath.Join(base, "zig")
	if err := os.WriteFile(exe, []byte(compiler), 0700); err != nil {
		t.Fatal(err)
	}
	tool := zig.Tool{Exe: exe, Lib: filepath.Join(base, "lib"), Version: h.Version}
	id, err := tool.Fingerprint(server.Dir)
	if err != nil {
		t.Fatal(err)
	}
	h.ToolID = id
	conn := pair(t, server, h)

	p1 := plan(t)
	p1.ToolID = h.ToolID
	out1, err := conn.Submit(client, p1)
	if err != nil || !bytes.Equal(out1.Result.Reply, reply1) {
		t.Fatalf("large reply 1 failed: %v", err)
	}

	p2 := plan(t)
	p2.ToolID = h.ToolID
	if err := os.WriteFile(filepath.Join(p2.Dir, "main.zig"), []byte("source v2"), 0600); err != nil {
		t.Fatal(err)
	}
	p2.Files = []store.File{artifact("main.zig", "source v2")}
	out2, err := conn.Submit(client, p2)
	if err != nil || !bytes.Equal(out2.Result.Reply, reply2) {
		t.Fatalf("large reply 2 failed: %v", err)
	}
	if out2.WireReceived >= int64(len(reply2))/10 {
		t.Fatalf("expected large reply delta compression: WireReceived=%d for %d-byte reply", out2.WireReceived, len(reply2))
	}

	badClient := testStore(t)
	outFile := artifact("unit.o", "never-store-me")
	ans := answer{
		Hit:       true,
		ReplyHash: rawHash(t, store.Sum(badReply)),
		ReplySize: int64(len(badReply)),
		Result:    store.Result{Files: []store.File{outFile}},
	}
	wire := bytes.Join([][]byte{
		packet(t, ans),
		compressed(t, string(badReply)),
		compressed(t, "never-store-me"),
	}, nil)
	if _, err := NewConn(bytes.NewReader(wire), io.Discard).Submit(badClient, p1); err == nil || badClient.Has(outFile) {
		t.Fatalf("invalid large reply accepted or leaked output blob: err=%v has=%v", err, badClient.Has(outFile))
	}
}

// /usr/bin/cc is a link on most systems. A checkout keeps the stricter rule.
func TestUploadLinkedSystemTool(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "gcc"), []byte("compiler"), 0700); err != nil {
		t.Fatal(err)
	}
	// Debian's alternatives are absolute links.
	if err := os.Symlink(filepath.Join(dir, "gcc"), filepath.Join(dir, "cc")); err != nil {
		t.Fatal(err)
	}
	upload := func(from, name string) error {
		root, err := os.OpenRoot(from)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		return NewConn(nil, io.Discard).upload(testStore(t), root, artifact(name, "compiler"))
	}
	system := strings.TrimPrefix(filepath.Join(dir, "cc"), "/")
	if err := upload("/", system); err != nil {
		t.Errorf("linked compiler: %v", err)
	}
	if err := upload(dir, "cc"); err == nil {
		t.Error("followed a link in a checkout")
	}
	if err := os.WriteFile(filepath.Join(dir, "gcc"), []byte("replaced"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := upload("/", system); err == nil {
		t.Error("sent a compiler with other contents than its hash")
	}
}

func TestStagedCObjectReplan(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux C objects")
	}
	s := testStore(t)
	h, log := fakeTool(t, s)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(dir, "unit.c")
	if err := os.WriteFile(source, []byte("int a;"), 0600); err != nil {
		t.Fatal(err)
	}
	planner := &zig.Sources{Cache: s.Dir}
	tool := zig.Tool{Exe: filepath.Join(filepath.Dir(log), "zig"), Lib: filepath.Join(filepath.Dir(log), "lib"), Version: h.Version}
	p, err := planner.Plan(tool, h.ToolID, dir, []string{"build-obj", "unit.c", "-target", "x86_64-linux-musl", "-fstrip", "-Osmall"}, false)
	if err != nil || p.Local() {
		t.Fatalf("unexpected object plan %+v %v", p, err)
	}
	if err := validate(tool, p.Action, dir, planner); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("int b;"), 0600); err != nil {
		t.Fatal(err)
	}
	if validate(tool, p.Action, dir, planner) == nil {
		t.Fatal("staged C file changed")
	}
}

func TestCLibraryMismatchBeforeUpload(t *testing.T) {
	client, server := testStore(t), testStore(t)
	h, log := fakeTool(t, server)
	conn := pair(t, server, h)
	p := plan(t)
	p.ToolID = h.ToolID
	original := p.Args
	p.Args = []string{"build-obj", "input.c", "-target", "aarch64-linux-musl", "-fstrip"}
	if _, err := conn.Submit(client, p); !errors.Is(err, ErrAction) || !strings.Contains(err.Error(), "missing Zig C library") {
		t.Fatalf("accepted C request without identity: %v", err)
	}
	p.CLibrary = store.Sum([]byte("wrong C library"))
	if _, err := conn.Submit(client, p); !errors.Is(err, ErrAction) || !strings.Contains(err.Error(), "different Zig C library") {
		t.Fatalf("expected C toolchain rejection: %v", err)
	}
	if server.Has(p.Files[0]) {
		t.Fatal("worker accepted source before checking C library")
	}
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Fatal("compiler ran on mismatch")
	}
	p.CLibrary = ""
	p.Args = original
	if _, err := conn.Submit(client, p); err != nil {
		t.Fatalf("refusal broke the next action: %v", err)
	}
}
