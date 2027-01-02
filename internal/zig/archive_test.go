package zig

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// gnuArchive writes the layout that Zig produces for two objects. The index
// "//" stands for the two indexes of a Windows archive.
func gnuArchive(index string, prefix string) []byte {
	entry := func(name string, body []byte) []byte {
		out := fmt.Appendf(nil, "%-16s%-12d%-6d%-6d%-8s%-10d`\n", name, 0, 0, 0, "644", len(body))
		out = append(out, body...)
		if len(body)%2 != 0 {
			out = append(out, '\n')
		}
		return out
	}
	end, windows := "/\n", index == "//"
	if windows {
		end, index = "\x00", "/"
	}
	names := []byte(prefix + "one.o" + end)
	second := len(names)
	names = append(names, prefix+"second.o"+end...)
	if len(names)%2 != 0 {
		names = append(names, '\n')
	}
	width := 4
	if index == "/SYM64/" {
		width = 8
	}
	symbols := make([]byte, 3*width)
	symbols = append(symbols, "one\x00two\x00"...)
	table := entry("//", names)
	one, two := entry("/0", []byte("first object")), entry(fmt.Sprintf("/%d", second), []byte("odd"))
	at := 8
	if index != "" {
		at += 60 + len(symbols)
	}
	if windows {
		at += 60 + len(symbols)
	}
	little := bytes.Clone(symbols)
	for i, v := range []int{2, at + len(table), at + len(table) + len(one)} {
		if width == 8 {
			binary.BigEndian.PutUint64(symbols[8*i:], uint64(v))
		} else {
			binary.BigEndian.PutUint32(symbols[4*i:], uint32(v))
			binary.LittleEndian.PutUint32(little[4*i:], uint32(v))
		}
	}
	out := []byte("!<arch>\n")
	if index != "" {
		out = append(out, entry(index, symbols)...)
	}
	if windows {
		out = append(out, entry(index, little)...)
	}
	return append(append(append(out, table...), one...), two...)
}

func TestRenameMembers(t *testing.T) {
	for _, index := range []string{"", "/", "/SYM64/", "//"} {
		for _, from := range []string{"/gust/tmp/c-object-123/o/", "x/", "gust/tmp/c-object-12/o/"} {
			got, err := renameMembers(gnuArchive(index, from), from, ".zig-cache/o/")
			if want := gnuArchive(index, ".zig-cache/o/"); err != nil || !bytes.Equal(got, want) {
				t.Errorf("%q %q: %v\n%q\n%q", index, from, err, got, want)
			}
		}
	}
	good := string(gnuArchive("/", "x/"))
	for name, data := range map[string]string{
		"other magic":     "!<thin>\n" + good[8:],
		"short header":    good[:30],
		"header end":      strings.Replace(good, "`\n", "xx", 1),
		"size":            strings.Replace(good, "20        `", "no        `", 1),
		"long size":       strings.Replace(good, "20        `", "99999     `", 1),
		"no name table":   strings.Replace(good, "//      ", "/other  ", 1),
		"unfinished name": strings.Replace(good, "second.o/\n\n", "second.o/zz", 1),
		"unknown name":    strings.Replace(good, "/0      ", "/3      ", 1),
		"symbol count":    good[:68] + "\xff\xff\xff\xff" + good[72:],
		"empty":           "!<arch>\n",
	} {
		if data == good {
			t.Fatalf("ineffective case %s", name)
		}
		if _, err := renameMembers([]byte(data), "x/", "y/"); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	for _, index := range [][]byte{{1}, {0, 0, 0, 1, 0xff, 0xff, 0xff, 0xff}, {0, 0, 0, 9, 0, 0, 0, 0}} {
		if shiftOffsets(index, binary.BigEndian, 1) || shiftOffsets64(index[:len(index)/8*8], 1) {
			t.Error("accepted a damaged symbol index")
		}
	}
	for old, name := range map[string]string{"/SYM64/ ": "/SYM64/", "/       ": "/"} {
		data := strings.Replace(string(gnuArchive(name, "x/")), old, "/other/ ", 1)
		if _, err := renameMembers([]byte(data), "x/", "y/"); err == nil {
			t.Error("accepted an unknown index")
		}
	}
}

func TestPublicNames(t *testing.T) {
	dir := scratch(t)
	outside := filepath.Join(scratch(t), "c-object-7")
	for _, private := range []string{outside, filepath.Join(dir, "gust/tmp/c-object-7")} {
		p := Plan{Dir: dir, Cache: private, Foreign: &Foreign{projectCache: filepath.Join(dir, ".zig-cache")}}
		name := strings.TrimPrefix(private, dir+"/")
		out := filepath.Join(private, "o/digest")
		put(t, out, "lib.a", string(gnuArchive("/", name+"/o/digest/")))
		put(t, out, "ordinary", "text")
		if err := os.Mkdir(filepath.Join(out, "directory"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := p.publicNames(out); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(out, "lib.a"))
		if want := gnuArchive("/", ".zig-cache/o/digest/"); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%q %v", got, err)
		}
		for _, text := range []string{"program with " + name + "/o/digest/a.o", "/elsewhere/c-object-7/o"} {
			put(t, out, "program", text)
			if p.publicNames(out) == nil {
				t.Errorf("published %q", text)
			}
		}
		if p.publicNames(filepath.Join(dir, "missing")) == nil {
			t.Error("ignored missing output")
		}
		p.Cache = p.Foreign.projectCache
		if err := p.publicNames(filepath.Join(dir, "missing")); err != nil {
			t.Error(err)
		}
	}
}
