package app

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"gust/internal/fleet"
	"gust/internal/rebrewcompile"
)

func TestRebrewDelegation(t *testing.T) {
	for _, runner := range []string{"wine", "wibo", "zine"} {
		t.Run(runner, func(t *testing.T) {
			f := newShellFixture(t)
			f.env = append(f.env, "REBREW_RUNNER="+runner, "REBREW_EXECUTION_BACKEND=unshare")
			f.tool("rebrew", `
read -r line
printf '%s\n' "$REBREW_RUNNER" "$REBREW_EXECUTION_BACKEND" "$PWD" "$line"
printf '<%s>\n' "$@"
printf 'original diagnostic\n' >&2
exit 23
`)
			args := []string{"rebrew", "build", "driver", "cl", "--", "/c", "/Foobj dir/out.obj", ""}
			want := runner + "\nunshare\n" + f.root + "\nstdin payload\n<build>\n<driver>\n<cl>\n<-->\n</c>\n</Foobj dir/out.obj>\n<>\n"
			out, diag := f.run(23, args...)
			if out != want || diag != "original diagnostic\n" {
				t.Fatalf("stdout=%q stderr=%q", out, diag)
			}
			out, diag = f.run(23, append([]string{"--trace=json"}, args...)...)
			trace, original, _ := strings.Cut(diag, "\n")
			var event map[string]string
			if err := json.Unmarshal([]byte(trace), &event); err != nil ||
				event["event"] != "rebrew_delegate" || event["reason"] == "" ||
				out != want || original != "original diagnostic\n" {
				t.Fatalf("stdout=%q stderr=%q", out, diag)
			}
			if _, err := os.Stat(f.cache); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("delegation touched Gust cache: %v", err)
			}
		})
	}
}

func TestRebrewProcessReplacement(t *testing.T) {
	f := newShellFixture(t)
	f.tool("rebrew", `kill -TERM "$$"`)
	cmd := exec.CommandContext(t.Context(), f.exe, "rebrew")
	cmd.Env = f.env
	var exit *exec.ExitError
	if err := cmd.Run(); !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGTERM {
		t.Fatalf("want Rebrew's SIGTERM, got %v", err)
	}
	f.env = append(f.env, "PATH="+f.bin)
	if err := os.Remove(filepath.Join(f.bin, "rebrew")); err != nil {
		t.Fatal(err)
	}
	f.run(127, "rebrew", "--version")
}

