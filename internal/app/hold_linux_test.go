package app

import (
	"bufio"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"gust/internal/fleet"
	"gust/internal/shim"
	"gust/internal/zig"
)

// TestShimProcess is the child of TestPassedCompilersShareClientSlots. It asks
// for a compile that Gust refuses and then stands in for the compiler.
func TestShimProcess(t *testing.T) {
	addr := os.Getenv("GUST_INTERNAL_TEST_SHIM")
	if addr == "" {
		t.Skip("child process only")
	}
	c, err := net.Dial("unix", addr)
	if err != nil {
		t.Fatal(err)
	}
	dir, _ := os.Getwd()
	if err := shim.WriteRequest(c, dir, []string{"build-exe", "--unknown", "--listen=-"}); err != nil {
		t.Fatal(err)
	}
	if data, err := shim.ReadReply(c); err != nil || len(data) != 0 {
		t.Fatal("expected a compile for Zig", data, err)
	}
	c.Close()
	os.Stdout.WriteString("compiling\n")
	_, _ = io.Copy(io.Discard, os.Stdin)
}

// A compiler that Zig runs itself must take a client slot until it ends.
func TestPassedCompilersShareClientSlots(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pool := fleet.New(t.Context(), fleet.Config{Workers: []string{"gust-1"}, LocalJobs: 1}, nil, zig.Tool{}, "")
	defer pool.Close()
	b := &build{ctx: t.Context(), dir: dir, pool: pool, opts: options{json: true}}
	addr := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			b.handlers.Go(func() { b.handle(c) })
		}
	}()
	type compiler struct {
		stop    io.Closer
		started chan bool
		cmd     *exec.Cmd
	}
	start := func() compiler {
		cmd := exec.Command(os.Args[0], "-test.run=^TestShimProcess$")
		cmd.Dir, cmd.Env = dir, append(os.Environ(), "GUST_INTERNAL_TEST_SHIM="+addr)
		in, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { in.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() })
		started := make(chan bool, 1)
		go func() {
			line, _ := bufio.NewReader(out).ReadString('\n')
			started <- line == "compiling\n"
		}()
		return compiler{in, started, cmd}
	}
	running := func(c compiler) {
		t.Helper()
		select {
		case ok := <-c.started:
			if !ok {
				t.Fatal("the compiler never ran")
			}
		case <-time.After(20 * time.Second):
			t.Fatal("no free slot after the earlier compiler ended")
		}
	}
	first := start()
	running(first)
	second := start()
	select {
	case <-second.started:
		t.Fatal("two compilers share one client slot")
	case <-time.After(300 * time.Millisecond):
	}
	first.stop.Close()
	running(second)
	second.stop.Close()
	b.handlers.Wait()
	if release, err := pool.LocalSlot(t.Context()); err != nil {
		t.Fatal(err)
	} else {
		release()
	}
}
