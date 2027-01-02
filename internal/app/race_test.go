package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"gust/internal/fleet"
	"gust/internal/store"
)

// fakeCompiler starts a second process, like gcc, and says when both run. It
// writes half of its output first.
const fakeCompiler = `#!/bin/sh
echo run >> starts
sleep 60 &
echo half > output
echo "$$ $!" > pids.tmp && mv pids.tmp pids
echo message
echo warning >&2
while [ ! -e go ]; do sleep 0.01; done
kill $!
echo whole > output
case "$1" in
fail) exit 3;;
signal) kill -SEGV $$;;
esac
`

// raceContext marks a local compile as the repeat of a worker's job.
func raceContext(ctx context.Context) context.Context { return fleet.Race(ctx, "gust-a") }

type raceShim struct {
	*testing.T
	dir            string
	cmd            *exec.Cmd
	stdout, stderr bytes.Buffer
}

// startShim runs the process that a build tool takes for its compiler.
func startShim(t *testing.T, mode string, compile func(s *raceShim, local func(context.Context) (store.Result, error), record func(context.Context) (*compilerReply, error)) *compilerReply) *raceShim {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	s := &raceShim{T: t, dir: t.TempDir()}
	compiler := filepath.Join(s.dir, "compiler")
	if err := os.WriteFile(compiler, []byte(fakeCompiler), 0700); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(s.dir, "s")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		handleCompiler(ctx, conn, func(_ rustRequest, local func(context.Context) (store.Result, error), record func(context.Context) (*compilerReply, error)) *compilerReply {
			return compile(s, local, record)
		})
	}()
	s.cmd = &exec.Cmd{Path: gustBinary(t), Args: []string{rustLauncher, compiler, mode}, Dir: s.dir}
	s.cmd.Env = []string{rustSocket + "=" + sock, "PATH=/usr/bin:/bin"}
	s.cmd.Stdout, s.cmd.Stderr = &s.stdout, &s.stderr
	if err := s.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	return s
}

// processes waits for the compiler and returns its two process numbers.
func (s *raceShim) processes() (pids []int) {
	s.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		data, err := os.ReadFile(filepath.Join(s.dir, "pids"))
		if err != nil {
			continue
		}
		for _, field := range strings.Fields(string(data)) {
			pid, _ := strconv.Atoi(field)
			pids = append(pids, pid)
		}
		return pids
	}
	s.Error("the compiler did not start")
	return nil
}

func (s *raceShim) finishCompiler() {
	if err := os.WriteFile(filepath.Join(s.dir, "go"), nil, 0600); err != nil {
		s.Error(err)
	}
}

func (s *raceShim) gone(pids []int) {
	s.Helper()
	for _, pid := range pids {
		data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if err == nil && !strings.Contains(string(data), ") Z ") {
			s.Errorf("process %d is still there: %s", pid, data)
		}
	}
}

func (s *raceShim) ends(code int, stdout, stderr string) {
	s.Helper()
	_ = s.cmd.Wait()
	if got := s.cmd.ProcessState.ExitCode(); got != code || s.stdout.String() != stdout || s.stderr.String() != stderr {
		s.Errorf("exit %d, %q, %q, want %d, %q, %q", got, &s.stdout, &s.stderr, code, stdout, stderr)
	}
}

func (s *raceShim) starts() int {
	data, _ := os.ReadFile(filepath.Join(s.dir, "starts"))
	return strings.Count(string(data), "run")
}

