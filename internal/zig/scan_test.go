package zig

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// referenceImports is the original byte-by-byte scanner. Any faster version
// has to report the same files and errors.
func referenceImports(b []byte, visit func(dependency) error) error {
	for len(b) > 0 {
		switch {
		case bytes.HasPrefix(b, []byte("//")), bytes.HasPrefix(b, []byte(`\\`)):
			b = skipLine(b)
		case b[0] == '"' || b[0] == '\'':
			n := quotedLen(b)
			if n == 0 {
				return errors.New("unterminated literal")
			}
			b = b[n:]
		case bytes.HasPrefix(b, []byte("@cImport")):
			return errors.New("C import requires the local include environment")
		case bytes.HasPrefix(b, []byte("@import")), bytes.HasPrefix(b, []byte("@embedFile")):
			isImport := b[1] == 'i'
			n := len("@embedFile")
			if isImport {
				n = len("@import")
			}
			b = space(b[n:])
			if len(b) == 0 || b[0] != '(' {
				return errors.New("unrecognized import syntax")
			}
			b = space(b[1:])
			if len(b) == 0 || b[0] != '"' {
				return errors.New("computed import or embedded file")
			}
			n = quotedLen(b)
			if n == 0 {
				return errors.New("invalid file name")
			}
			token := b[:n]
			b = space(b[n:])
			joined := !isImport && bytes.HasPrefix(b, []byte("++"))
			var path string
			var err error
			if joined {
				path, b, err = joinedEmbed(token, b)
			} else {
				path, err = strconv.Unquote(string(token))
			}
			if err != nil {
				return err
			}
			if len(b) > 0 && b[0] == ',' {
				b = space(b[1:])
			}
			if len(b) == 0 || b[0] != ')' {
				return errors.New("computed import or embedded file")
			}
			b = b[1:]
			// Named modules are already declared as -M inputs on the command line.
			if isImport && !strings.HasSuffix(path, ".zig") && !strings.HasSuffix(path, ".zon") {
				continue
			}
			if err := visit(dependency{path: path, source: isImport && strings.HasSuffix(path, ".zig"), joined: joined}); err != nil {
				return err
			}
		default:
			b = b[1:]
		}
	}
	return nil
}

type scanner func([]byte, func(dependency) error) error

func scan(f scanner, data []byte) string {
	var out strings.Builder
	err := f(data, func(d dependency) error {
		fmt.Fprintf(&out, "%q %t %t\n", d.path, d.source, d.joined)
		return nil
	})
	fmt.Fprint(&out, err)
	return out.String()
}

func TestSkipAtEveryBoundary(t *testing.T) {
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
	// Every other byte value, including invalid UTF-8, is plain.
	for c := range 256 {
		data := bytes.Repeat([]byte{byte(c)}, 65)
		if want := skipTable(data); skipPlain(data) != want || (want == 0) != token[c] {
			t.Fatalf("byte %#x", c)
		}
	}
}

func TestSkipPlainAtUnalignedStarts(t *testing.T) {
	for off := 1; off < 32; off++ {
		for size := range 130 {
			for _, c := range []byte("/\\\"'@") {
				for at := range size + 1 {
					// The bytes after the slice contain a token. Reading them
					// would produce a wrong offset.
					raw := append(bytes.Repeat([]byte{'x'}, off+size), "@@@@"...)
					data := raw[off : off+size]
					if at < size {
						data[at] = c
					}
					if got := skipPlain(data); got != at || skipTable(data) != at {
						t.Fatalf("off %d size %d, token %q at %d, got %d", off, size, c, at, got)
					}
				}
			}
		}
	}
}

func TestSkipMixedTokens(t *testing.T) {
	tokens := []byte("/\\\"'@")
	for size := range 130 {
		for first := range size {
			for second := first + 1; second < size; second++ {
				for _, a := range tokens {
					for _, b := range tokens {
						// The bytes after the slice contain a token. Reading them
						// would produce a wrong offset.
						data := append(bytes.Repeat([]byte{'x'}, size), "@@@@"...)[:size]
						data[first] = a
						data[second] = b
						if got := skipPlain(data); got != first || skipTable(data) != first {
							t.Fatalf("size %d, tokens %q at %d and %q at %d, got %d", size, a, first, b, second, got)
						}
					}
				}
			}
		}
	}
}

