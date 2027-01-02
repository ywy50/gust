//go:build goexperiment.simd && amd64

package zig

import "testing"

func TestSkipPlainTableFallback(t *testing.T) {
	old := hasAVX2
	hasAVX2 = false
	t.Cleanup(func() { hasAVX2 = old })
	TestSkipAtEveryBoundary(t)
	TestSkipPlainMatchesTable(t)
}
