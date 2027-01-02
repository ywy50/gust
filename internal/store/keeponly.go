package store

import (
	"io/fs"
	"os"
	"path/filepath"
)

// KeepOnly removes every blob but the given ones. Use it only on a store with
// one user and no action records.
func (s *Store) KeepOnly(files []File) error {
	keep := make(map[string]bool, len(files))
	for _, f := range files {
		keep[f.Hash] = true
	}
	return filepath.WalkDir(filepath.Join(s.Dir, "blobs"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || keep[d.Name()] {
			return err
		}
		return os.Remove(path)
	})
}
