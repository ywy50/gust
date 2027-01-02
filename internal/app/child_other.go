//go:build !linux

package app

import (
	"context"
	"net"
	"syscall"
)

const watchesExit = false

func dieWithParent() *syscall.SysProcAttr { return nil }

func peerExit(context.Context, net.Conn) func() { return func() {} }
