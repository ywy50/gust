package zig

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
			if !bytes.Contains(data, []byte(name+"/")) {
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

var errArchive = errors.New("unsupported static library format")

// renameMembers replaces the start of member names in a GNU archive, the
// kind that Zig writes for ELF targets. Long names are in a table ahead of
// the members, so its new size moves every offset in the symbol index.
func renameMembers(data []byte, from, to string) ([]byte, error) {
	const magic, header = "!<arch>\n", 60
	rest, ok := bytes.CutPrefix(data, []byte(magic))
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
	table := 0
	if len(members) > 0 && (members[0].name == "/" || members[0].name == "/SYM64/") {
		table = 1
	}
	if table >= len(members) || members[table].name != "//" {
		return nil, errArchive
	}
	var names []byte
	moved := map[string]string{}
	old := members[table].body
	for at := 0; at < len(old); {
		n := bytes.IndexByte(old[at:], '\n')
		if n < 0 {
			return nil, errArchive
		}
		if n == 0 { // padding
			at++
			continue
		}
		name := string(old[at : at+n])
		if tail, ok := strings.CutPrefix(name, from); ok {
			name = to + tail
		}
		moved[fmt.Sprintf("/%d", at)] = fmt.Sprintf("/%d", len(names))
		names = append(append(names, name...), '\n')
		at += n + 1
	}
	if len(names)%2 != 0 {
		names = append(names, '\n')
	}
	shift := len(names) - len(old)
	members[table].body = names
	copy(members[table].head[48:58], fmt.Sprintf("%-10d", len(names)))
	if table == 1 {
		width := 4
		if members[0].name == "/SYM64/" {
			width = 8
		}
		index := bytes.Clone(members[0].body)
		if !shiftOffsets(index, width, shift) {
			return nil, errArchive
		}
		members[0].body = index
	}
	out := make([]byte, 0, len(data)+max(shift, 0))
	out = append(out, magic...)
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

// shiftOffsets moves the member offsets of a symbol index, which starts
// with their number. The symbol names follow.
func shiftOffsets(index []byte, width, shift int) bool {
	get := func(b []byte) uint64 {
		if width == 8 {
			return binary.BigEndian.Uint64(b)
		}
		return uint64(binary.BigEndian.Uint32(b))
	}
	if len(index) < width {
		return false
	}
	count := get(index)
	index = index[width:]
	if count > uint64(len(index)/width) {
		return false
	}
	for range count {
		moved := get(index) + uint64(shift)
		if width == 8 {
			binary.BigEndian.PutUint64(index, moved)
		} else if moved > 1<<32-1 {
			return false
		} else {
			binary.BigEndian.PutUint32(index, uint32(moved))
		}
		index = index[width:]
	}
	return true
}
