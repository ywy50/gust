//go:build !linux

package kept

import (
	"context"
	"errors"
)

var errLinux = errors.New("kept compilers need Linux")

// Lease, Held and Keeper never hold a compiler here. Zig updates programs in
// place on Linux only.
type Lease struct{ Update }

func (*Lease) Accept() {}
func (*Lease) Close()  {}

type Held = Lease

type Keeper struct{}

func New(string) *Keeper                                      { return &Keeper{} }
func (*Keeper) Lease(context.Context, Request) (*Held, error) { return nil, errLinux }
func (*Keeper) Stop()                                         {}
func (*Keeper) List() []Compiler                              { return nil }

func Ask(context.Context, string, Request) (*Lease, error) { return nil, errLinux }
func Keep(string) error                                    { return errLinux }
func List(string) ([]Compiler, error)                      { return nil, nil }
func Stop(string) (int, error)                             { return 0, nil }
