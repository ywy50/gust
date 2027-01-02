package zig

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"gust/internal/store"
)

// CheckCLibrary runs before the worker opens its cache or asks for source bytes.
func (s *Sources) CheckCLibrary(t Tool, a Action) error {
	if a.CLibrary == "" {
		if isForeign(a.Args) {
			return errors.New("missing Zig C library identity")
		}
		return nil
	}
	if len(a.Args) == 0 || !IsCompile(a.Args) || !isForeign(a.Args) {
		return errors.New("invalid Zig C object request")
	}
	id, err := s.library(t)
	if err != nil {
		return err
	}
	if id != a.CLibrary {
		return errors.New("different Zig C library")
	}
	return nil
}

type cLookup struct {
	path  string
	found bool
}

// VerifySources checks the bytes and the search order on a client hit and
// again after compilation. Only the selected files cross the wire.
func (p Plan) VerifySources(dir string) error {
	if err := p.Action.VerifySources(dir); err != nil {
		return err
	}
	for _, lookup := range p.cLookups {
		st, err := os.Lstat(filepath.Join(dir, lookup.path))
		if found := err == nil && !st.IsDir(); found != lookup.found {
			return fmt.Errorf("include search changed during compilation: %q", lookup.path)
		}
	}
	return nil
}

// Read through the project root and reject replacements or writes between
// discovery and hashing. The extra byte distinguishes growth from EOF.
func readC(root *os.Root, name string, info fs.FileInfo) ([]byte, bool) {
	in, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, false
	}
	defer in.Close()
	size := info.Size()
	if size < 0 {
		return nil, false
	}
	buf := make([]byte, size+1)
	n, err := io.ReadFull(in, buf)
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		err = nil
	}
	text := buf[:n]
	after, statErr := in.Stat()
	return text, err == nil && statErr == nil && store.StampOf(info) == store.StampOf(after) && int64(len(text)) == size
}

// Parse and CheckInputs have verified the framing and every read. Zig 0.17
// reports C inputs with absolute paths even when passed relative names.
// Remove the staging prefix before caching or returning the compiler reply.
func relativeCInputs(reply []byte, dir string) ([]byte, error) {
	var out bytes.Buffer
	out.Grow(len(reply))
	for len(reply) > 0 {
		n := 8 + int(binary.LittleEndian.Uint32(reply[4:]))
		frame := reply[:n]
		reply = reply[n:]
		if binary.LittleEndian.Uint32(frame) != inputsTag {
			out.Write(frame)
			continue
		}
		start := out.Len()
		out.Write(frame[:8])
		for path := range bytes.SplitSeq(frame[8:], []byte{0}) {
			if out.Len() > start+8 {
				out.WriteByte(0)
			}
			if path[0] == 1 && filepath.IsAbs(string(path[1:])) {
				rel, err := filepath.Rel(dir, string(path[1:]))
				if err != nil || !safePath(rel) {
					return nil, errors.New("external C input")
				}
				out.WriteByte(1)
				out.WriteString(rel)
			} else {
				out.Write(path)
			}
		}
		binary.LittleEndian.PutUint32(out.Bytes()[start+4:], uint32(out.Len()-start-8))
	}
	return out.Bytes(), nil
}
