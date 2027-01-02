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
	"strings"
	"sync"
	"sync/atomic"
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

// liveBuild belongs to a build that waits for edits. Sources, results and
// workers are checked on every use. The toolchain is not, so look again.
type liveBuild struct {
	exe     string // empty for an ordinary build
	asked   atomic.Uint64
	mu      sync.Mutex
	checked uint64
	err     error
}

// recheck waits for a toolchain check that began after the call. Steps that
// arrive during a check share the next one.
func (b *build) recheck() error {
	l := &b.live
	if l.exe == "" {
		return nil
	}
	ticket := l.asked.Add(1)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.checked < ticket {
		l.checked = l.asked.Load()
		l.err = b.sources.Recheck(b.ctx, l.exe, b.tool, b.id)
	}
	return l.err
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
	var p zig.Plan
	args, err = zig.ExpandArguments(b.dir, args)
	var reply []byte
	if err == nil {
		err = b.recheck()
	}
	if err == nil {
		p, err = b.sources.Plan(b.tool, b.id, b.dir, args, true)
	}
	if err == nil {
		reply, _, err = b.compile(p)
	}
	if err != nil && b.ctx.Err() != nil {
		// Without a reply, the shim would start Zig for a build that has ended.
		_ = c.SetDeadline(time.Now().Add(time.Second))
		_ = shim.Reply(c, []byte{0})
		return
	}
	if err != nil {
		if !errors.Is(err, zig.ErrScript) {
			b.fallback(err, args...)
		}
		reply = nil
	}
	_ = c.SetDeadline(time.Now().Add(30 * time.Second))
	if err := shim.Reply(c, reply); err != nil {
		b.fallback(fmt.Errorf("shim did not deliver reply: %w", err), args...)
	}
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
	code := run(interruptible(cmd))
	ln.Close()
	<-done
	b.cancel()
	b.handlers.Wait()
	return code, nil
}