func TestRepeat(t *testing.T) {
	type compile = func(s *raceShim, local func(context.Context) (store.Result, error), record func(context.Context) (*compilerReply, error)) *compilerReply
	for _, tc := range []struct {
		name, mode     string
		compile        compile
		code, starts   int
		stdout, stderr string
		output         string
	}{
		{name: "it wins", mode: "ok", compile: func(s *raceShim, _ func(context.Context) (store.Result, error), record func(context.Context) (*compilerReply, error)) *compilerReply {
			go func() { s.processes(); s.finishCompiler() }()
			reply, err := record(raceContext(s.Context()))
			if err != nil || reply == nil || string(reply.Stdout) != "message\n" || string(reply.Stderr) != "warning\n" {
				s.Errorf("recorded %v, %v", reply, err)
			}
			return nil
		}, starts: 1, stdout: "message\n", stderr: "warning\n", output: "whole\n"},
		{name: "it wins with an error", mode: "fail", compile: func(s *raceShim, _ func(context.Context) (store.Result, error), record func(context.Context) (*compilerReply, error)) *compilerReply {
			go func() { s.processes(); s.finishCompiler() }()
			if reply, err := record(raceContext(s.Context())); reply != nil || err != nil {
				s.Errorf("recorded %v, %v", reply, err)
			}
			return nil
		}, code: 3, starts: 1, stdout: "message\n", stderr: "warning\n", output: "whole\n"},
		{name: "a signal ends it and the worker failed", mode: "signal", compile: func(s *raceShim, local func(context.Context) (store.Result, error), _ func(context.Context) (*compilerReply, error)) *compilerReply {
			go func() { s.processes(); s.finishCompiler() }()
			if _, err := local(raceContext(s.Context())); !errors.Is(err, errSignal) {
				s.Errorf("signal reported as %v", err)
			}
			return nil
		}, code: -1, starts: 1, stdout: "message\n", stderr: "warning\n", output: "whole\n"},
		{name: "the worker wins", mode: "ok", compile: func(s *raceShim, _ func(context.Context) (store.Result, error), record func(context.Context) (*compilerReply, error)) *compilerReply {
			ctx, cancel := context.WithCancel(raceContext(s.Context()))
			var pids []int
			go func() { pids = s.processes(); cancel() }()
			if reply, err := record(ctx); reply != nil || !errors.Is(err, context.Canceled) {
				s.Errorf("recorded %v, %v", reply, err)
			}
			s.gone(pids)
			if err := os.WriteFile(filepath.Join(s.dir, "output"), []byte("worker\n"), 0600); err != nil {
				s.Error(err)
			}
			return &compilerReply{Stdout: []byte("remote\n"), Stderr: []byte("remote warning\n")}
		}, starts: 1, stdout: "remote\n", stderr: "remote warning\n", output: "worker\n"},
		{name: "both finish and the worker counts", mode: "ok", compile: func(s *raceShim, _ func(context.Context) (store.Result, error), record func(context.Context) (*compilerReply, error)) *compilerReply {
			go func() { s.processes(); s.finishCompiler() }()
			if _, err := record(raceContext(s.Context())); err != nil {
				s.Error(err)
			}
			return &compilerReply{Stdout: []byte("remote\n")}
		}, starts: 1, stdout: "remote\n", output: "whole\n"},
		{name: "the worker wins with a useless result", mode: "ok", compile: func(s *raceShim, local func(context.Context) (store.Result, error), record func(context.Context) (*compilerReply, error)) *compilerReply {
			ctx, cancel := context.WithCancel(raceContext(s.Context()))
			go func() { s.processes(); cancel() }()
			_, _ = record(ctx)
			s.finishCompiler()
			if _, err := local(s.Context()); err != nil {
				s.Error(err)
			}
			return nil
		}, starts: 2, stdout: "message\n", stderr: "warning\n", output: "whole\n"},
		{name: "the coordinator disappears", mode: "ok", compile: func(s *raceShim, _ func(context.Context) (store.Result, error), record func(context.Context) (*compilerReply, error)) *compilerReply {
			return nil // Closes the connection without any order.
		}, code: 126, stderr: "gust: compiler coordinator: EOF\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := startShim(t, tc.mode, tc.compile)
			s.ends(tc.code, tc.stdout, tc.stderr)
			if got := s.starts(); got != tc.starts {
				t.Errorf("%d compiles, want %d", got, tc.starts)
			}
			if got, _ := os.ReadFile(filepath.Join(s.dir, "output")); string(got) != tc.output {
				t.Errorf("output %q, want %q", got, tc.output)
			}
			if tc.starts != 0 {
				s.gone(s.processes())
			}
		})
	}
}

// Ctrl+C reaches only the waiting process, because its compiler has a group of
// its own. A lost connection means that Gust itself was killed.
func TestInterruptedRepeatLeavesNothing(t *testing.T) {
	for name, end := range map[string]func(*raceShim){
		"Ctrl+C":          func(s *raceShim) { _ = s.cmd.Process.Signal(syscall.SIGINT) },
		"ended":           func(s *raceShim) { _ = s.cmd.Process.Signal(syscall.SIGTERM) },
		"lost connection": nil,
	} {
		t.Run(name, func(t *testing.T) {
			lost := make(chan struct{})
			s := startShim(t, "ok", func(s *raceShim, _ func(context.Context) (store.Result, error), record func(context.Context) (*compilerReply, error)) *compilerReply {
				done := make(chan struct{})
				go func() { defer close(done); _, _ = record(raceContext(s.Context())) }()
				select {
				case <-done:
				case <-lost:
				}
				return nil
			})
			pids := s.processes()
			if end != nil {
				end(s)
			} else {
				close(lost)
			}
			_ = s.cmd.Wait()
			status := s.cmd.ProcessState.Sys().(syscall.WaitStatus)
			if end != nil && !status.Signaled() || end == nil && status.ExitStatus() != 126 {
				t.Errorf("ended with %v", s.cmd.ProcessState)
			}
			if s.stdout.Len() != 0 {
				t.Errorf("printed %q", &s.stdout)
			}
			s.gone(pids)
		})
	}
}

func TestTerminalMessagesDoNotRace(t *testing.T) {
	r := racer{terminal: true}
	if _, err := r.run(raceContext(t.Context())); !errors.Is(err, fleet.ErrNoRace) {
		t.Error(err)
	}
}
