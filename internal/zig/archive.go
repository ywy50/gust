package zig

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// publicNames undoes the one trace that a private compiler cache leaves. Zig
// names each object in a static library after its path in the cache.
func (p Plan) publicNames(dir string) error {
	private, public := p.Cache, p.Foreign.projectCache
	if private == public {
		return nil
	}
	names := []string{private}
	// Zig shortens both paths below the working directory.
	if rel, err := filepath.Rel(p.Dir, private); err == nil && filepath.IsLocal(rel) {
		names = append(names, rel)
	}
	if rel, err := filepath.Rel(p.Dir, public); err == nil && filepath.IsLocal(rel) {
		public = rel
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		path := filepath.Join(dir, e.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		changed := false
		for _, name := range names {
			if !bytes.HasPrefix(data, []byte(archiveMagic)) || !bytes.Contains(data, []byte(name+"/")) {
				continue
			}
			if data, err = renameMembers(data, name+"/", public+"/"); err != nil {
				return fmt.Errorf("%s: %w", e.Name(), err)
			}
			changed = true
		}
		// Anything left would publish this path, and change with every build.
		if bytes.Contains(data, []byte(filepath.Base(private)+"/")) {
			return fmt.Errorf("%s names Gust's private cache", e.Name())
		}
		if changed {
			info, err := e.Info()
			if err != nil {
				return err
			}
			if err := os.WriteFile(path, data, info.Mode().Perm()); err != nil {
				return err
			}
		}
	}
	return nil
}

const archiveMagic = "!<arch>\n"

var errArchive = errors.New("unsupported static library format")

// renameMembers replaces the start of member names in the archives that Zig
// writes for ELF and Windows targets. Long names are in a table ahead of the
// members, so its new size moves every offset in the symbol indexes. Mach-O
// archives hold bare file names and never get here.
func renameMembers(data []byte, from, to string) ([]byte, error) {
	const header = 60
	rest, ok := bytes.CutPrefix(data, []byte(archiveMagic))
	if !ok {
		return nil, errArchive
	}
	type member struct {
		name       string
		head, body []byte
	}
	var members []member
	for len(rest) > 0 {
		if len(rest) < header || string(rest[header-2:header]) != "`\n" {
			return nil, errArchive
		}
		size, err := strconv.Atoi(strings.TrimRight(string(rest[48:58]), " "))
		if err != nil || size < 0 || size+size%2 > len(rest)-header {
			return nil, errArchive
		}
		end := header + size + size%2
		members = append(members, member{strings.TrimRight(string(rest[:16]), " "), bytes.Clone(rest[:header]), rest[header:end]})
		rest = rest[end:]
	}
	table := slices.IndexFunc(members, func(m member) bool { return m.name == "//" })
	if table < 0 || table > 2 {
		return nil, errArchive
	}
	end := byte('\n')
	if table == 2 {
		end = 0 // Windows archives have a second index and C strings
	}
	var names []byte
	moved := map[string]string{}
	old := members[table].body
	for at := 0; at < len(old); {
		if at == len(old)-1 && old[at] == '\n' {
			break // padding
		}
		n := bytes.IndexByte(old[at:], end)
		if n < 0 {
			return nil, errArchive
		}
		name := string(old[at : at+n])
		if tail, ok := strings.CutPrefix(name, from); ok {
			name = to + tail
		}
		moved[fmt.Sprintf("/%d", at)] = fmt.Sprintf("/%d", len(names))
		names = append(append(names, name...), end)
		at += n + 1
	}
	if len(names)%2 != 0 {
		names = append(names, '\n')
	}
	shift := len(names) - len(old)
	members[table].body = names
	copy(members[table].head[48:58], fmt.Sprintf("%-10d", len(names)))
	for i := range table {
		index := bytes.Clone(members[i].body)
		switch {
		case i == 1 && members[i].name == "/":
			ok = shiftOffsets(index, binary.LittleEndian, shift)
		case i == 0 && members[i].name == "/":
			ok = shiftOffsets(index, binary.BigEndian, shift)
		case table == 1 && members[i].name == "/SYM64/":
			ok = shiftOffsets64(index, shift)
		default:
			ok = false
		}
		if !ok {
			return nil, errArchive
		}
		members[i].body = index
	}
	out := make([]byte, 0, len(data)+max(shift, 0))
	out = append(out, archiveMagic...)
	for i, m := range members {
		if i > table && strings.HasPrefix(m.name, "/") {
			name, ok := moved[m.name]
			if !ok {
				return nil, errArchive
			}
			copy(m.head[:16], fmt.Sprintf("%-16s", name))
		}
		out = append(append(out, m.head...), m.body...)
	}
	return out, nil
}

// shiftOffsets moves the member offsets of a symbol index. Every index
// starts with their number. Symbols follow.
func shiftOffsets(index []byte, order binary.ByteOrder, shift int) bool {
	if len(index) < 4 || uint64(order.Uint32(index)) > uint64(len(index)/4-1) {
		return false
	}
	for i := range order.Uint32(index) {
		at := index[4*(i+1):]
		moved := int64(order.Uint32(at)) + int64(shift)
		if moved < 0 || moved > math.MaxUint32 {
			return false
		}
		order.PutUint32(at, uint32(moved))
	}
	return true
}

// shiftOffsets64 does the same for archives beyond 4 GiB.
func shiftOffsets64(index []byte, shift int) bool {
	order := binary.BigEndian
	if len(index) < 8 || order.Uint64(index) > uint64(len(index)/8-1) {
		return false
	}
	for i := range order.Uint64(index) {
		at := index[8*(i+1):]
		order.PutUint64(at, order.Uint64(at)+uint64(shift))
	}
	return true
}
