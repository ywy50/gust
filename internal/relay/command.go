package relay

import (
	"context"
	"io"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Command is what the relay runs for a stream. Closing In asks it to end.
type Command struct {
	In   io.WriteCloser
	Out  io.ReadCloser
	Kill func()        // ends it without its cooperation, also repeatedly
	Wait func() string // returns its last words once it has ended
}

// Process starts a program for a stream.
func Process(cmd *exec.Cmd) (*Command, error) {
	errors := &tail{}
	cmd.Stderr = errors
	cmd.WaitDelay = grace
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		_ = in.Close()
		if stdin, ok := cmd.Stdin.(io.Closer); ok {
			_ = stdin.Close()
		}
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	var waited atomic.Bool
	killGroup := func() {
		if waited.Load() || cmd.Process == nil {
			return
		}
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	return &Command{In: in, Out: out,
		Kill: killGroup, // Harmless if the group has already been reaped.
		Wait: func() string {
			killGroup()
			waited.Store(true)
			_ = cmd.Wait()
			return errors.String()
		},
	}, nil
}

// Conversation runs a function of this program for a stream.
func Conversation(ctx context.Context, talk func(context.Context, io.Reader, io.Writer) error) *Command {
	ctx, cancel := context.WithCancel(ctx)
	in, input := io.Pipe()
	output, out := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := talk(ctx, in, out)
		cancel()
		in.Close()
		out.Close()
		done <- err
	}()
	return &Command{In: input, Out: output, Kill: cancel,
		Wait: func() string {
			if err := <-done; err != nil {
				return err.Error()
			}
			return ""
		},
	}
}

// tail keeps the last words of a program's error output.
type tail struct {
	mu   sync.Mutex
	text []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.text = append(t.text, p...)
	if extra := len(t.text) - 4096; extra > 0 {
		t.text = append(t.text[:0], t.text[extra:]...)
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.ToValidUTF8(strings.TrimSpace(string(t.text)), "?")
}

// stop asks the command to end and kills it if it does not.
func (p *process) stop() {
	p.once.Do(func() {
		p.In.Close()
		time.AfterFunc(grace, func() {
			p.Kill()
			p.Out.Close() // A child of the command may still hold it.
		})
	})
}
