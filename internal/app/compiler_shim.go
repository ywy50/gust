package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"gust/internal/cppcompile"
	"gust/internal/store"
	"gust/internal/traditional"
)

type rustRequest struct {
	Dir, Compiler string
	Args, Env     []string
	Terminal      *cppcompile.Terminal
}

// compilerReply is the shim's compiler stdout and stderr. Language packages
// keep their own Reply types for cache records.
type compilerReply struct {
	Stdout, Stderr []byte
}

type rustResponse struct {
	Reply *compilerReply
	Local bool
	// Record asks for the messages of a successful local compilation.
	Record bool
}

func compilerShim(args []string, socket string) int {
	if len(args) == 0 {
		return 2
	}
	exe, err := exec.LookPath(args[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 127
	}
	if traditional.CompilerRunsGust(exe) {
		// Inner call asks coordinator itself; holding a slot here would deadlock.
		if err := syscall.Exec(exe, args, os.Environ()); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
		return 126
	}
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, socket+"=")
	})
	dir, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "gust:", err)
		return 126
	}
	reply, record, lease, err := requestRust(os.Getenv(socket), rustRequest{Dir: dir, Compiler: exe, Args: args[1:], Env: env, Terminal: cppcompile.CurrentTerminal()})
	if err != nil {
		fmt.Fprintln(os.Stderr, "gust: compiler coordinator:", err)
		return 126
	}
	if reply != nil {
		_, outErr := os.Stdout.Write(reply.Stdout)
		_, errErr := os.Stderr.Write(reply.Stderr)
		if outErr != nil || errErr != nil {
			return 1
		}
		return 0
	}
	defer lease.Close()
	if record {
		return recordRust(lease, exe, args, env)
	}
	if err := syscall.Exec(exe, args, env); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	return 126
}

// recordRust runs rustc and reports output to coordinator (lease ends on store or exit).
func recordRust(lease *os.File, exe string, args, env []string) int {
	runtime.LockOSThread() // The compiler ends with this thread.
	var reply compilerReply
	var stdout, stderr bytes.Buffer
	cmd := &exec.Cmd{Path: exe, Args: args, Env: env, Stdin: os.Stdin, SysProcAttr: dieWithParent(),
		Stdout: io.MultiWriter(os.Stdout, &stdout), Stderr: io.MultiWriter(os.Stderr, &stderr)}
	err := cmd.Run()
	var failed *exec.ExitError
	if errors.As(err, &failed) {
		if status, ok := failed.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			// Cargo reports the signal that ended its compiler.
			signal.Reset(status.Signal())
			_ = syscall.Kill(os.Getpid(), status.Signal())
			time.Sleep(time.Second)
		}
		return failed.ExitCode()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 126
	}
	reply.Stdout, reply.Stderr = stdout.Bytes(), stderr.Bytes()
	// Wait for store before exiting (Ninja deletes depfiles immediately after exit).
	if json.NewEncoder(lease).Encode(reply) == nil && syscall.Shutdown(int(lease.Fd()), syscall.SHUT_WR) == nil {
		_, _ = io.Copy(io.Discard, lease)
	}
	return 0
}

func requestRust(addr string, req rustRequest) (*compilerReply, bool, *os.File, error) {
	conn, err := net.DialTimeout("unix", addr, 2*time.Second)
	if err != nil {
		return nil, false, nil, err
	}
	defer conn.Close()
	_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return nil, false, nil, err
	}
	var reply rustResponse
	if err := json.NewDecoder(io.LimitReader(conn, store.MaxRecord)).Decode(&reply); err != nil {
		return nil, false, nil, err
	}
	if !reply.Local {
		if reply.Reply == nil {
			return nil, false, nil, io.ErrUnexpectedEOF
		}
		return reply.Reply, false, nil, nil
	}
	// Keep local slot held across exec without disturbing Cargo jobserver FDs or exit status.
	lease, err := conn.(*net.UnixConn).File()
	if err != nil {
		return nil, false, nil, err
	}
	_, _, errno := syscall.Syscall(syscall.SYS_FCNTL, lease.Fd(), syscall.F_SETFD, 0)
	if errno != 0 {
		lease.Close()
		return nil, false, nil, errno
	}
	return nil, reply.Record, lease, nil
}

func handleCompiler(ctx context.Context, conn net.Conn, compile func(rustRequest, func(context.Context) (store.Result, error), func(context.Context) (*compilerReply, error)) *compilerReply) {
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	var req rustRequest
	if err := json.NewDecoder(io.LimitReader(conn, store.MaxRecord)).Decode(&req); err != nil {
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	encoder := json.NewEncoder(conn)
	local := func(context.Context) (store.Result, error) {
		if err := encoder.Encode(rustResponse{Local: true}); err != nil {
			return store.Result{}, err
		}
		_, err := io.Copy(io.Discard, conn)
		return store.Result{}, err
	}
	record := func(context.Context) (*compilerReply, error) {
		if err := encoder.Encode(rustResponse{Local: true, Record: true}); err != nil {
			return nil, err
		}
		var reply compilerReply
		if err := json.NewDecoder(io.LimitReader(conn, store.MaxRecord)).Decode(&reply); err != nil {
			return nil, nil // It failed, and Cargo already has its messages.
		}
		_, err := io.Copy(io.Discard, conn)
		return &reply, err
	}
	reply := compile(req, local, record)
	if reply != nil {
		_ = encoder.Encode(rustResponse{Reply: reply})
	}
}
