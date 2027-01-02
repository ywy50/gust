//go:build !linux

package rustcompile

import (
	"context"
	"errors"
)

type openWatch struct{}

func watchOpens(map[string]string) (*openWatch, error) {
	return nil, errors.New("needs Linux")
}

func (*openWatch) close()         {}
func (*openWatch) result() string { return "" }
func (*openWatch) until(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithCancel(ctx)
}
