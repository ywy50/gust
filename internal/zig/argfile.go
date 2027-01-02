package zig

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// The shim sends at most this many bytes of arguments on the ordinary path too.
const maxArgumentFile = 4 << 20

// IsArgumentFile reports the form Zig's build system gives a long command:
// COMMAND @FILE, with --listen=- inside the file.
func IsArgumentFile(args []string) bool {
	return len(args) == 2 && IsCompile(args) && strings.HasPrefix(args[1], "@")
}

// ExpandArguments replaces an argument file with the arguments Zig wrote to it.
// Zig stores them as args/SHA-256 in the build's local cache. Any other file is
// an error, and the original arguments are returned for the trace.
func ExpandArguments(dir string, args []string) ([]string, error) {
	if !IsArgumentFile(args) {
		return args, nil
	}
	path := args[1][1:]
	if !filepath.IsAbs(path) {
		path = dir + "/" + path // Uncleaned, so Zig would open the same file.
	}
	// Opening a pipe without O_NONBLOCK would hang the build.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, syscall.ELOOP) {
		return args, errors.New("argument file is a symbolic link")
	}
	if err != nil {
		return args, fmt.Errorf("argument file: %w", err)
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return args, errors.New("argument file is not a regular file")
	}
	expanded, err := readArguments(f, filepath.Base(path))
	if err != nil {
		return args, err
	}
	i := slices.Index(expanded, "--cache-dir")
	if i < 0 || i+1 == len(expanded) || filepath.Dir(path) != filepath.Join(abs(dir, expanded[i+1]), "args") {
		return args, errors.New("argument file is outside the build's args directory")
	}
	return append([]string{args[0]}, expanded...), nil
}

// readArguments uses only the bytes it has hashed, so a file that changes
// before, during or after the read cannot supply other arguments.
func readArguments(r io.Reader, name string) ([]string, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxArgumentFile+1))
	if err != nil {
		return nil, fmt.Errorf("argument file: %w", err)
	}
	if len(data) > maxArgumentFile {
		return nil, errors.New("argument file is too large")
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != name {
		return nil, errors.New("argument file name does not match its contents")
	}
	return splitArguments(string(data))
}

// splitArguments accepts only the quoting Zig writes: every argument in double
// quotes, one space between them, and a backslash before each quote and
// backslash. Zig's reader drops single quotes and keeps both backslashes unless
// a quote follows, so arguments it would read differently are refused.
func splitArguments(text string) ([]string, error) {
	quoting := errors.New("argument file has quoting Zig does not write")
	var args []string
	for {
		var ok bool
		if text, ok = strings.CutPrefix(text, `"`); !ok {
			return nil, quoting
		}
		var arg strings.Builder
		for {
			i := strings.IndexAny(text, "\"\\'\x00")
			if i < 0 || text[i] == 0 {
				return nil, quoting
			}
			arg.WriteString(text[:i])
			if text = text[i:]; text[0] == '"' {
				break
			}
			rest := strings.TrimLeft(text, `\`)
			n := len(text) - len(rest)
			if n == 0 || !strings.HasPrefix(rest, `"`) {
				return nil, errors.New("argument file has a quote or backslash Zig reads differently")
			}
			arg.WriteString(text[:n/2])
			if text = rest; n%2 == 1 {
				arg.WriteByte('"')
				text = rest[1:]
			}
		}
		args = append(args, arg.String())
		if text = text[1:]; text == "" {
			return args, nil
		}
		if text, ok = strings.CutPrefix(text, " "); !ok {
			return nil, quoting
		}
	}
}
