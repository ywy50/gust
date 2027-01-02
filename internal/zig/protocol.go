// Package zig implements the parts of Zig's build runner protocol used by Gust.
package zig

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
)

// A non-watching build sends two little-endian, empty messages, update and exit.
// The runner does not close its input until it sees the reply.
var UpdateExit = [16]byte{1}

const (
	versionTag = 0
	errorsTag  = 1
	digestTag  = 2
	inputsTag  = 6
)

// ErrCompile means that the sources do not compile.
var ErrCompile = errors.New("Zig reported errors")

type Report struct {
	Digest     string
	Inputs     []string
	Hit        bool
	flagOffset int
}

// Parse accepts only complete, successful, one-shot compiler conversations.
// A zero process exit status can still carry an error bundle.
func Parse(data []byte, version string) (Report, error) {
	return parse(data, version, false)
}

// A successful Zig 0.17.1 translation ends at the digest. Only local
// translation plans may use this ending. Worker replies always use Parse.
func parse(data []byte, version string, translation bool) (Report, error) {
	var r Report
	fail := func(s string) (Report, error) { return Report{}, errors.New(s) }
	seenVersion := false
	for pos := 0; pos < len(data); {
		if len(data)-pos < 8 {
			return fail("short Zig message header")
		}
		tag := binary.LittleEndian.Uint32(data[pos:])
		n := int(binary.LittleEndian.Uint32(data[pos+4:]))
		pos += 8
		if n < 0 || n > len(data)-pos {
			return fail("short Zig message body")
		}
		body := data[pos : pos+n]
		switch tag {
		case versionTag:
			if seenVersion || pos != 8 || string(body) != version {
				return fail("unexpected Zig version")
			}
			seenVersion = true
		case digestTag:
			if n != 17 || r.Digest != "" || body[0] > 1 {
				return fail("invalid Zig output digest")
			}
			r.Digest = hex.EncodeToString(body[1:])
			r.flagOffset = pos
			r.Hit = body[0] == 1
			if translation {
				if !seenVersion || len(r.Inputs) == 0 || pos+n != len(data) {
					return fail("incomplete Zig translation")
				}
				return r, nil
			}
		case inputsTag:
			for path := range bytes.SplitSeq(body, []byte{0}) {
				if len(path) < 2 || path[0] < 1 || path[0] > 5 {
					return fail("invalid compiler input")
				}
				r.Inputs = append(r.Inputs, string(path))
			}
		case errorsTag:
			if !bytes.Equal(body, make([]byte, 8)) {
				return Report{}, ErrCompile
			}
			if !seenVersion || r.Digest == "" || pos+n != len(data) {
				return fail("incomplete Zig compilation")
			}
			return r, nil
		case 13: // Zig 0.17 compile config
			if n != 1 {
				return fail("invalid Zig compile config")
			}
		default:
			return fail(fmt.Sprintf("unsupported Zig message %d", tag))
		}
		pos += n
	}
	return fail("missing final Zig error bundle")
}

// Cached copies the complete reply and updates the bit that drives --summary.
func (r Report) Cached(data []byte) []byte {
	copy := bytes.Clone(data)
	copy[r.flagOffset] |= 1
	return copy
}
