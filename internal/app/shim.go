package app

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"gust/internal/shim"
	"gust/internal/store"
	"gust/internal/zig"
)

const (
	socketEnv = "GUST_INTERNAL_SOCKET"
	realEnv   = "GUST_INTERNAL_ZIG"
)

func IsShim() bool {
	return filepath.Base(os.Args[0]) == "zig" && os.Getenv(realEnv) != ""
}

func execZig(args []string) int {
	real := os.Getenv(realEnv)
	env := slices.DeleteFunc(os.Environ(), func(s string) bool {
		return strings.HasPrefix(s, realEnv+"=") || strings.HasPrefix(s, socketEnv+"=")
	})
	err := syscall.Exec(real, append([]string{real}, args...), env)
	fmt.Fprintln(os.Stderr, "gust:", err)
	return 126
}

// The shim leaves stdin untouched until the coordinator has a complete result.
// An unsupported invocation, a broken socket or a compiler error therefore
// resumes ordinary Zig, including its original diagnostics and exit behavior.
func Shim(args []string) int {
	if !zig.IsArgumentFile(args) && (len(args) == 0 || (!zig.IsCompile(args) && args[0] != "translate-c") || args[len(args)-1] != "--listen=-") {
		return execZig(args)
	}
	dir, err := os.Getwd()
	if err != nil {
		return execZig(args)
	}
	conn, err := net.DialTimeout("unix", os.Getenv(socketEnv), 2*time.Second)
	if err != nil {
		return execZig(args)
	}
	defer conn.Close()
	if shim.WriteRequest(conn, dir, args) != nil {
		return execZig(args)
	}
	data, err := shim.ReadReply(conn)
	if err != nil || len(data) == 0 {
		return execZig(args)
	}
	var input [16]byte
	if _, err := io.ReadFull(os.Stdin, input[:]); err != nil || !bytes.Equal(input[:], zig.UpdateExit[:]) {
		fmt.Fprintln(os.Stderr, "gust: unexpected Zig compiler request")
		return 1
	}
	if _, err := os.Stdout.Write(data); err != nil {
		return 1
	}
	if _, err := conn.Write([]byte{shim.Ack}); err != nil {
		return 1
	}
	return 0
}

func shimPath(cache string) (string, error) {
	switch path := os.Getenv("GUST_ZIG_SHIM"); path {
	case "", "auto":
		if shim.Available() {
			return shim.Install(cache)
		}
	case "zig":
		return shim.Install(cache)
	case "go":
	default:
		return filepath.Abs(path)
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	path := filepath.Join(cache, "shims", store.Sum([]byte(exe)), "zig")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return "", err
	}
	if err := os.Symlink(exe, path); err != nil {
		got, readErr := os.Readlink(path)
		if readErr != nil || got != exe {
			return "", errors.New("cannot create private Zig shim")
		}
	}
	return path, nil
}

func (b *build) handle(c net.Conn) {
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	cwd, args, err := shim.ReadRequest(c)
	if err != nil {
		return
	}
	_ = c.SetReadDeadline(time.Time{})
	dir, err := filepath.EvalSymlinks(cwd)
	if err != nil || dir != b.dir {
		b.fallback(errors.New("the compiler runs in another directory"), args...)
		return
	}
	planned := time.Now()
	args, err = zig.ExpandArguments(b.dir, args)
	var p zig.Plan
	if err == nil {
		p, err = b.sources.Plan(b.tool, b.id, b.dir, args, true)
	}
	p.Scan = time.Since(planned)
	var reply []byte
	if err == nil {
		reply, _, err = b.compile(p)
	}
	if err != nil {
		if !errors.Is(err, zig.ErrScript) {
			b.fallback(err, args...)
		}
		reply = nil
		defer b.holdSlot(c, args)()
	}
	_ = c.SetDeadline(time.Now().Add(30 * time.Second))
	if err := shim.Reply(c, reply); err != nil {
		b.fallback(fmt.Errorf("shim did not deliver reply: %w", err), args...)
	}
}

// holdSlot waits until the client has room for a compiler that Zig runs
// itself. The shim becomes that compiler once it has its reply, so the slot
// stays taken until the process behind c ends. The returned function starts
// that wait and must follow the reply.
func (b *build) holdSlot(c net.Conn, args []string) func() {
	// An incremental compiler can outlive this build and would keep its slot.
	if b.pool == nil || slices.Contains(args, "-fincremental") {
		return func() {}
	}
	release, err := b.pool.LocalSlot(b.ctx)
	if err != nil {
		return func() {}
	}
	wait := peerExit(b.ctx, c)
	return func() {
		b.handlers.Go(func() {
			defer release()
			wait()
		})
	}
}

// widen gives Zig more jobs, so that workers have enough to do. Zig's limit
// also covers tests and other programs it starts itself. It stays as it is
// unless the build has too few of them to use the added jobs.
func (b *build) widen(cmd *exec.Cmd) {
	if b.moreJobs <= b.jobs {
		return
	}
	programs, err := b.tool.Programs(b.ctx, cmd, os.Stderr)
	if err != nil || uint64(programs) > b.jobs {
		return
	}
	b.jobs = b.moreJobs
	zig.WithJobs(cmd, "-j"+strconv.FormatUint(b.jobs, 10))
}

func (b *build) runGraph(cmd *exec.Cmd) (int, error) {
	tmp, err := os.MkdirTemp("", "gust-")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(tmp)
	addr := filepath.Join(tmp, "s")
	ln, err := net.Listen("unix", addr)
	if err != nil {
		return 0, err
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			b.handlers.Go(func() { b.handle(c) })
		}
	}()
	cmd.Env = append(os.Environ(), socketEnv+"="+addr, realEnv+"="+b.tool.Exe)
	b.widen(cmd)
	code := run(cmd)
	ln.Close()
	<-done
	b.cancel()
	b.handlers.Wait()
	return code, nil
}
