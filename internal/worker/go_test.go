package worker

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gust/internal/gocompile"
	"gust/internal/store"
)

type goFrameLimit int

func (n *goFrameLimit) Write(p []byte) (int, error) {
	if *n == 0 {
		return 0, io.ErrClosedPipe
	}
	*n--
	return len(p), nil
}

func TestGoWire(t *testing.T) {
	tools := gocompile.Bundle{artifact("compile", "static"), artifact("asm", "static")}
	for i := range tools {
		tools[i].Exec = true
	}
	h := Hello{Protocol: Protocol, Compiler: "go", Version: gocompile.Version, ToolID: tools.Key()}
	bad := h
	bad.Version = "unsupported"
	s := testStore(t)
	serve := func(req []byte, w io.Writer, want error) {
		t.Helper()
		if err := Serve(t.Context(), s, bytes.NewReader(req), w); !errors.Is(err, want) {
			t.Fatalf("serve: %v want %v", err, want)
		}
	}
	var reply bytes.Buffer
	serve(packet(t, bad), &reply, nil)
	var ready Ready
	if err := NewConn(&reply, nil).recv(&ready); err != nil || ready.Error == "" {
		t.Fatalf("invalid version accepted: %+v %v", ready, err)
	}
	broken := NewConn(bytes.NewReader(nil), io.Discard)
	if _, err := broken.SubmitGo(s, &gocompile.Tools{Bundle: tools}, nil); err == nil {
		t.Fatal("missing tool handshake")
	}
	if _, err := os.Stat("/usr/bin/bwrap"); err != nil {
		t.Skip("Bubblewrap not installed")
	}
	hello := packet(t, h)
	limit := goFrameLimit(0)
	serve(hello, &limit, io.ErrClosedPipe)
	serve(hello, io.Discard, io.EOF)
	reject := func(payload []byte, reason string) {
		t.Helper()
		var out bytes.Buffer
		serve(payload, &out, nil)
		c := NewConn(&out, nil)
		if err := c.recv(&ready); err != nil || ready.Error != "" {
			t.Fatalf("ready: %v", err)
		}
		var final answer
		if reason == "EOF" {
			var request answer
			if err := c.recv(&request); err != nil || len(request.Need) != 1 {
				t.Fatalf("missing tool request: %+v %v", request, err)
			}
		}
		if err := c.recv(&final); err != nil || !strings.Contains(final.Error, reason) {
			t.Fatalf("got %+v %v want %s", final, err, reason)
		}
	}
	reject(append(hello, packet(t, tools[:1])...), "manifest")
	setup := append(hello, packet(t, tools)...)
	reject(setup, "EOF")
	if err := s.Put(tools[0], strings.NewReader("static")); err != nil {
		t.Fatal(err)
	}
	limit = 1
	serve(setup, &limit, io.ErrClosedPipe)
	serve(setup, io.Discard, nil)
	serve(append(setup, 0), io.Discard, io.ErrUnexpectedEOF)
	serve(append(setup, request(t, gocompile.Action{}, extras{}, nil)...), io.Discard, nil)
	src := artifact("src/test.go", "package demo")
	action := gocompile.Action{ToolID: tools.Key(), Tool: "compile", GoVersion: "go1.27.5", AMD64: "v1", Package: "demo", Trim: "demo", Files: []store.File{src}}
	serve(append(setup, request(t, action, extras{}, nil)...), io.Discard, io.ErrUnexpectedEOF)
	if err := s.Put(src, strings.NewReader("package demo")); err != nil {
		t.Fatal(err)
	}
	serve(append(setup, request(t, action, extras{}, nil)...), io.Discard, nil)
	client := NewConn(bytes.NewReader(packet(t, answer{Error: "declined"})), io.Discard)
	client.nativeID = tools.Key()
	if _, err := client.SubmitGo(s, &gocompile.Tools{Bundle: tools}, &gocompile.Plan{Action: action, Local: action.Files}); !errors.Is(err, ErrAction) {
		t.Fatal(err)
	}
	path := filepath.Join(s.Dir, "go-tools", h.ToolID, "compile")
	if err := os.WriteFile(path, []byte("change"), 0700); err != nil {
		t.Fatal(err)
	}
	reject(setup, "staged Go tool changed")
}
