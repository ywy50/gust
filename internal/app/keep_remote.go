package app

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gust/internal/fleet"
	"gust/internal/store"
	"gust/internal/worker"
	"gust/internal/zig"
)

const (
	programsDir = "remote-programs"
	maxPrograms = 16
	// A worker whose answer was wrong has to start over.
	wrongAnswer = "!"
)

// updateRemote compiles an edit on the worker that still runs the compiler of
// this program, or else on another one, which then keeps its own.
func (b *build) updateRemote(p zig.Plan, key, built, note string, args []string) ([]byte, fleet.Done, string, error) {
	fail := func(err error) ([]byte, fleet.Done, string, error) { return nil, fleet.Done{}, "", err }
	name, fresh := strings.CutPrefix(note, wrongAnswer)
	client, err := clientID(b.store.Dir)
	if err != nil {
		return fail(err)
	}
	before, err := keptInputs(p, b.dir)
	if err != nil {
		return fail(err)
	}
	// The program is only the base of the next patch. It never enters the cache.
	programs, err := programStore(b.store.Dir, key)
	if err != nil {
		return fail(err)
	}
	state := worker.State{Key: store.Sum([]byte(client + "\x00" + key)), Idle: b.keepIdle, Age: time.Since(b.began), Fresh: fresh}
	done, err := b.pool.DoZigState(name, programs, p, state, func(host string, err error) {
		b.report(event{Event: "retry", Name: p.Name, Command: p.Args[0], Worker: host, Reason: err.Error()})
	})
	if errors.Is(err, zig.ErrCompile) {
		var reply []byte
		_, lerr := b.pool.Local(func(ctx context.Context) (store.Result, error) {
			var err error
			reply, err = b.ordinary(ctx, args)
			return store.Result{}, err
		})
		if errors.Is(lerr, zig.ErrCompile) {
			return reply, done, "compile errors", os.WriteFile(built, []byte(done.Worker), 0644)
		}
		return fail(errors.Join(errors.New("only the kept compiler reported errors"), os.WriteFile(built, []byte(wrongAnswer+done.Worker), 0644)))
	}
	if err != nil {
		return fail(err)
	}
	if err := os.WriteFile(built, []byte(done.Worker), 0644); err != nil {
		return fail(err)
	}
	report, err := zig.Parse(done.Result.Reply, b.tool.Version)
	if err != nil {
		return fail(err)
	}
	program, err := p.Primary(done.Result.Files)
	if err != nil {
		return fail(err)
	}
	digest, err := copyKept(p, programs.Blob(program.Hash), program.Path)
	if err != nil {
		return fail(err)
	}
	if err := unchanged(p, b.dir, before); err != nil {
		return fail(err)
	}
	if err := programs.KeepOnly(done.Result.Files); err != nil {
		return fail(err)
	}
	u := done.State
	reason := fmt.Sprintf("updated, %d updates, read %d bytes", u.Updates, u.Read)
	if u.Started {
		reason = fmt.Sprintf("started: %s, read %d bytes", u.Reason, u.Read)
		if name != "" && name != done.Worker {
			reason = fmt.Sprintf("started: %s could not take the edit, read %d bytes", name, u.Read)
		}
	}
	return report.Renamed(done.Result.Reply, digest), done, reason, nil
}

// clientID separates the compilers of clients that share a worker. It is
// random, so it tells the worker nothing.
func clientID(cache string) (string, error) {
	path := filepath.Join(cache, "client-id")
	for {
		data, err := os.ReadFile(path)
		if err == nil && len(data) > 0 {
			return string(data), nil
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		// A link never replaces the file of a build that was faster.
		tmp, err := os.CreateTemp(filepath.Join(cache, "tmp"), "client-")
		if err != nil {
			return "", err
		}
		_, err = tmp.WriteString(rand.Text())
		err = errors.Join(err, tmp.Close())
		if err == nil {
			if err = os.Link(tmp.Name(), path); errors.Is(err, fs.ErrExist) {
				err = nil
			}
		}
		if err = errors.Join(err, os.Remove(tmp.Name())); err != nil {
			return "", err
		}
	}
}

// programStore opens the store of one program and removes the oldest others.
func programStore(cache, key string) (*store.Store, error) {
	dir := filepath.Join(cache, programsDir)
	path := filepath.Join(dir, key)
	s, err := store.Open(path)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	if err := os.Chtimes(path, now, now); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) <= maxPrograms {
		return s, err
	}
	age := func(e fs.DirEntry) int64 {
		info, err := e.Info()
		if err != nil {
			return 0
		}
		return info.ModTime().UnixNano()
	}
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return cmp.Compare(age(b), age(a)) })
	for _, e := range entries[maxPrograms:] {
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func forgetPrograms() error {
	dir, err := store.UserDir()
	if err != nil {
		return err
	}
	return os.RemoveAll(filepath.Join(dir, programsDir))
}
