package zig

import (
	"bytes"
	"encoding/binary"
	"slices"
	"strings"
	"testing"
)

func msg(tag uint32, p []byte) []byte {
	b := binary.LittleEndian.AppendUint32(nil, tag)
	b = binary.LittleEndian.AppendUint32(b, uint32(len(p)))
	return append(b, p...)
}

func TestProtocol(t *testing.T) {
	data := bytes.Join([][]byte{
		msg(0, []byte("0.17.1")), msg(13, []byte{1}),
		msg(6, []byte("\x05src/main.zig\x00\x02std/std.zig")),
		msg(2, append([]byte{0}, bytes.Repeat([]byte{0xab}, 16)...)),
		msg(1, make([]byte, 8)),
	}, nil)
	r, err := Parse(data, "0.17.1")
	wantInputs := []string{"\x05src/main.zig", "\x02std/std.zig"}
	if err != nil || r.Digest != strings.Repeat("ab", 16) || r.Hit || !slices.Equal(r.Inputs, wantInputs) {
		t.Fatalf("%+v %v", r, err)
	}
	hit, err := Parse(r.Cached(data), "0.17.1")
	if err != nil || !hit.Hit || data[r.flagOffset] != 0 || !slices.Equal(hit.Inputs, wantInputs) {
		t.Fatal("invalid replay")
	}
	for i := range len(data) {
		if _, err := Parse(data[:i], "0.17.1"); err == nil {
			t.Fatalf("accepted %d bytes", i)
		}
	}
	if _, err := Parse(data, "0.17.0"); err == nil {
		t.Fatal("accepted another compiler")
	}
	data[len(data)-8] = 1
	if _, err := Parse(data, "0.17.1"); err == nil {
		t.Fatal("accepted a compiler error")
	}
}

func TestTranslationProtocol(t *testing.T) {
	version := msg(versionTag, []byte("0.17.1"))
	config := msg(13, []byte{2})
	inputs := msg(inputsTag, []byte("\x01local.h"))
	digest := msg(digestTag, make([]byte, 17))
	data := bytes.Join([][]byte{version, config, inputs, digest}, nil)
	r, err := parse(data, "0.17.1", true)
	if err != nil || r.Hit || r.Digest != strings.Repeat("0", 32) || !slices.Equal(r.Inputs, []string{"\x01local.h"}) {
		t.Fatal(r, err)
	}
	cached, err := parse(r.Cached(data), "0.17.1", true)
	if err != nil || !cached.Hit || !slices.Equal(cached.Inputs, []string{"\x01local.h"}) {
		t.Fatal(cached, err)
	}
	if _, err := Parse(data, "0.17.1"); err == nil {
		t.Fatal("ordinary compile accepted a translation reply")
	}
	for i := range len(data) {
		if _, err := parse(data[:i], "0.17.1", true); err == nil {
			t.Fatalf("accepted %d-byte reply", i)
		}
	}
	for _, invalid := range [][]byte{
		bytes.Join([][]byte{version, digest}, nil),
		bytes.Join([][]byte{inputs, digest}, nil),
		msg(inputsTag, []byte{6, 'x'}),
		msg(errorsTag, make([]byte, 8)),
		msg(13, nil),
		msg(255, nil),
		bytes.Join([][]byte{version, inputs, msg(errorsTag, []byte{1})}, nil),
		bytes.Join([][]byte{data, msg(errorsTag, make([]byte, 8))}, nil),
	} {
		if _, err := parse(invalid, "0.17.1", true); err == nil {
			t.Fatal("accepted invalid translation reply")
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add(msg(2, []byte{}))
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = Parse(data, "0.17.1")
		_, _ = parse(data, "0.17.1", true)
	})
}