func TestRebrewWorkerSocketOptIn(t *testing.T) {
	f := newShellFixture(t)
	f.tool("rebrew", `
if [ -S "${GUST_REBREW_SOCKET:-}" ]; then
  printf 'worker socket\n'
else
  printf 'plain\n'
fi
`)
	f.env = append(f.env, "GUST_REBREW=sortie", "GUST_WORKERS=gust-fixture")
	stdout, _ := f.run(0, "rebrew", "verify", "-j80")
	if stdout != "worker socket\n" {
		t.Fatalf("expected private socket, got %q", stdout)
	}
	for _, mode := range []string{"--local", "--no-cache"} {
		stdout, _ := f.run(0, mode, "rebrew", "verify", "-j80")
		if stdout != "plain\n" {
			t.Errorf("%s opened a worker socket: %q", mode, stdout)
		}
	}
	config := filepath.Join(f.root, "workers.json")
	if err := os.WriteFile(config, []byte(`{"workers":["gust-fixture"],"rebrew":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	f.env = append(f.env[:len(f.env)-2], "GUST_CONFIG="+config)
	stdout, _ = f.run(0, "rebrew", "verify", "-j80")
	if stdout != "worker socket\n" {
		t.Fatalf("saved opt-in did not open a socket: %q", stdout)
	}
	f.env = append(f.env, "GUST_REBREW=off")
	stdout, _ = f.run(0, "rebrew", "verify", "-j80")
	if stdout != "plain\n" {
		t.Fatalf("environment opt-out opened a socket: %q", stdout)
	}
}

func TestRebrewInheritedSocketsRespectLocalBuilds(t *testing.T) {
	f := newShellFixture(t)
	f.tool("rebrew", `printf '%s,%s\n' "${GUST_REBREW_SOCKET-unset}" "${REBREW_ACTION_SOCKET-unset}"`)
	f.tool("make", "exec rebrew verify")
	f.env = append(f.env, rebrewSocketEnv+"=legacy", rebrewActionSocketEnv+"=upstream")
	for _, args := range [][]string{{"make"}, {"sh", "-c", "rebrew verify"}, {"rebrew", "verify"}} {
		if got, _ := f.run(0, args...); got != "legacy,upstream\n" {
			t.Errorf("%q lost inherited sockets: %q", args, got)
		}
		for _, flag := range []string{"--local", "--no-cache", "--workers=off"} {
			if got, _ := f.run(0, append([]string{flag}, args...)...); got != "unset,unset\n" {
				t.Errorf("%s %q leaked inherited sockets: %q", flag, args, got)
			}
		}
	}
}

func TestCMakeRebrewWorkerSocket(t *testing.T) {
	f := newShellFixture(t)
	f.tool("cmake", `
test "$*" = '--build existing -j8' || exit 3
test "$CMAKE_C_COMPILER_LAUNCHER" = original || exit 4
exec rebrew build driver cl
`)
	f.tool("rebrew", `
test "$*" = 'build driver cl' || exit 5
test "${REBREW_ACTION_SOCKET:-}" = "${GUST_REBREW_SOCKET:-}" || exit 6
if [ -S "${GUST_REBREW_SOCKET:-}" ]; then
  printf '%s\n' "$GUST_REBREW_SOCKET"
elif [ -n "${GUST_REBREW_SOCKET:-}" ]; then
  printf 'stale socket\n'
else
  printf 'local\n'
fi
exit 23
`)
	f.env = append(f.env, "CMAKE_C_COMPILER_LAUNCHER=original", "GUST_WORKERS=gust-fixture", "GUST_REBREW=sortie")
	build := []string{"cmake", "--build", "existing", "-j8"}
	stdout, _ := f.run(23, build...)
	socket := strings.TrimSpace(stdout)
	if !filepath.IsAbs(socket) || filepath.Base(socket) != "compiler.sock" {
		t.Fatalf("expected private socket from the CMake child, got %q", stdout)
	}
	if _, err := os.Stat(socket); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("CMake left a compiler socket: %v", err)
	}
	f.env = append(f.env, rebrewSocketEnv+"="+socket)
	for _, flag := range []string{"--local", "--no-cache"} {
		stdout, _ := f.run(23, append([]string{flag}, build...)...)
		if stdout != "local\n" {
			t.Errorf("%s forwarded an inherited Rebrew route: %q", flag, stdout)
		}
	}
}

func TestRebrewProjectDirFromCMakeBuildTree(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	build := filepath.Join(root, ".scratch", "build")
	if err := os.MkdirAll(build, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "rebrew-project.toml"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if got := rebrewProjectDir(build); got != root {
		t.Fatalf("selected %q, expected %q", got, root)
	}
}

func TestRebrewWorkerCompilerFailureAndFallback(t *testing.T) {
	image := "sha256:" + strings.Repeat("a", 64)
	action := rebrewcompile.Action{
		Version: 1, Image: image, Profile: "msvc-6.0-sp5", Runner: "wine", TimeoutMS: 3000,
		Args: []string{"/c", "broken.c"}, Inputs: map[string][]byte{"broken.c": []byte("#error broken")}, Outputs: []string{"broken.obj"},
	}
	peer := filepath.Join(t.TempDir(), "sortie")
	workers := rebrewWorkers{
		config: fleet.Config{Sortie: peer, Workers: []string{"gust-fixture"}},
		ready:  make(chan string, 1),
	}
	workers.ready <- "gust-fixture"
	prepare := func(body string) {
		t.Helper()
		script := "#!/bin/sh\nset -eu\ntest \"$*\" = 'exec gust-fixture -- " + rebrewWorkerCommand + "'\ncat >/dev/null\n" + body + "\n"
		if err := os.WriteFile(peer, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	prepare(`printf '%s\n' '{"decision":"compiled","image":"` + image + `","exit_code":2,"stderr":"broken"}'`)
	result := workers.compile(t.Context(), action)
	if result.Decision != "compiled" || result.ExitCode != 2 || result.Stderr != "broken" {
		t.Fatalf("compiler failure was lost: %+v", result)
	}
	prepare("exit 23")
	if result := workers.compile(t.Context(), action); result.Decision != "local" {
		t.Fatalf("lost worker did not fall back: %+v", result)
	}
	prepare(`printf '%s\n' '{"decision":"compiled","image":"` + image + `","exit_code":null}'`)
	if result := workers.compile(t.Context(), action); result.Decision != "local" {
		t.Fatalf("missing compiler status did not fall back: %+v", result)
	}
}

func TestRebrewCompileKillsDescendants(t *testing.T) {
	image := "sha256:" + strings.Repeat("a", 64)
	action := rebrewcompile.Action{
		Version: 1, Image: image, Profile: "msvc-6.0-sp5", Runner: "wine", TimeoutMS: 400,
		Args: []string{"/c", "hang.c"}, Inputs: map[string][]byte{"hang.c": []byte("int hang;\n")}, Outputs: []string{"hang.obj"},
	}
	dir := t.TempDir()
	peer := filepath.Join(dir, "sortie")
	pidFile := filepath.Join(dir, "child.pid")
	script := "#!/bin/sh\nset -eu\ncat >/dev/null\nsleep 30 &\necho $! > '" + pidFile + "'\nwait\n"
	if err := os.WriteFile(peer, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	workers := rebrewWorkers{
		config: fleet.Config{Sortie: peer, Workers: []string{"gust-fixture"}},
		ready:  make(chan string, 1),
	}
	workers.ready <- "gust-fixture"
	if result := workers.compile(t.Context(), action); result.Decision != "local" {
		t.Fatalf("hung worker did not fall back: %+v", result)
	}
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		t.Fatalf("child pid: %q", data)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	deadline := time.Now().Add(2 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatal("descendant survived the worker timeout")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRebrewReadsCurrentInputsOnEveryInvocation(t *testing.T) {
	f := newShellFixture(t)
	f.tool("rebrew", `
cat source generated runner compiler sdk isolation
printf 'ran driver\n' >&2
`)
	inputs := []string{"source", "generated", "runner", "compiler", "sdk", "isolation"}
	write := func(name, contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(f.root, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range inputs {
		write(name, name+"-original\n")
	}
	want := strings.Join(inputs, "-original\n") + "-original\n"
	check := func() {
		t.Helper()
		out, diag := f.run(0, "rebrew", "build", "driver", "cl", "--", "/c")
		if out != want || diag != "ran driver\n" {
			t.Fatalf("stdout=%q stderr=%q", out, diag)
		}
	}
	check()
	check()
	for _, name := range inputs {
		write(name, name+"-modified\n")
		want = strings.Replace(want, name+"-original\n", name+"-modified\n", 1)
		check()
	}
}

func TestRebrewUpstreamOffer(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(root, "rebrew_batch_fixture")
	if err := os.Mkdir(stage, 0700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(stage, "sample.c")
	input := []byte("int sample;\n")
	if err := os.WriteFile(source, input, 0600); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(input)
	image := "sha256:" + strings.Repeat("a", 64)
	offer := rebrewcompile.Offer{
		Protocol: rebrewcompile.OfferProtocol, Version: 1, Toolchain: "msvc-6.0-sp5",
		Image: image, Runner: "wine", CWD: "/work", TimeoutMS: 5_000,
		Args: []string{"/usr/local/bin/cl", "/c", "sample.c"},
		Env:  map[string]string{"HOME": "/home/rebrew", "WINEPREFIX": "/opt/wineprefix"},
		Inputs: map[string]rebrewcompile.OfferInput{
			"/work/sample.c": {Host: source, SHA256: hex.EncodeToString(digest[:]), Size: len(input)},
		},
		Directories: []string{"/work"}, Outputs: []string{"/work/sample.obj"},
	}
	obj := make([]byte, 128)
	binary.LittleEndian.PutUint16(obj[0:2], 0x14c)
	binary.LittleEndian.PutUint16(obj[2:4], 1)
	copy(obj[20:], ".text")
	binary.LittleEndian.PutUint32(obj[36:40], 1)
	binary.LittleEndian.PutUint32(obj[40:44], 60)
	sum := sha256.Sum256(obj)
	reply := rebrewcompile.OfferResult{
		Version: 1, Decision: "executed", Image: image, Stdout: "sample.c\r\n", Stderr: "diagnostic\r\n",
		Outputs: map[string]rebrewcompile.Output{
			"/work/sample.obj": {Data: obj, SHA256: hex.EncodeToString(sum[:])},
		},
	}
	peer := filepath.Join(root, "sortie")
	requestLog := filepath.Join(root, "request.log")
	workers := rebrewWorkers{
		config: fleet.Config{Sortie: peer, Workers: []string{"gust-fixture"}},
		ready:  make(chan string, 1), project: root, tempRoots: []string{root},
	}
	workers.ready <- "gust-fixture"
	preparePeer := func(reply rebrewcompile.OfferResult) {
		t.Helper()
		data, err := json.Marshal(reply)
		if err != nil {
			t.Fatal(err)
		}
		script := "#!/bin/sh\nset -eu\n" +
			"test \"$*\" = 'exec gust-fixture -- " + rebrewActionWorkerCommand + "'\n" +
			"cat > '" + requestLog + "'\n" +
			"printf '%s\\n' '" + string(data) + "'\n"
		if err := os.WriteFile(peer, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	exchange := func(offer any) rebrewcompile.OfferResult {
		t.Helper()
		client, server := net.Pipe()
		defer client.Close()
		_ = client.SetDeadline(time.Now().Add(6 * time.Second))
		done := make(chan struct{})
		go func() {
			defer close(done)
			workers.serve(t.Context(), server)
		}()
		if err := json.NewEncoder(client).Encode(offer); err != nil {
			t.Fatal(err)
		}
		var got rebrewcompile.OfferResult
		if err := rebrewcompile.ReadFrame(client, &got, rebrewcompile.MaxOfferResponse); err != nil {
			t.Fatal(err)
		}
		if a, ok := offer.(rebrewcompile.Offer); ok && a.Protocol == "gust-stock-rebrew" && got.Decision == "executed" {
			if _, err := client.Write([]byte("+")); err != nil {
				t.Fatal(err)
			}
		}
		<-done
		return got
	}

	preparePeer(reply)
	extended := struct {
		rebrewcompile.Offer
		ExtraInputs []string `json:"extra_inputs"`
	}{offer, []string{"generated.h"}}
	if exchange(extended).Decision != "local" {
		t.Fatal("unknown action fields must leave compilation with Rebrew")
	}
	if _, err := os.Stat(requestLog); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unsupported action reached worker: %v", err)
	}
	got := exchange(offer)
	if got.Validate(offer) != nil || got.Stdout != reply.Stdout || got.Stderr != reply.Stderr {
		t.Fatalf("valid worker result lost: %+v", got)
	}
	scriptWithStatus, err := os.ReadFile(peer)
	if err != nil {
		t.Fatal(err)
	}
	missingStatus := strings.Replace(string(scriptWithStatus), `"exit_code":0,`, "", 1)
	if err := os.WriteFile(peer, []byte(missingStatus), 0700); err != nil {
		t.Fatal(err)
	}
	if exchange(offer).Decision != "local" {
		t.Fatal("accepted valid-looking objects with no compiler status")
	}
	preparePeer(reply)
	stock := offer
	stock.Protocol = "gust-stock-rebrew"
	if result := exchange(stock); result.Validate(offer) != nil {
		t.Fatalf("stock handoff failed: %+v", result)
	}
	raw, err := os.ReadFile(requestLog)
	if err != nil {
		t.Fatal(err)
	}
	var sent rebrewcompile.Offer
	if err := json.Unmarshal(raw, &sent); err != nil {
		t.Fatal(err)
	}
	transferred := sent.Inputs["/work/sample.c"]
	if sent.Protocol != rebrewcompile.OfferProtocol || transferred.Host != "" || transferred.Data == nil || string(*transferred.Data) != string(input) {
		t.Fatalf("worker did not receive only the declared bytes: %+v", transferred)
	}
	if err := os.Remove(requestLog); err != nil {
		t.Fatal(err)
	}
	<-workers.ready
	if exchange(offer).Decision != "local" || exchange(stock).Decision != "local" {
		t.Fatal("busy worker did not decline")
	}
	workers.ready <- "gust-fixture"
	if err := os.WriteFile(source, []byte("int change;\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if exchange(offer).Decision != "local" {
		t.Fatal("changed input did not decline")
	}
	if _, err := os.Stat(requestLog); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("busy or stale offer reached worker: %v", err)
	}
	if err := os.WriteFile(source, input, 0600); err != nil {
		t.Fatal(err)
	}
	reply.Image = "sha256:" + strings.Repeat("b", 64)
	preparePeer(reply)
	if exchange(offer).Decision != "local" {
		t.Fatal("wrong worker image did not decline")
	}
	cmake := offer
	cmake.ProjectRoot = &root
	cmake.CWD = filepath.Join(root, "build")
	cmake.Args = []string{"/usr/bin/wine", "/opt/msvc6.0-sp5/VC98/Bin/CL.EXE", "/c", "Z:" + strings.ReplaceAll(source, "/", `\`)}
	cmake.Directories = []string{cmake.CWD}
	cmake.Inputs = map[string]rebrewcompile.OfferInput{source: offer.Inputs["/work/sample.c"]}
	cmake.Outputs = []string{filepath.Join(cmake.CWD, "sample.obj")}
	cmakeReply := reply
	cmakeReply.Image = image
	cmakeReply.Outputs = map[string]rebrewcompile.Output{cmake.Outputs[0]: reply.Outputs["/work/sample.obj"]}
	preparePeer(cmakeReply)
	if got := exchange(cmake); got.Validate(cmake) != nil {
		t.Fatalf("CMake offer lost its result: %+v", got)
	}
	raw, err = os.ReadFile(requestLog)
	if err != nil {
		t.Fatal(err)
	}
	var sentCMake rebrewcompile.Offer
	if err := json.Unmarshal(raw, &sentCMake); err != nil {
		t.Fatal(err)
	}
	if sentCMake.ProjectRoot == nil || *sentCMake.ProjectRoot != root || sentCMake.CWD != cmake.CWD ||
		sentCMake.Args[3] != cmake.Args[3] || sentCMake.Inputs[source].Host != "" ||
		sentCMake.Inputs[source].Data == nil || sentCMake.Outputs[0] != cmake.Outputs[0] {
		t.Fatalf("worker request changed the CMake guest paths: %+v", sentCMake)
	}
	for _, bad := range []rebrewcompile.Offer{
		func() rebrewcompile.Offer {
			bad := cmake
			bad.ProjectRoot = nil
			return bad
		}(),
		func() rebrewcompile.Offer {
			bad := cmake
			bad.Directories = []string{root}
			return bad
		}(),
		func() rebrewcompile.Offer {
			bad := cmake
			other := root + "-other"
			bad.ProjectRoot = &other
			return bad
		}(),
		func() rebrewcompile.Offer {
			bad := cmake
			bad.Outputs = []string{root + "-other/sample.obj"}
			return bad
		}(),
		func() rebrewcompile.Offer {
			bad := cmake
			bad.Inputs = map[string]rebrewcompile.OfferInput{filepath.Join(root, "alias.c"): cmake.Inputs[source]}
			return bad
		}(),
	} {
		if err := os.Remove(requestLog); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if exchange(bad).Decision != "local" {
			t.Fatal("invalid CMake request did not decline")
		}
		if _, err := os.Stat(requestLog); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("invalid CMake request reached the worker: %v", err)
		}
	}
	script := "#!/bin/sh\nset -eu\ncat > '" + requestLog + "'\nexec sleep 30\n"
	if err := os.WriteFile(peer, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	client, server := net.Pipe()
	defer client.Close()
	_ = client.SetWriteDeadline(time.Now().Add(5 * time.Second))
	done := make(chan struct{})
	go func() {
		defer close(done)
		workers.serve(t.Context(), server)
	}()
	offer.TimeoutMS = 30_000
	if err := json.NewEncoder(client).Encode(offer); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if info, err := os.Stat(requestLog); err == nil && info.Size() > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("worker did not receive the action")
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = client.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("closing the producer connection did not cancel the worker")
	}
}
