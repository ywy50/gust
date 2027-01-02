package app

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// "gust cargo run" may start a program that runs "gust cargo build".
func TestNestedCargoDropsOuterWrapper(t *testing.T) {
	for _, tc := range []struct{ wrapper, want string }{
		{"/cache/shims/x/gust-rustc", ""},
		{"/tmp/gust-rust-1/" + rustLauncher, ""},
		{"/usr/bin/other", "/usr/bin/other"},
	} {
		dir := t.TempDir()
		out := filepath.Join(dir, "out")
		if err := os.WriteFile(filepath.Join(dir, "cargo"), []byte("#!/bin/sh\nprintf %s \"${RUSTC_WRAPPER-}\" > \"$OUT\"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir)
		t.Setenv("OUT", out)
		t.Setenv("GUST_WORKERS", "off")
		t.Setenv("RUSTC_WRAPPER", tc.wrapper)
		t.Setenv(rustSocket, "/nowhere")
		if code := runCargo(t.Context(), options{}, []string{"build"}); code != 0 {
			t.Fatalf("exit %d", code)
		}
		if got, err := os.ReadFile(out); err != nil || string(got) != tc.want {
			t.Errorf("inner Cargo got wrapper %q, %v, want %q", got, err, tc.want)
		}
	}
}

// Ninja deletes a dependency file as soon as the compiler process ends.
func TestLocalCompileWaitsUntilStored(t *testing.T) {
	pair, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	client, coordinator := os.NewFile(uintptr(pair[0]), "client"), os.NewFile(uintptr(pair[1]), "coordinator")
	defer client.Close()
	var stored atomic.Bool
	go func() {
		defer coordinator.Close()
		var reply compilerReply
		if json.NewDecoder(coordinator).Decode(&reply) != nil {
			return
		}
		_, _ = io.Copy(io.Discard, coordinator)
		time.Sleep(50 * time.Millisecond)
		stored.Store(true)
	}()
	if code := recordRust(client, "/bin/true", []string{"true"}, nil); code != 0 || !stored.Load() {
		t.Errorf("exit %d, stored %v", code, stored.Load())
	}
}
