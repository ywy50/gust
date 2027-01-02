package compiler

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Expand replaces response files by GCC's own rules. An unreadable file keeps
// its literal name.
func Expand(dir string, args []string) ([]string, error) {
	out := make([]string, 0, len(args))
	pending, budget := args, 2000
	for len(pending) != 0 {
		arg := pending[0]
		pending = pending[1:]
		name, ok := strings.CutPrefix(arg, "@")
		if !ok {
			out = append(out, arg)
			continue
		}
		if budget--; budget < 0 {
			return nil, errors.New("too many response files")
		}
		if !filepath.IsAbs(name) {
			name = filepath.Join(dir, name)
		}
		info, err := os.Stat(name)
		if err != nil {
			out = append(out, arg)
			continue
		}
		if !info.Mode().IsRegular() || info.Size() > 16<<20 {
			return nil, errors.New("unsupported response file")
		}
		data, err := os.ReadFile(name)
		if err != nil {
			out = append(out, arg)
			continue
		}
		pending = append(split(string(data)), pending...)
	}
	return out, nil
}

func split(text string) []string {
	var out []string
	var word strings.Builder
	var quote byte
	open := false
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch {
		case c == '\\' && i+1 < len(text):
			i++
			word.WriteByte(text[i])
			open = true
		case quote != 0 && c == quote:
			quote = 0
		case quote == 0 && (c == '\'' || c == '"'):
			quote, open = c, true
		case quote == 0 && strings.IndexByte(" \t\n\v\f\r", c) >= 0:
			if open {
				out = append(out, word.String())
				word.Reset()
				open = false
			}
		default:
			word.WriteByte(c)
			open = true
		}
	}
	if open {
		out = append(out, word.String())
	}
	return out
}
