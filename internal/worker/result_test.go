package worker

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"gust/internal/store"
)

func TestCacheOnlyZig(t *testing.T) {
	client, remote := testStore(t), testStore(t)
	hello, log := fakeTool(t, remote)
	p := plan(t)
	p.ToolID = hello.ToolID
	key := p.Key()
	reader := pair(t, remote, ResultHello())
	miss := func() {
		t.Helper()
		if out, err := reader.FetchZig(client, key, p.Action); !errors.Is(err, ErrNoResult) || out.Sent != 0 || out.Cached {
			t.Fatalf("cache-only miss: %+v %v", out, err)
		}
	}
	miss()
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Fatal("cache read started the compiler")
	}
	compiled, err := pair(t, remote, hello).Submit(testStore(t), p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(p.Dir, "main.zig")); err != nil {
		t.Fatal(err)
	}
	got, err := reader.FetchZig(client, key, p.Action)
	if err != nil || !got.Cached || got.Sent != 0 || got.WireSent == 0 || got.WireReceived == 0 || !bytes.Equal(got.Result.Reply, compiled.Result.Reply) {
		t.Fatalf("cache-only hit: %+v %v", got, err)
	}
	file := compiled.Result.Files[0]
	if !validBlob(client, file) {
		t.Fatal("missing verified blob")
	}
	if err := os.WriteFile(remote.Blob(file.Hash), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	miss()
	if err := os.Remove(remote.Blob(file.Hash)); err != nil {
		t.Fatal(err)
	}
	miss()
	path := filepath.Join(remote.Dir, "actions", key[:2], key)
	if err := os.WriteFile(path, []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	miss()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.FetchZig(client, key, p.Action); err == nil || errors.Is(err, ErrNoResult) {
		t.Fatal("an I/O error invalidated a directory entry", err)
	}
	if calls, err := os.ReadFile(log); err != nil || string(calls) != "x" {
		t.Fatal("a cache-only request started Zig", string(calls), err)
	}
}

func TestCacheOnlyZigRejectsUpload(t *testing.T) {
	p := plan(t)
	for _, reply := range []answer{
		{Need: []string{p.Files[0].Hash}},
		{Failure: missingResult, Hit: true},
		{Failure: missingResult, Error: "incomplete"},
		{Result: store.Result{Files: []store.File{artifact("main.o", "object")}}},
	} {
		var wire bytes.Buffer
		c := NewConn(bytes.NewReader(packet(t, reply)), &wire)
		out, err := c.FetchZig(testStore(t), p.Key(), p.Action)
		if err == nil || errors.Is(err, ErrNoResult) || out.Sent != 0 || !bytes.Equal(wire.Bytes(), append(packet(t, struct{ Key string }{p.Key()}), packet(t, extras{})...)) {
			t.Fatalf("unexpected response or leaked input: %+v %v", out, err)
		}
	}
}
