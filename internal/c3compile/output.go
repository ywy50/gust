package c3compile

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"gust/internal/store"
)

func (p Plan) validELF(path string) bool {
	in, err := os.Open(path)
	if err != nil {
		return false
	}
	defer in.Close()
	var b [20]byte
	_, err = io.ReadFull(in, b[:])
	kind := binary.LittleEndian.Uint16(b[16:])
	return err == nil && string(b[:7]) == "\x7fELF\x02\x01\x01" && binary.LittleEndian.Uint16(b[18:]) == 62 &&
		(!p.Executable && kind == 1 || p.Executable && (kind == 2 || kind == 3))
}

// C3 can exit successfully without writing anything if --emit-only did not match.
func (p Plan) Capture(s *store.Store, dir string, stdout []byte) (store.Result, error) {
	path := filepath.Join(dir, p.Output)
	st, err := stamp(path)
	if err != nil {
		return store.Result{}, fmt.Errorf("C3 produced no fresh ELF output: %w", err)
	}
	if st == p.previous || !p.validELF(path) {
		return store.Result{}, errors.New("C3 produced no fresh ELF output")
	}
	f, err := store.Describe(path, p.Output)
	if err != nil {
		return store.Result{}, fmt.Errorf("C3 output capture failed: %w", err)
	}
	result := store.Result{Files: []store.File{f}, Reply: stdout}
	if err := p.Check(result); err != nil {
		return store.Result{}, fmt.Errorf("C3 output capture failed: %w", err)
	}
	if err := s.Import(f, path); err != nil {
		return store.Result{}, fmt.Errorf("C3 output capture failed: %w", err)
	}
	return result, nil
}

func (p Plan) Restore(s *store.Store, dir string, r store.Result) error {
	before := p.previous
	if p.Check(r) != nil || p.destination(dir) != nil || before != p.previous || !p.validELF(s.Blob(r.Files[0].Hash)) {
		return unsupported
	}
	if p.Args[0] != "compile" {
		base := "obj/linux-x64"
		if p.Args[0] == "build" {
			base = "build/" + base
		}
		if err := os.MkdirAll(filepath.Join(dir, base), 0755); err != nil {
			return err
		}
	}
	return s.Install(r.Files[0], filepath.Join(dir, p.Output))
}
