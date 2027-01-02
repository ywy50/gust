package shim

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// A JSON request of exactly 256 bytes used to leave its 257th byte (the
// newline) in the socket. Linux could reset a valid response at close.
func TestFrameBoundaries(t *testing.T) {
	for _, n := range []int{255, 256, 257, 511, 512, 513, 4095, 4096, 4097, 65536} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			dir := "/project with spaces"
			args := []string{"build-obj", "", strings.Repeat("x", n-len(dir)-23), "--listen=-"}
			var buf bytes.Buffer
			if err := WriteRequest(&buf, dir, args); err != nil {
				t.Fatal(err)
			}
			got, argv, err := ReadRequest(&buf)
			if err != nil || got != dir || !slices.Equal(argv, args) || buf.Len() != 0 {
				t.Fatal("partial or changed request", err)
			}
			reply := bytes.Repeat([]byte{0xff}, n)
			a, b := net.Pipe()
			defer a.Close()
			defer b.Close()
			_ = a.SetDeadline(time.Now().Add(time.Second))
			_ = b.SetDeadline(time.Now().Add(time.Second))
			errs := make(chan error, 1)
			go func() { errs <- Reply(a, reply) }()
			data, err := ReadReply(b)
			if err != nil || !bytes.Equal(data, reply) {
				t.Fatal("reply", err)
			}
			if _, err := b.Write([]byte{Ack}); err != nil {
				t.Fatal(err)
			}
			if err := <-errs; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRejectPartialMessages(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteRequest(&buf, "/tmp", []string{"test", "unit.zig"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < buf.Len(); i++ {
		if _, _, err := ReadRequest(bytes.NewReader(buf.Bytes()[:i])); err == nil {
			t.Fatalf("accepted %d bytes", i)
		}
	}
	if _, err := ReadReply(bytes.NewReader(binary.LittleEndian.AppendUint32(nil, MaxReply+1))); err == nil {
		t.Fatal("accepted huge message")
	}
	if _, _, err := ReadRequest(bytes.NewReader(binary.LittleEndian.AppendUint32(nil, MaxRequest+1))); err == nil {
		t.Fatal("accepted huge request")
	}
	frame := func(payload string) []byte {
		return append(binary.LittleEndian.AppendUint32(nil, uint32(len(payload))), payload...)
	}
	for _, payload := range []string{"", "/tmp", "\x00zig", "/tmp\x00"} {
		if _, _, err := ReadRequest(bytes.NewReader(frame(payload))); err == nil {
			t.Fatalf("accepted invalid request %q", payload)
		}
	}
	reply := append(binary.LittleEndian.AppendUint32(nil, 4), "abcd"...)
	for i := 0; i < len(reply); i++ {
		if _, err := ReadReply(bytes.NewReader(reply[:i])); err == nil {
			t.Fatalf("accepted %d-byte reply", i)
		}
	}
	var bad bytes.Buffer
	bad.WriteByte(0)
	if err := Reply(&bad, []byte("no")); err == nil {
		t.Fatal("accepted wrong acknowledgment")
	}
}

// The real launcher must never execute the fallback compiler in this test.
// The deliberately nonexistent fallback path makes any retry observable.
func TestZigShim(t *testing.T) {
	exe := os.Getenv("GUST_TEST_SHIM")
	if exe == "" {
		t.Skip("set GUST_TEST_SHIM to the Zig shim under test")
	}
	exe, err := filepath.Abs(exe)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	socket, err := os.MkdirTemp("", "gust-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(socket)
	addr := filepath.Join(socket, "s")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: addr, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	for _, n := range []int{255, 256, 257, 512, 513, 4096, 65536} {
		want := bytes.Repeat([]byte{byte(n)}, 13984)
		args := []string{"build-obj", strings.Repeat("a", n), "--listen=-"}
		if n == 513 {
			args = []string{"translate-c", "input.h", "--listen=-"}
		}
		if n == 4096 {
			args = []string{"build-exe", "@.zig-cache/args/long"}
		}
		c := exec.CommandContext(t.Context(), exe, args...)
		c.Env = append(os.Environ(), "GUST_INTERNAL_SOCKET="+addr, "GUST_INTERNAL_ZIG="+filepath.Join(dir, "missing"))
		c.Dir = dir
		c.Stdin = bytes.NewReader(append([]byte{1}, make([]byte, 15)...))
		c.Stderr = os.Stderr
		var out bytes.Buffer
		c.Stdout = &out
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		_ = ln.SetDeadline(time.Now().Add(3 * time.Second))
		peer, err := ln.Accept()
		if err != nil {
			t.Fatal(err)
		}
		_ = peer.SetDeadline(time.Now().Add(3 * time.Second))
		gotDir, got, err := ReadRequest(peer)
		if err != nil || gotDir != dir || !slices.Equal(got, args) {
			t.Fatal("wrong request", gotDir, err)
		}
		if err := Reply(peer, want); err != nil {
			t.Fatal("missing acknowledgment", err)
		}
		_ = peer.Close()
		if err := c.Wait(); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(out.Bytes(), want) {
			t.Fatal(io.ErrUnexpectedEOF)
		}
	}
}
