package cppcompile

import "gust/internal/compiler"

// Expand replaces response files by GCC's own rules. An unreadable file keeps
// its literal name.
func Expand(dir string, args []string) ([]string, error) {
	return compiler.Expand(dir, args)
}
