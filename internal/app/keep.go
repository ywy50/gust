package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"gust/internal/kept"
	"gust/internal/store"
	"gust/internal/zig"
)

// keep compiles an edited step with a compiler that stays running. It returns
// nil if the ordinary path should do the work. Nothing here reaches the store
// or a worker.
func (b *build) keep(p zig.Plan, args []string) []byte {
	if b.keepIdle == 0 || p.Script {
		return nil
	}
	start := time.Now()
	unkept := func(reason string) []byte {
		b.report(event{Event: "unkept", Command: p.Args[0], Name: p.Name, Reason: reason})
		return nil
	}
	if reason := p.KeepReason(); reason != "" {
		return unkept(reason)
	}
	command, env := p.KeepCommand(b.tool)
	identity, err := json.Marshal([]any{b.id, b.dir, command, env})
	if err != nil {
		return unkept(err.Error())
	}
	r := kept.Request{Key: store.Sum(identity), Dir: b.dir, Args: command, Env: env, Idle: b.keepIdle, Since: b.began}
	// A clean build uses the cache and workers. Only an edit needs a compiler.
	built := filepath.Join(p.Cache, "gust", "built", r.Key)
	_, err = os.Stat(built)
	first := err != nil
	if first {
		if err := os.MkdirAll(filepath.Dir(built), 0755); err != nil {
			return unkept(err.Error())
		}
		if err := os.WriteFile(built, nil, 0644); err != nil {
			return unkept(err.Error())
		}
	}
	key := p.Key()
	if _, ok := b.store.Lookup(key); ok {
		return nil
	}
	if first {
		return unkept("first build of this step")
	}
	if r.Inputs, err = keptInputs(p, b.dir); err != nil {
		return unkept(err.Error())
	}
	var reply []byte
	work := func(ctx context.Context) (store.Result, error) {
		var reason string
		if reply, reason, err = b.updateKept(ctx, p, r, args); err == nil {
			b.local.Add(1)
			b.report(event{Event: "kept", Key: key, Command: p.Args[0], Name: p.Name, Reason: reason, Duration: time.Since(start).Milliseconds()})
		}
		return store.Result{}, err
	}
	if b.pool != nil {
		_, err = b.pool.Local(work)
	} else {
		_, err = work(b.ctx)
	}
	if err != nil {
		unkept(err.Error())
		if reply != nil {
			b.local.Add(1)
		}
	}
	return reply
}

func keptInputs(p zig.Plan, dir string) ([]kept.Input, error) {
	inputs := make([]kept.Input, len(p.Files))
	for i, f := range p.Files {
		info, err := os.Stat(filepath.Join(dir, f.Path))
		if err != nil {
			return nil, err
		}
		inputs[i] = kept.Input{Path: f.Path, Hash: f.Hash, Zig: strings.HasSuffix(f.Path, ".zig"), Stamp: store.StampOf(info)}
	}
	return inputs, nil
}

// updateKept can return a reply together with an error. The reply is then from
// an ordinary compiler.
func (b *build) updateKept(ctx context.Context, p zig.Plan, r kept.Request, args []string) ([]byte, string, error) {
	lease, err := kept.Ask(ctx, b.store.Dir, r)
	if err != nil {
		return nil, "", err
	}
	defer lease.Close()
	if lease.Log != "" {
		return nil, "", fmt.Errorf("the kept compiler wrote diagnostics: %.300s", lease.Log)
	}
	reason := fmt.Sprintf("updated, %d updates", lease.Updates)
	if lease.Started {
		reason = "started: " + lease.Reason
	}
	report, err := zig.Parse(lease.Reply, b.tool.Version)
	if errors.Is(err, zig.ErrCompile) {
		reply, err := b.ordinary(ctx, args)
		if errors.Is(err, zig.ErrCompile) {
			lease.Accept()
			return reply, reason + ", compile errors", nil
		}
		if err != nil {
			return nil, "", fmt.Errorf("the ordinary compiler failed: %w", err)
		}
		return reply, "", errors.New("only the kept compiler reported errors")
	}
	if err == nil {
		err = p.CheckInputs(report, b.dir, lease.Dir)
	}
	if err != nil {
		return nil, "", err
	}
	digest, err := copyKept(p, filepath.Join(lease.Dir, "o", report.Digest))
	if err != nil {
		return nil, "", err
	}
	if err := p.VerifySources(b.dir); err != nil {
		return nil, "", err
	}
	after, err := keptInputs(p, b.dir)
	if err != nil {
		return nil, "", err
	}
	for i := range after {
		if after[i].Stamp != r.Inputs[i].Stamp {
			return nil, "", fmt.Errorf("input changed during compilation: %q", after[i].Path)
		}
	}
	lease.Accept()
	return report.Renamed(lease.Reply, digest), reason, nil
}

// ordinary runs Zig's own command for its diagnostics.
func (b *build) ordinary(ctx context.Context, args []string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, b.tool.Exe, args...)
	cmd.Dir, cmd.Stdin = b.dir, bytes.NewReader(zig.UpdateExit[:])
	var out, log bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &log
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	if log.Len() != 0 {
		return nil, errors.New("it wrote to stderr")
	}
	_, err := zig.Parse(out.Bytes(), b.tool.Version)
	return out.Bytes(), err
}

// copyKept copies the program out of the compiler's directory, where the next
// update changes it in place. The new directory is named after the contents.
func copyKept(p zig.Plan, dir string) (digest [16]byte, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return digest, err
	}
	var files []store.File
	for _, e := range entries {
		files = append(files, store.File{Path: e.Name()})
	}
	program, err := p.Primary(files)
	if err != nil {
		return digest, err
	}
	in, err := os.Open(filepath.Join(dir, program.Path))
	if err != nil {
		return digest, err
	}
	defer in.Close()
	tmp, err := os.MkdirTemp(filepath.Join(p.Cache, "gust"), "kept-")
	if err != nil {
		return digest, err
	}
	defer os.RemoveAll(tmp)
	out, err := os.OpenFile(filepath.Join(tmp, program.Path), os.O_CREATE|os.O_EXCL|os.O_WRONLY, store.File{Exec: true}.Mode())
	if err != nil {
		return digest, err
	}
	h := sha256.New()
	fmt.Fprintf(h, "gust-kept-v1\x00%s\x00", program.Path)
	_, err = io.Copy(io.MultiWriter(out, h), in)
	if err = errors.Join(err, out.Close()); err != nil {
		return digest, err
	}
	copy(digest[:], h.Sum(nil))
	final := filepath.Join(p.Cache, "o", hex.EncodeToString(digest[:]))
	if err := os.MkdirAll(final, 0755); err != nil {
		return digest, err
	}
	return digest, os.Rename(out.Name(), filepath.Join(final, program.Path))
}
