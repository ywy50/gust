package rustcompile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gust/internal/store"
)

func TestInputLimit(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "app")
	sparse := func(name string, size int64) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(path, size); err != nil {
			t.Fatal(err)
		}
		return path
	}
	source, dep := sparse("src/lib.rs", 100), sparse("../target/deps/libdep.rlib", 1<<30)
	big := sparse("assets/video/big.bin", 9<<30)
	if err := checkInputs(dir, []string{source, dep}); err != nil {
		t.Fatal(err)
	}
	if err := checkInputs(dir, []string{sparse("assets/exact.bin", store.MaxBytes)}); err != nil {
		t.Errorf("inputs at the limit: %v", err)
	}
	for _, tc := range []struct {
		files []string
		want  string
	}{
		{[]string{source, dep, big}, "inputs of 10.0 GiB in 3 files exceed the limit of 8.0 GiB or 100000 files for one compilation, the largest folder is assets with 9.0 GiB"},
		{[]string{sparse("big.bin", 9<<30)}, "the largest folder is . with 9.0 GiB"},
		{[]string{sparse("a/1", 5<<30), sparse("b/c/2", 2<<30), sparse("b/d/3", 4<<30)}, "the largest folder is b with 6.0 GiB"},
		{[]string{source, sparse("../target/deps/libbig.rlib", 9<<30)}, "the largest folder is ../target/deps with 9.0 GiB"},
	} {
		if err := checkInputs(dir, tc.files); err == nil || !strings.HasSuffix(err.Error(), tc.want) {
			t.Errorf("%v, want %q", err, tc.want)
		}
	}
	// A size that is already known needs no file.
	if err := checkInputs(dir, []string{"/std/lib"}, map[string]store.File{"/std/lib": {Size: 9 << 30}}); err == nil {
		t.Error("ignored a known size")
	}
	many := inputSizes{dir: dir}
	for range store.MaxFiles + 1 {
		many.add(source, 0)
	}
	if err := many.check(); err == nil || !strings.Contains(err.Error(), "100001 files") {
		t.Errorf("too many files: %v", err)
	}
	if err := checkOutputs(dir, []string{"assets/video/big.bin"}); err == nil || err.Error() != "rustc's outputs of 9.0 GiB exceed the limit of 8.0 GiB" {
		t.Errorf("large output: %v", err)
	}
}
