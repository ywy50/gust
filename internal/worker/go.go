package worker

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"gust/internal/gocompile"
	"gust/internal/store"
)

func (c *Conn) SubmitGo(s *store.Store, t *gocompile.Tools, plan *gocompile.Plan) (Outcome, error) {
	if err := c.PrepareNative(s, t.Bundle.Key(), t.Bundle, t.Local); err != nil {
		return Outcome{}, err
	}
	setup, connect := c.setup, c.ConnectTime
	c.setup, c.ConnectTime = Outcome{}, 0
	// Local supplies upload sources only. The frame contains the portable action.
	out, err := c.submit(s, plan.Action, "/", plan.Local, plan.Action.CheckResult)
	out.ToolSetup, out.ToolSent, out.ToolWireSent, out.Connect = setup.ToolSetup, setup.ToolSent, setup.ToolWireSent, connect
	return out, err
}

func (c *Conn) serveGo(ctx context.Context, s *store.Store, h Hello) error {
	if _, err := os.Stat("/usr/bin/bwrap"); h.Version != gocompile.Version || err != nil {
		return c.send(Ready{Error: "Go workers require a compatible protocol and Bubblewrap"})
	}
	if err := c.send(Ready{ToolID: h.ToolID, CPUs: compileSlots()}); err != nil {
		return err
	}
	c.enableDict = true
	var tools gocompile.Bundle
	if err := c.recv(&tools); err != nil {
		return err
	}
	if !tools.Valid() || tools.Key() != h.ToolID {
		return c.send(answer{Error: "invalid Go tool manifest"})
	}
	staged, err := c.stageNativeToolchain(ctx, s, tools, "go-tools", h.ToolID)
	if err != nil {
		return c.send(answer{Error: err.Error()})
	}
	for _, f := range tools {
		got, err := store.Describe(filepath.Join(staged, f.Path), f.Path)
		if err != nil || got != f {
			return c.send(answer{Error: "staged Go tool changed"})
		}
	}
	if err := c.send(answer{}); err != nil {
		return err
	}
	for {
		var a gocompile.Action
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
