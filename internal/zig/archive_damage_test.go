package zig

import (
	"bytes"
	"testing"
)

// Damaged archives must be refused or rewritten, never read out of bounds.
func TestDamagedArchives(t *testing.T) {
	for _, index := range []string{"", "/", "/SYM64/", "//"} {
		good := gnuArchive(index, "x/")
		for n := range good {
			_, _ = renameMembers(good[:n], "x/", "longer/")
			_, _ = renameMembers(append(bytes.Clone(good[:n]), good[n+1:]...), "x/", "longer/")
			for _, b := range []byte{0, 1, '\n', '/', '9', 0xff} {
				bad := bytes.Clone(good)
				bad[n] = b
				_, _ = renameMembers(bad, "x/", "longer/")
			}
		}
	}
}
