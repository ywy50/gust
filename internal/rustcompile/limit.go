package rustcompile

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gust/internal/store"
)

// inputSizes adds up what one compilation needs, before anything is hashed.
type inputSizes struct {
	dir     string // the package
	files   int
	total   int64
	folders map[string]int64 // below the package, its top folders only
}

func (s *inputSizes) add(path string, size int64) {
	folder, _ := filepath.Rel(s.dir, filepath.Dir(path))
	if below(path, s.dir) {
		folder, _, _ = strings.Cut(folder, "/")
	}
	if s.folders == nil {
		s.folders = map[string]int64{}
	}
	s.files++
	s.total += size
	s.folders[folder] += size
}

// check names the limit that the files exceed and the folder to look at.
func (s *inputSizes) check() error {
	if s.total <= store.MaxBytes && s.files <= store.MaxFiles {
		return nil
	}
	folder := ""
	for name, size := range s.folders {
		if folder == "" || size > s.folders[folder] || size == s.folders[folder] && name < folder {
			folder = name
		}
	}
	return fmt.Errorf("inputs of %s in %d files exceed the limit of %s or %d files for one compilation, the largest folder is %s with %s",
		gib(s.total), s.files, gib(store.MaxBytes), store.MaxFiles, folder, gib(s.folders[folder]))
}

func gib(n int64) string { return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30)) }

// checkInputs leaves a file it cannot inspect to the scan that hashes it.
func checkInputs(dir string, files []string, known ...map[string]store.File) error {
	s := inputSizes{dir: dir}
	for _, path := range files {
		size := int64(-1)
		for _, m := range known {
			if f, ok := m[path]; ok {
				size = f.Size
			}
		}
		if size < 0 {
			info, err := os.Lstat(path)
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			size = info.Size()
		}
		s.add(path, size)
	}
	return s.check()
}

// checkOutputs explains why rustc's files cannot be stored or sent.
func checkOutputs(dir string, names []string) error {
	var total int64
	for _, name := range names {
		if info, err := os.Lstat(filepath.Join(dir, name)); err == nil {
			total += info.Size()
		}
	}
	if total > store.MaxBytes {
		return fmt.Errorf("rustc's outputs of %s exceed the limit of %s", gib(total), gib(store.MaxBytes))
	}
	return nil
}
