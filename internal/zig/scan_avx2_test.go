//go:build goexperiment.simd && amd64

package zig

import (
	"bytes"
	"testing"
)

func TestSkipPlainWithoutAVX2(t *testing.T) {
	if !hasAVX2 {
		t.Skip("processor already uses the table path")
	}
	hasAVX2 = false
	t.Cleanup(func() { hasAVX2 = true })

	for size := range 130 {
		for _, c := range []byte("/\\\"'@") {
			for at := range size + 1 {
				// The bytes after the slice contain a token. Reading them
				// would produce a wrong offset.
				data := append(bytes.Repeat([]byte{'x'}, size), "@@@@"...)[:size]
				if at < size {
					data[at] = c
				}
				if got := skipPlain(data); got != at || skipTable(data) != at {
					t.Fatalf("size %d, token %q at %d, got %d", size, c, at, got)
				}
			}
		}
	}
}
