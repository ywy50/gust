//go:build !linux

package kept

import (
	"context"
	"errors"
)

// Lease is never created here. Zig updates programs in place on Linux only.
type Lease struct{ Update }

func (*Lease) Accept() {}
func (*Lease) Close()  {}

func Ask(context.Context, string, Request) (*Lease, error) {
	return nil, errors.New("kept compilers need Linux")
}
func Keep(string) error               { return errors.New("kept compilers need Linux") }
func List(string) ([]Compiler, error) { return nil, nil }
func Stop(string) (int, error)        { return 0, nil }
