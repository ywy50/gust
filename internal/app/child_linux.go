package app

import (
	"context"
	"net"
	"os"
	"syscall"
)

// watchesExit says that peerExit can follow a process that Gust did not start.
const watchesExit = true

// dieWithParent ends a child if this process is killed.
func dieWithParent() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
}

// peerExit returns a function that waits until the process connected to c has
// ended or ctx is done. It waits for nothing if the process cannot be watched.
func peerExit(ctx context.Context, c net.Conn) func() {
	none := func() {}
	unix, ok := c.(*net.UnixConn)
	if !ok {
		return none
	}
	raw, err := unix.SyscallConn()
	if err != nil {
		return none
	}
	var peer *syscall.Ucred
	if raw.Control(func(fd uintptr) {
		peer, err = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}) != nil || err != nil {
		return none
	}
	const pidfdOpen = 434 // the same number on every Linux architecture
	fd, _, errno := syscall.Syscall(pidfdOpen, uintptr(peer.Pid), syscall.O_NONBLOCK, 0)
	if errno != 0 {
		return none
	}
	// A pidfd becomes readable when its process ends.
	f := os.NewFile(fd, "pidfd")
	return func() {
		defer f.Close()
		defer context.AfterFunc(ctx, func() { f.Close() })()
		if raw, err := f.SyscallConn(); err == nil {
			woken := false
			_ = raw.Read(func(uintptr) bool { defer func() { woken = true }(); return woken })
		}
	}
}
