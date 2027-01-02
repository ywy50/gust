//go:build goexperiment.simd && amd64

package zig

import "testing"

func TestSkipPlainWithoutAVX2(t *testing.T) {
	if !hasAVX2 {
		t.Skip("processor already uses the table path")
	}
	hasAVX2 = false
	t.Cleanup(func() { hasAVX2 = true })
	TestSkipAtEveryBoundary(t)
}