func TestSkipPlainMatchesTable(t *testing.T) {
	tokens := []byte("/\\\"'@")
	// Two different tokens in one 32-byte window: the first match wins.
	for size := 32; size <= 96; size++ {
		for first := range 32 {
			for second := first + 1; second < 32; second++ {
				for _, a := range tokens {
					for _, b := range tokens {
						data := append(bytes.Repeat([]byte{'x'}, size), "@@@@"...)[:size]
						data[first], data[second] = a, b
						if got, want := skipPlain(data), skipTable(data); got != want {
							t.Fatalf("size %d, %q at %d and %q at %d, got %d want %d", size, a, first, b, second, got, want)
						}
					}
				}
			}
		}
	}
	r := rand.New(rand.NewPCG(2, 27))
	for i := range 10_000 {
		n := r.IntN(200)
		data := make([]byte, n)
		for j := range data {
			data[j] = byte(r.IntN(256))
		}
		padded := append(data, "@@@@"...)
		if got, want := skipPlain(padded[:n]), skipTable(padded[:n]); got != want {
			t.Fatalf("case %d %q, got %d want %d", i, padded[:n], got, want)
		}
	}
}

func TestScannerMatchesReference(t *testing.T) {
	pieces := []string{
		`@import("a.zig")`, `@import("std")`, `@embedFile("b.txt")`, `@import ( "c.zig" , )`, "@embedFile(// note\n\"d\")",
		`@embedFile("café " ++ "data.txt")`, `@embedFile("x" ++ expr)`, `@import("a" ++ ".zig")`,
		"@import(name)", "@cImport({})", "@intCast(x)", "@", "/", "//", "/// @import(\"no.zig\")\n", `\\\\ @import("no.zig")`, "\n",
		`"@import(\"no.zig\")"`, `'"'`, `'\\''`, `"`, "'", `\\`, "const value = 1;", strings.Repeat("plain text ", 9), "\xff\xfe", "日本語", "\x00", " ",
	}
	r := rand.New(rand.NewPCG(1, 27))
	for i := range 50_000 {
		var data []byte
		for range r.IntN(12) {
			data = append(data, pieces[r.IntN(len(pieces))]...)
		}
		if want, got := scan(referenceImports, data), scan(imports, data); got != want {
			t.Fatalf("case %d %q\nwant %s\ngot %s", i, data, want, got)
		}
	}
}

func FuzzScanner(f *testing.F) {
	f.Add([]byte(`const x = @import("x.zig"); // "`))
	f.Fuzz(func(t *testing.T, data []byte) {
		if want, got := scan(referenceImports, data), scan(imports, data); got != want {
			t.Fatalf("want %s\ngot %s", want, got)
		}
	})
}

// library returns every source in the standard library of the selected Zig.
func library(t testing.TB) [][]byte {
	t.Helper()
	name := os.Getenv("GUST_TEST_ZIG")
	if name == "" {
		t.Skip("set GUST_TEST_ZIG")
	}
	tool, err := environment(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	var files [][]byte
	err = filepath.WalkDir(filepath.Join(tool.Lib, "std"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(path, ".zig") {
			return err
		}
		data, err := os.ReadFile(path)
		files = append(files, data)
		return err
	})
	if err != nil || len(files) < 100 {
		t.Fatal("unexpected standard library", len(files), err)
	}
	return files
}

func TestScannerOnStandardLibrary(t *testing.T) {
	for _, data := range library(t) {
		if scan(referenceImports, data) != scan(imports, data) {
			t.Fatal("scanners disagree")
		}
	}
}

func BenchmarkScanner(b *testing.B) {
	files := library(b)
	var total int64
	for _, data := range files {
		total += int64(len(data))
	}
	for _, v := range []struct {
		name string
		scan scanner
	}{{"reference", referenceImports}, {"current", imports}} {
		b.Run(v.name, func(b *testing.B) {
			b.SetBytes(total)
			b.ReportAllocs()
			for b.Loop() {
				for _, data := range files {
					_ = v.scan(data, func(dependency) error { return nil })
				}
			}
		})
	}
}
