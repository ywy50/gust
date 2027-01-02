package worker

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"gust/internal/harecompile"
	"gust/internal/store"
)

func TestHareUnsupported(t *testing.T) {
	var out bytes.Buffer
	h := Hello{Protocol: Protocol, Compiler: "hare", Version: "unknown", ToolID: store.Sum(nil)}
	if err := Serve(t.Context(), testStore(t), bytes.NewReader(packet(t, h)), &out); err != nil {
		t.Fatal(err)
	}
	var ready Ready
	if err := NewConn(&out, nil).recv(&ready); err != nil || ready.Error == "" {
		t.Fatal("accepted unknown version")
	}
}

type interruptedHareStream int

func (n *interruptedHareStream) Write(b []byte) (int, error) {
	if *n == 0 {
		return 0, io.ErrClosedPipe
	}
	*n--
	return len(b), nil
}

func TestHareProtocol(t *testing.T) {
	if _, err := os.Stat("/usr/bin/bwrap"); err != nil {
		t.Skip(err)
	}
	server := testStore(t)
	tool := &harecompile.Tools{}
	for _, name := range []string{"harec", "qbe", "libc.so.6", "ld-linux-x86-64.so.2"} {
		f := store.File{Path: name, Size: 1, Exec: true, Hash: store.Sum([]byte("x"))}
		tool.Files = append(tool.Files, f)
		if err := server.Put(f, strings.NewReader("x")); err != nil {
			t.Fatal(err)
		}
	}
	h := Hello{Protocol: Protocol, Compiler: "hare", Version: harecompile.Version, ToolID: tool.Key()}
	setup := packet(t, tool.Bundle)
	action := harecompile.Action{Stage: "qbe", ToolID: h.ToolID, Files: []store.File{artifact("input.ssa", "ssa")}}
	for i, tail := range [][]byte{nil, nil, {0}, request(t, action, extras{}, nil)} {
		stream := interruptedHareStream(i)
		if err := NewConn(bytes.NewReader(append(setup, tail...)), &stream).serveHare(t.Context(), server, h); err == nil {
			t.Fatalf("accepted interrupted stream %d", i)
		}
	}
	if _, err := pair(t, server, h).SubmitHare(testStore(t), &harecompile.Tools{}, &harecompile.Plan{Action: harecompile.Action{ToolID: h.ToolID}}); err == nil {
		t.Fatal("accepted wrong bundle")
	}
	dir := filepath.Join(server.Dir, "hare-tools", h.ToolID)
	c := pair(t, server, h)
	if err := c.PrepareNative(server, h.ToolID, tool.Bundle, nil); err != nil {
		t.Fatal(err)
	}
	for _, message := range []any{harecompile.Action{}, extras{}} {
		if err := c.send(message); err != nil {
			t.Fatal(err)
		}
	}
	var response answer
	if err := c.recv(&response); err != nil || response.Error == "" {
		t.Fatal("invalid action accepted")
	}
	for _, text := range []string{"z", "xx"} {
		if err := os.WriteFile(filepath.Join(dir, "harec"), []byte(text), 0700); err != nil {
			t.Fatal(err)
		}
		err := pair(t, server, h).PrepareNative(server, h.ToolID, tool.Bundle, nil)
		if err == nil || text == "z" && !strings.Contains(err.Error(), "staged Hare toolchain changed") {
			t.Fatal("corrupt tools accepted", err)
		}
	}
	if err := NewConn(bytes.NewReader(nil), io.Discard).serveHare(t.Context(), server, h); err == nil {
		t.Fatal("no tool manifest")
	}
}

func TestHareWorker(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("linux amd64 only")
	}
	if _, err := os.Stat("/usr/bin/bwrap"); err != nil {
		t.Skip(err)
	}
	paths := map[string]string{}
	for _, name := range []string{"harec", "qbe"} {
		path, err := exec.LookPath(name)
		if err != nil {
			t.Skip(err)
		}
		paths[name] = path
	}
	tool, err := harecompile.Inspect(t.Context(), paths)
	if err != nil {
		t.Fatal(err)
	}
	h := Hello{Protocol: Protocol, Compiler: "hare", Version: harecompile.Version, ToolID: tool.Key()}
	s, server := testStore(t), testStore(t)
	c := pair(t, server, h)
	dir := t.TempDir() + "/"
	args := []string{"-a", "x86_64", "-M", dir, "-o", dir + "x.ssa.tmp", "-t", dir + "x.ssa.td.tmp", dir + "x.ha"}
	if err := os.WriteFile(args[8], []byte("export fn main() void = void;"), 0600); err != nil {
		t.Fatal(err)
	}
	var expectedSSA string
	for _, stage := range []string{"harec", "qbe"} {
		p, err := harecompile.Prepare(s, tool.Key(), stage, args, nil, expectedSSA)
		if err != nil {
			t.Fatal(err)
		}
		outputs := []string{dir + "x.ssa.tmp", dir + "x.ssa.td.tmp"}
		if stage == "qbe" {
			outputs = []string{dir + "x.s.tmp"}
		}
		var first [][]byte
		for _, cached := range []bool{false, true} {
			r, err := c.SubmitHare(s, tool, p)
			if err != nil || r.Cached != cached {
				t.Fatalf("%s cached=%v, %v", stage, r.Cached, err)
			}
			if err := p.Install(s, r.Result); err != nil {
				t.Fatal(err)
			}
			got := make([][]byte, len(outputs))
			for i, path := range outputs {
				data, err := os.ReadFile(path)
				if err != nil || len(data) == 0 {
					t.Fatalf("%s output %s: %v", stage, path, err)
				}
				got[i] = data
			}
			if !cached {
				first = got
				continue
			}
			for i := range got {
				if !bytes.Equal(got[i], first[i]) {
					t.Fatalf("%s cache hit changed %s", stage, outputs[i])
				}
			}
		}
		if stage == "harec" {
			expectedSSA = p.SSA.Hash
			if err := os.Rename(args[5], dir+"x.ssa"); err != nil {
				t.Fatal(err)
			}
			args = []string{"-t", "amd64_sysv", "-o", dir + "x.s.tmp", dir + "x.ssa"}
		}
	}
}
