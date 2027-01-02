package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"gust/internal/fleet"
)

// raceMessage is what the process in place of a compiler tells the coordinator
// while a worker still holds the same job.
type raceMessage struct {
	Stopped        bool // no process of the compiler is left
	Code           int
	Signal         bool
	Stdout, Stderr []byte
}

var errSignal = errors.New("a signal ended the local compiler")

// racer is the coordinator's side of one compiler request.
type racer struct {
	conn     net.Conn
	encoder  *json.Encoder
	decoder  *json.Decoder
	terminal bool
	finished bool // the process waits with a result
}

// localReason explains a local compile. A repeat is reported once it has won.
func localReason(ctx context.Context, reason string) (string, bool) {
	if worker := fleet.Overtaken(ctx); worker != "" {
		reason = "finished before " + worker
	}
	return reason, !fleet.Racing(ctx)
}

// repeatReason explains the result of a repeat.
func repeatReason(done fleet.Done, reason string) string {
	if done.Overtook != "" {
		return "finished before " + done.Overtook
	}
	return reason
}

// run compiles in the waiting process. If ctx ends first, it returns after the
// compiler and everything it started have ended.
func (r *racer) run(ctx context.Context) (*compilerReply, error) {
	if r.terminal {
		return nil, fleet.ErrNoRace
	}
	if r.decoder == nil {
		r.decoder = json.NewDecoder(r.conn)
	}
	if err := r.encoder.Encode(rustResponse{Local: true, Race: true}); err != nil {
		return nil, err
	}
	type answer struct {
		raceMessage
		err error
	}
	got := make(chan answer, 1)
	read := func() {
		var a answer
		a.err = r.decoder.Decode(&a.raceMessage)
		got <- a
	}
	go read()
	select {
	case a := <-got:
		if a.err != nil {
			return nil, a.err
		}
		r.finished = true
		if a.Signal {
			return nil, errSignal
		}
		if a.Code != 0 {
			return nil, nil // Its messages are printed once the result counts.
		}
		return &compilerReply{Stdout: a.Stdout, Stderr: a.Stderr}, nil
	case <-ctx.Done():
		err := r.encoder.Encode(rustResponse{Stop: true})
		for a := <-got; err == nil && a.err == nil && !a.Stopped; a = <-got {
			go read() // It finished while the order was on its way.
		}
		return nil, ctx.Err()
	}
}

// raceChild is the other side: the process that a build tool started as its
// compiler. It holds back the messages until the coordinator decides.
type raceChild struct {
	exe       string
	args, env []string

	cmd            *exec.Cmd
	stdout, stderr bytes.Buffer
	ended          chan struct{}
	err            error
	published      bool
}

// next follows the coordinator's orders and returns the first that is final.
func (c *raceChild) next(conn io.ReadWriter) (rustResponse, error) {
	decoder, encoder := json.NewDecoder(conn), json.NewEncoder(conn)
	type order struct {
		rustResponse
		err error
	}
	orders := make(chan order, 1)
	var signals chan os.Signal
	for {
		go func() {
			var o order
			o.err = decoder.Decode(&o.rustResponse)
			orders <- o
		}()
		var o order
		running := c.ended
		for waiting := true; waiting; {
			select {
			case o = <-orders:
				waiting = false
			case <-running:
				running, c.ended = nil, nil
				_ = encoder.Encode(c.message())
			case sig := <-signals:
				c.stop()
				endWith(sig.(syscall.Signal))
				return rustResponse{}, errSignal
			}
		}
		switch {
		case o.err != nil:
			c.stop()
			return rustResponse{}, o.err
		case o.Race:
			if signals == nil {
				signals = make(chan os.Signal, 1)
				signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
				defer signal.Stop(signals)
			}
			c.start()
		case o.Stop:
			c.stop()
			if err := encoder.Encode(raceMessage{Stopped: true}); err != nil {
				return rustResponse{}, err
			}
		default:
			c.published = o.Publish
			return o.rustResponse, nil
		}
	}
}

// start gives the compiler a process group, so that stop can end all of it.
func (c *raceChild) start() {
	runtime.LockOSThread() // The compiler ends with this thread.
	attr := dieWithParent()
	if attr == nil {
		attr = &syscall.SysProcAttr{}
	}
	attr.Setpgid = true
	c.stdout.Reset()
	c.stderr.Reset()
	c.cmd = &exec.Cmd{Path: c.exe, Args: c.args, Env: c.env, SysProcAttr: attr, Stdout: &c.stdout, Stderr: &c.stderr}
	ended := make(chan struct{})
	c.ended = ended
	if c.err = c.cmd.Start(); c.err != nil {
		close(ended)
		return
	}
	go func() {
		c.err = c.cmd.Wait()
		close(ended)
	}()
}

// stop returns once no process of a running compiler is left.
func (c *raceChild) stop() {
	if c.ended == nil {
		return
	}
	defer func() { c.ended = nil }()
	select {
	case <-c.ended:
		return
	default:
	}
	group := -c.cmd.Process.Pid
	_ = syscall.Kill(group, syscall.SIGTERM) // GCC deletes its temporary files.
	select {
	case <-c.ended:
	case <-time.After(2 * time.Second):
	}
	for range 1000 {
		if errors.Is(syscall.Kill(group, syscall.SIGKILL), syscall.ESRCH) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	<-c.ended
}

func (c *raceChild) message() raceMessage {
	m := raceMessage{Stdout: c.stdout.Bytes(), Stderr: c.stderr.Bytes()}
	var failed *exec.ExitError
	if errors.As(c.err, &failed) {
		status, ok := failed.Sys().(syscall.WaitStatus)
		m.Code, m.Signal = failed.ExitCode(), ok && status.Signaled()
	} else if c.err != nil {
		m.Code = 126
	}
	return m
}

// finish prints the accepted result and ends like the compiler.
func (c *raceChild) finish() int {
	_, outErr := os.Stdout.Write(c.stdout.Bytes())
	_, errErr := os.Stderr.Write(c.stderr.Bytes())
	if c.err != nil {
		return exitLike(c.err)
	}
	if outErr != nil || errErr != nil {
		return 1
	}
	return 0
}
