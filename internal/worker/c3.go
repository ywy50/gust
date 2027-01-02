package worker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"gust/internal/c3compile"
	"gust/internal/store"
)

func C3Hello() Hello {
	return Hello{Protocol: Protocol, Compiler: "c3c", ToolID: c3compile.Compiler().Hash, Version: c3compile.Version}
}

// The release compiler has one fixed basename. No client installation path
// enters the handshake or the source manifest.
func (c *Conn) SubmitC3(s *store.Store, dir, exe string, p c3compile.Plan) (Outcome, error) {
	start, wire := time.Now(), c.outBytes()
	var tool Outcome
	reply, err := c.receiveAnswer(s, filepath.Dir(exe), []store.File{c3compile.Compiler()}, &tool)
	if err != nil {
		return Outcome{}, err
	}
	if reply.Error != "" || reply.Hit || reply.Failure != "" || len(reply.Result.Files) != 0 || len(reply.Result.Reply) != 0 || len(reply.ReplyHash) != 0 {
		return Outcome{}, errors.New("unexpected C3 compiler setup reply")
	}
	setup, sent := time.Since(start), c.outBytes()-wire
	out, err := c.submit(s, p.Action, dir, p.Files, p.Check)
	out.ToolSetup, out.ToolSent, out.ToolWireSent, out.Connect = setup, tool.Sent, sent, c.ConnectTime
	return out, err
}

func (c *Conn) serveC3(ctx context.Context, s *store.Store, h Hello) error {
	_, isolationErr := os.Stat("/usr/bin/bwrap")
	if reason := c3Rejection(h, isolationErr); reason != "" {
		return c.send(Ready{Error: reason})
	}
	if err := c.send(Ready{ToolID: h.ToolID, CPUs: compileSlots()}); err != nil {
		return err
	}
	c.enableDict = true
	if err := c.receiveInputs(ctx, s, []store.File{c3compile.Compiler()}); err != nil {
		return err
	}
	if err := c.send(answer{}); err != nil {
		return err
	}
	var a c3compile.Action
	if err := c.receiveAction(&a); err != nil {
		return err
	}
	p, err := a.Validate()
	if err != nil {
		return c.send(answer{Error: err.Error()})
	}
	return c.processNative(ctx, s, p.Key, p.Files, 1, "", nil, p.Check, func(d *time.Duration) (store.Result, error) { return p.Compile(ctx, s, d) })
}

func c3Rejection(h Hello, isolationErr error) string {
	if h.Version != c3compile.Version || h.ToolID != c3compile.Compiler().Hash {
		return "unsupported C3 compiler"
	}
	if isolationErr != nil {
		return "C3 requires Bubblewrap on the worker"
	}
	return ""
}
