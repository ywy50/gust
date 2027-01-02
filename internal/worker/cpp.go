package worker

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"gust/internal/cppcompile"
	"gust/internal/store"
)

// cppRequest names each input file in full once per connection. Later
// requests use its number, because most jobs share most of their headers.
type cppRequest struct {
	Action cppcompile.Action
	New    []store.File
	Refs   []int
}

func (c *Conn) packCPP(a cppcompile.Action) cppRequest {
	r := cppRequest{Action: a, Refs: make([]int, len(a.Files))}
	r.Action.Files = nil
	if c.sentFiles == nil {
		c.sentFiles = make(map[store.File]int)
	}
	for i, f := range a.Files {
		n, ok := c.sentFiles[f]
		if !ok {
			n = len(c.sentFiles)
			c.sentFiles[f] = n
			r.New = append(r.New, f)
		}
		r.Refs[i] = n
	}
	return r
}

func (c *Conn) unpackCPP(r cppRequest) (cppcompile.Action, error) {
	if len(r.Refs) > store.MaxFiles || len(c.knownFiles)+len(r.New) > 20*store.MaxFiles {
		return r.Action, errors.New("too many GCC inputs")
	}
	c.knownFiles = append(c.knownFiles, r.New...)
	r.Action.Files = make([]store.File, len(r.Refs))
	for i, n := range r.Refs {
		if n < 0 || n >= len(c.knownFiles) {
			return r.Action, errors.New("unknown GCC input number")
		}
		r.Action.Files[i] = c.knownFiles[n]
	}
	return r.Action, nil
}

func (c *Conn) serveCPP(ctx context.Context, s *store.Store, h Hello) error {
	if h.Version != cppcompile.Version {
		return c.send(Ready{Error: "unsupported GCC protocol version"})
	}
	if _, err := os.Stat("/usr/bin/bwrap"); err != nil {
		return c.send(Ready{Error: "worker GCC isolation requires Bubblewrap"})
	}
	if err := c.send(Ready{ToolID: h.ToolID, CPUs: compileSlots()}); err != nil {
		return err
	}
	c.enableDict = true
	var t cppcompile.Bundle
	if err := c.recv(&t); err != nil {
		return err
	}
	if t.Check() != nil || t.Key() != h.ToolID {
		return c.send(answer{Error: "invalid GCC toolchain manifest"})
	}
	staged, err := c.stageNativeToolchain(ctx, s, t.Files, "gcc-tools", h.ToolID)
	if err != nil {
		return c.send(answer{Error: err.Error()})
	}
	for _, f := range t.Files {
		got, err := store.Describe(filepath.Join(staged, f.Path), f.Path)
		if err != nil || got != f {
			return c.send(answer{Error: "staged C toolchain changed"})
		}
	}
	if err := c.send(answer{}); err != nil {
		return err
	}
	for {
		var request cppRequest
		if err := c.receiveAction(&request); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		action, err := c.unpackCPP(request)
		if err != nil {
			return err // The two sides no longer agree on the numbering.
		}
		p, err := action.Validate(t)
		if err != nil {
			if err := c.send(answer{Error: err.Error()}); err != nil {
				return err
			}
			continue
		}
		if err := c.processNative(ctx, s, action.Key(), action.Files, 1, failureCPPCPU, cppcompile.ErrCPU,
			func(r store.Result) error { _, err := p.CheckResult(r); return err },
			func(d *time.Duration) (store.Result, error) { return action.Compile(ctx, t, staged, s, d) }); err != nil {
			return err
		}
	}
}
