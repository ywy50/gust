package worker

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"gust/internal/rustcompile"
	"gust/internal/store"
)

func (c *Conn) PrepareRust(s *store.Store, id string, bundle rustcompile.Bundle, files []store.File) error {
	if c.nativeID == id {
		return nil
	}
	setup := bundle.Setup(files)
	return c.PrepareNative(s, id, setup, slices.Concat(bundle.Files, setup.Preload))
}

func (c *Conn) serveRust(ctx context.Context, s *store.Store, h Hello) error {
	if h.Version != rustcompile.Version {
		return c.send(Ready{Error: "unsupported Rust version"})
	}
	if _, err := os.Stat("/usr/bin/bwrap"); err != nil {
		return c.send(Ready{Error: "worker Rust isolation requires Bubblewrap"})
	}
	if err := c.send(Ready{ToolID: h.ToolID, CPUs: compileSlots()}); err != nil {
		return err
	}
	c.enableDict = true
	var bundle rustcompile.Setup
	if err := c.recv(&bundle); err != nil {
		return err
	}
	if err := bundle.Check(); err != nil || bundle.Key() != h.ToolID {
		return c.send(answer{Error: "invalid Rust toolchain manifest"})
	}
	staged, err := c.stageNativeToolchain(ctx, s, bundle.Files, "rust-tools", h.ToolID, bundle.Preload...)
	if err != nil {
		return c.send(answer{Error: err.Error()})
	}
	for _, f := range bundle.Files {
		got, err := store.Describe(filepath.Join(staged, f.Path), f.Path)
		if err != nil || got != f {
			return c.send(answer{Error: "staged Rust toolchain changed"})
		}
	}
	t := rustcompile.Tool{Bundle: bundle.Bundle, ID: h.ToolID, Root: bundle.Root(), Staged: staged}
	dir, err := os.MkdirTemp(filepath.Join(s.Dir, "tmp"), "rust-sysroot-")
	if err != nil {
		return c.send(answer{Error: err.Error()})
	}
	defer os.RemoveAll(dir)
	if err := t.StageSysroot(s, filepath.Join(dir, "root"), bundle.Preload); err != nil {
		return c.send(answer{Error: err.Error()})
	}
	if err := c.send(answer{}); err != nil {
		return err
	}
	_ = rustcompile.SweepStates(s, time.Now())
	for {
		var a rustRequest
		if err := c.receiveAction(&a); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if err := c.processRust(ctx, s, t, a.Action, a.State); err != nil {
			return err
		}
	}
}

func (c *Conn) processRust(ctx context.Context, s *store.Store, t rustcompile.Tool, a rustcompile.Action, state *RustState) error {
	p, err := a.Validate()
	if err != nil || a.CheckTool(t) != nil {
		return c.send(answer{Error: "invalid Rust compile request"})
	}
	if state != nil && p.Incremental() {
		return c.processRustState(ctx, s, t, a, p, *state)
	}
	return c.processNative(ctx, s, a.Key(), t.Inputs(a.Files), p.WorkerSlots(), failureRustCPU, rustcompile.ErrCPU,
		func(result store.Result) error { _, err := a.CheckResult(result); return err },
		func(duration *time.Duration) (store.Result, error) { return a.Compile(ctx, t, s, "", duration) })
}

func (c *Conn) processNative(ctx context.Context, s *store.Store, key string, inputs []store.File, weight int,
	cpuFailure string, cpuError error, check func(store.Result) error, compile func(*time.Duration) (store.Result, error)) error {
	result, hit := s.Lookup(key)
	var reply answer
	var snapshots map[string][]byte
	if hit {
		hit = check(result) == nil
		if hit {
			snapshots, hit = verifyOutputs(s, result.Files)
		}
	}
	if !hit {
		if err := c.receiveInputs(ctx, s, inputs); err != nil {
			return err
		}
		var err error
		queued := time.Now()
		result, err = withCompileSlots(ctx, s, weight, func() (store.Result, error) {
			start := time.Now()
			reply.Queue = start.Sub(queued)
			result, err := compile(&reply.Compile)
			reply.Stage = time.Since(start) - reply.Compile
			return result, err
		})
		if err != nil {
			if errors.Is(err, cpuError) {
				return c.send(answer{Error: err.Error(), Failure: cpuFailure})
			}
			return c.send(answer{Error: err.Error()})
		}
		if err := s.Save(key, result); err != nil {
			return c.send(answer{Error: err.Error()})
		}
	}
	reply.Result, reply.Hit = result, hit
	return c.sendResult(s, reply, snapshots)
}

// Stage each verified runtime once. All connections mount the published tree
// read-only. The per-tool lock also prevents simultaneous first uploads.
func (c *Conn) stageNativeToolchain(ctx context.Context, s *store.Store, files []store.File, namespace, key string, preload ...store.File) (string, error) {
	base := filepath.Join(s.Dir, namespace)
	if err := os.MkdirAll(base, 0700); err != nil {
		return "", err
	}
	dir := filepath.Join(base, key)
	lock, err := os.OpenFile(dir+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return "", err
	}
	defer lock.Close()
	for {
		err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			return "", err
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	if stamp, err := os.ReadFile(filepath.Join(dir, ".ready")); err == nil && string(stamp) == key {
		changed := "installed toolchain file changed"
		if namespace == "rust-tools" {
			changed = "installed Rust toolchain file changed"
		}
		for _, f := range files {
			info, err := os.Lstat(filepath.Join(dir, f.Path))
			if err != nil || !info.Mode().IsRegular() || info.Size() != f.Size {
				return "", errors.New(changed)
			}
		}
		// Only runtime publication requires the tool lock. The input protocol
		// coordinates missing sysroot files across streams by digest.
		_ = lock.Close()
		return dir, c.receiveInputs(ctx, s, preload)
	}
	if err := c.receiveInputs(ctx, s, slices.Concat(files, preload)); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(base, ".tool-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	root := filepath.Join(tmp, "root")
	if err := s.Stage(files, root); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(root, ".ready"), []byte(key), 0400); err != nil {
		return "", err
	}
	if err := os.Rename(root, dir); err != nil {
		return "", err
	}
	return dir, nil
}
