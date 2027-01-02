package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gust/internal/store"
	"gust/internal/zig"
)

// The observer receives only the exact keys and expected executable digests
// for this generated graph. Never enumerate, create, touch or repair entries.
func checkCopies(dir, line string) (string, error) {
	var batch [][2]string
	if json.Unmarshal([]byte(line), &batch) != nil || len(batch) < 1 || len(batch) > 128 {
		return "", fmt.Errorf("invalid inventory request")
	}
	for _, root := range []string{"actions", "blobs"} {
		st, err := os.Lstat(filepath.Join(dir, root))
		if err != nil || !st.IsDir() {
			return "", fmt.Errorf("worker store unavailable")
		}
	}
	s := &store.Store{Dir: dir}
	var out strings.Builder
	for _, q := range batch {
		if !store.ValidHash(q[0]) || !store.ValidHash(q[1]) {
			return "", fmt.Errorf("invalid key or digest")
		}
		state, err := copyStatus(s, q[0], q[1])
		if err != nil {
			return "", err
		}
		out.WriteByte(state)
	}
	return out.String(), nil
}

func copyStatus(s *store.Store, key, want string) (byte, error) {
	r, err := s.ReadAction(key)
	if errors.Is(err, os.ErrNotExist) {
		return '-', nil
	}
	if errors.Is(err, store.ErrContent) {
		return '!', nil
	}
	if err != nil {
		return 0, err
	}
	report, err := zig.Parse(r.Reply, "0.17.1")
	if err != nil || len(report.Inputs) == 0 {
		return '!', nil
	}
	match := false
	for _, f := range r.Files {
		path := s.Blob(f.Hash)
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			return '!', nil
		}
		if err != nil {
			return 0, err
		}
		if !info.Mode().IsRegular() || info.Size() != f.Size {
			return '!', nil
		}
		actual, err := store.Describe(path, f.Path)
		if err != nil {
			return 0, err
		}
		if actual.Hash != f.Hash || actual.Size != f.Size {
			return '!', nil
		}
		if f.Exec && f.Hash == want {
			match = true
		}
	}
	if !match {
		return '!', nil
	}
	return '+', nil
}
