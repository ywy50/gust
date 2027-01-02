package worker

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"gust/internal/harecompile"
	"gust/internal/store"
)

func (c *Conn) SubmitHare(s *store.Store, t *harecompile.Tools, p *harecompile.Plan) (Outcome, error) {
	if err := c.PrepareNative(s, p.ToolID, t.Bundle, t.Upload); err != nil {
		return Outcome{}, err
	}
	setup, connect := c.setup, c.ConnectTime
	c.setup, c.ConnectTime = Outcome{}, 0
	out, err := c.submit(s, p.Action, "/", p.Upload, p.CheckResult)
	out.ToolSetup, out.ToolSent, out.ToolWireSent, out.Connect = setup.ToolSetup, setup.ToolSent, setup.ToolWireSent, connect
	return out, err
}

func (c *Conn) serveHare(ctx context.Context, s *store.Store, h Hello) error {
	if _, err := os.Stat("/usr/bin/bwrap"); err != nil || h.Version != harecompile.Version {
		return c.send(Ready{Error: "unsupported Hare protocol or missing Bubblewrap"})
	}
	if err := c.send(Ready{ToolID: h.ToolID, CPUs: compileSlots()}); err != nil {
		return err
	}
	c.enableDict = true
	var bundle harecompile.Bundle
	if err := c.recv(&bundle); err != nil {
		return err
	}
	if bundle.Check() != nil || bundle.Key() != h.ToolID {
		return c.send(answer{Error: "invalid Hare toolchain"})
	}
	staged, err := c.stageNativeToolchain(ctx, s, bundle.Files, "hare-tools", h.ToolID)
	if err != nil {
		return c.send(answer{Error: err.Error()})
	}
	for _, f := range bundle.Files {
		if actual, err := store.Describe(filepath.Join(staged, f.Path), f.Path); err != nil || actual != f {
			return c.send(answer{Error: "staged Hare toolchain changed"})
		}
	}
	if err := c.send(answer{}); err != nil {
		return err
	}
	for {
		var a harecompile.Action
		if err := c.receiveAction(&a); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if err := a.Validate(h.ToolID); err != nil {
			return c.send(answer{Error: err.Error()})
		}
		if err := c.processNative(ctx, s, a.Key(), a.Files, 1, "", nil, a.CheckResult,
			func(d *time.Duration) (store.Result, error) { return a.Compile(ctx, staged, s, d) }); err != nil {
			return err
		}
	}
}
