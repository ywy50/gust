package linker

import (
	"context"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

func TestIsolateDriverKillsDescendants(t *testing.T) {
	var size [4]uint16
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, os.Stdin.Fd(), syscall.TIOCGWINSZ, uintptr(unsafe.Pointer(&size))); errno == 0 {
		t.Skip("terminal stdin keeps the linker in the foreground group")
	}
	dir := t.TempDir()
	pidFile := dir + "/child.pid"
	ctx, cancel := context.WithCancel(t.Context())
	cmd := driverCommand(ctx, "/bin/sh", []string{"-c", "sleep 30 & echo $! > '" + pidFile + "'; wait"}, nil)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var pid int
	deadline := time.Now().Add(2 * time.Second)
	for {
		data, err := os.ReadFile(pidFile)
		if err == nil {
			pid, err = strconv.Atoi(strings.TrimSpace(string(data)))
			if err == nil && pid > 0 {
				break
			}
		}
		if time.Now().After(deadline) {
			cancel()
			_ = cmd.Wait()
			t.Fatal("linker descendant did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	cancel()
	_ = cmd.Wait()
	deadline = time.Now().Add(2 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatal("descendant survived linker cancellation")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
