package zig

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"gust/internal/store"
)

// Zig 0.17.1 and 0.16.0 write argument files this way.
func quoteArguments(args []string) string {
	escape := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	out := make([]string, len(args))
	for i, arg := range args {
		out[i] = `"` + escape.Replace(arg) + `"`
	}
	return strings.Join(out, " ")
}

func putArguments(t *testing.T, dir, text string) string {
	t.Helper()
	path := filepath.Join(dir, "args", store.Sum([]byte(text)))
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestExpandArguments(t *testing.T) {
	dir := t.TempDir()
	// The last arguments cover a separator inside an argument, backslashes
	// before a quote and at the end, and characters special outside quotes.
	want := []string{"-Mroot=main.zig", "--cache-dir", ".zig-cache", "", `a" "b`, `a" `, `\\"`, `c:\`, "# no\n\tcomment", "é", "--listen=-"}
	text := quoteArguments(want)
	path := putArguments(t, filepath.Join(dir, ".zig-cache"), text)
	name := filepath.Base(path)
	for _, file := range []string{path, ".zig-cache/args/" + name} {
		got, err := ExpandArguments(dir, []string{"build-exe", "@" + file})
		if err != nil || got[0] != "build-exe" || !slices.Equal(got[1:], want) {
			t.Fatalf("%q: %v", got, err)
		}
	}
	for _, args := range [][]string{{"build-exe"}, {"build-exe", "a.zig"}, {"translate-c", "@" + path}, {"build-exe", "@" + path, "-Osafe"}} {
		if got, err := ExpandArguments(dir, args); err != nil || !slices.Equal(got, args) {
			t.Fatalf("changed an ordinary command: %q %v", got, err)
		}
	}

	refuse := func(label, file, reason string) {
		t.Helper()
		args := []string{"build-exe", "@" + file}
		got, err := ExpandArguments(dir, args)
		if err == nil || !strings.Contains(err.Error(), reason) || !slices.Equal(got, args) {
			t.Fatalf("%s: got %q, %v", label, got, err)
		}
	}
	refuse("missing", path+"0", "no such file")
	refuse("directory", filepath.Dir(path), "not a regular file")
	refuse("foreign directory", putArguments(t, filepath.Join(dir, "other"), text), "outside the build's args directory")
	refuse("no cache directory", putArguments(t, filepath.Join(dir, ".zig-cache"), `"a.zig" "--cache-dir"`), "outside the build's args directory")
	refuse("large", putArguments(t, filepath.Join(dir, ".zig-cache"), strings.Repeat("x", maxArgumentFile+1)), "too large")
	link := putArguments(t, filepath.Join(dir, ".zig-cache"), quoteArguments(append([]string{"link"}, want...)))
	if err := os.Rename(link, filepath.Join(dir, "target")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "target"), link); err != nil {
		t.Fatal(err)
	}
	refuse("symbolic link", link, "symbolic link")
	fifo := filepath.Join(dir, ".zig-cache/args/pipe")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	refuse("pipe", fifo, "not a regular file")
	if err := os.WriteFile(path, []byte(text+" "), 0600); err != nil {
		t.Fatal(err)
	}
	refuse("altered", path, "does not match its contents")
}

func TestArgumentFileQuoting(t *testing.T) {
	for _, text := range []string{
		``, ` `, `a`, `a b`, `"a`, `a"`, `"a" `, ` "a"`, `"a"  "b"`, "\"a\"\n", "\"a\"\n\"b\"", "\"a\"\t\"b\"",
		`"a""b"`, `"a"b`, `"a" b`, `"a" # comment`, `'a'`, `"\"`, `"a" "`, "\"a\x00\"",
		// Zig drops the single quote and keeps both backslashes here.
		`"it's"`, `"c:\\dir"`, `"\n"`, `"\\\n"`,
	} {
		if got, err := splitArguments(text); err == nil {
			t.Errorf("accepted %q as %q", text, got)
		}
	}
}

// changingFile replaces the contents on disk after the first read.
type changingFile struct {
	*os.File
	change func()
}

func (f *changingFile) Read(p []byte) (int, error) {
	n, err := f.File.Read(p[:min(len(p), 5)])
	if f.change != nil {
		f.change()
		f.change = nil
	}
	return n, err
}

func TestArgumentFileChangedWhileReading(t *testing.T) {
	want := []string{"-Mroot=main.zig", "--listen=-"}
	text := quoteArguments(want)
	for _, tc := range []struct {
		label  string
		change func(path string) error
		ok     bool
	}{
		{"rewritten", func(path string) error {
			return os.WriteFile(path, []byte(strings.Replace(text, "main", "evil", 1)), 0600)
		}, false},
		{"truncated", func(path string) error { return os.Truncate(path, 7) }, false},
		{"replaced", func(path string) error {
			if err := os.WriteFile(path+".new", []byte(`"evil.zig"`), 0600); err != nil {
				return err
			}
			return os.Rename(path+".new", path)
		}, true}, // The open file still has the verified bytes.
	} {
		path := putArguments(t, t.TempDir(), text)
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		var r io.Reader = &changingFile{f, func() {
			if err := tc.change(path); err != nil {
				t.Fatal(err)
			}
		}}
		got, err := readArguments(r, filepath.Base(path))
		f.Close()
		if (err == nil) != tc.ok || tc.ok && !slices.Equal(got, want) {
			t.Errorf("%s: got %q, %v", tc.label, got, err)
		}
	}
}
