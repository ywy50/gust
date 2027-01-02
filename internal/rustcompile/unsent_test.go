package rustcompile

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"gust/internal/store"
)

func TestWithheldFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "app")
	file := func(name string, size int64) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(os.WriteFile(path, nil, 0600), os.Truncate(path, size)); err != nil {
			t.Fatal(err)
		}
		return path
	}
	manifest, half := file("Cargo.toml", 100), file("half.bin", sentContents/2)
	rest := file("rest.bin", sentContents/2-100)
	included, data := file("assets/included.bin", 2<<20), file("assets/data.bin", 2<<20)
	spaced, outside := file("a b.txt", 1), file("../Cargo.toml", 2<<20)
	built := file("out/big.rlib", 2<<20)
	pkg := []string{outside, manifest, spaced, data, included, half, rest, built}
	sent, unsent, err := withhold(pkg, []string{included}, dir, filepath.Join(dir, "out"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{outside, manifest, included, half, rest, built}
	slices.Sort(want)
	if !slices.Equal(sent, want) || !slices.Equal(unsent, []Unsent{{spaced, 1}, {data, 2 << 20}}) {
		t.Errorf("sent %v, unsent %v", sent, unsent)
	}
	file("half.bin", sentContents/2+1) // One byte over the budget.
	if _, unsent, err = withhold(pkg, nil, dir, dir+"/none"); err != nil || len(unsent) != 5 {
		t.Errorf("unsent %v, %v", unsent, err)
	}
	if sent, unsent, err := withhold(nil, []string{data}, dir, dir); sent != nil || unsent != nil || err != nil {
		t.Error("changed a crate without macros")
	}
}

func TestUnsentManifest(t *testing.T) {
	dir := t.TempDir()
	a := sharedAction("/work/app")
	a.Args = slices.Clone(a.Args)
	a.PackageDir = dir
	p, err := Parse(a.Args)
	if err != nil {
		t.Fatal(err)
	}
	set := func(files ...Unsent) Action { b := a; b.Unsent = files; return b }
	good := set(Unsent{dir + "/a b.bin", 5}, Unsent{dir + "/data", 7})
	if !a.validUnsent(p) || !good.validUnsent(p) {
		t.Fatal("rejected valid files")
	}
	for _, f := range []Unsent{
		{dir + "/../outside", 1}, {"/etc/passwd", 1}, {"data", 1}, {dir, 1}, {dir + "/x//y", 1}, {dir + "/negative", -1},
		{dir + "/new\nline", 1}, {dir + "/bad\xff", 1}, {dir + "/.ssh/id_rsa", 1},
	} {
		if set(f).validUnsent(p) {
			t.Errorf("accepted %+v", f)
		}
	}
	if set(good.Unsent[1], good.Unsent[0]).validUnsent(p) || set(good.Unsent[0], good.Unsent[0]).validUnsent(p) {
		t.Error("accepted unsorted or repeated files")
	}
	keys := map[string]bool{a.Key(): true}
	for _, b := range []Action{good, set(Unsent{dir + "/data", 7}), set(Unsent{dir + "/data", 8}), set(Unsent{dir + "/date", 7})} {
		if keys[b.Key()] {
			t.Errorf("%v does not change the key", b.Unsent)
		}
		keys[b.Key()] = true
	}

	// A record of what a macro read outlives edits of the crate.
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := good.RememberRead(s, "data"); err != nil {
		t.Fatal(err)
	}
	if name, same, ok := good.KnownRead(s); !ok || !same || name != "data" {
		t.Errorf("lost the record: %q, same %t", name, same)
	}
	edited := good
	edited.Files = slices.Clone(good.Files)
	edited.Files[0].Hash = strings.Repeat("c", 64)
	edited.Unsent = []Unsent{{good.Unsent[0].Path, 6}, good.Unsent[1]}
	if name, same, ok := edited.KnownRead(s); !ok || same || name != "data" {
		t.Errorf("an edit lost the record: %q, same %t", name, same)
	}
	tool, crate := good, good
	tool.ToolID = strings.Repeat("d", 64)
	crate.Args = slices.Clone(good.Args)
	crate.Args[1] = "other"
	for name, b := range map[string]Action{
		"another set of large files": set(good.Unsent[1]), "another compiler": tool, "another crate": crate, "no large files": a,
	} {
		if _, _, ok := b.KnownRead(s); ok {
			t.Errorf("%s: found the record", name)
		}
	}
}

func TestOpensAreReported(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("inotify")
	}
	root := t.TempDir()
	a := Action{PackageDir: "/app", Unsent: []Unsent{{"/app/assets/big bin", 9 << 30}, {"/app/data", 3}}}
	big := filepath.Join(root, "app/assets/big bin")
	if err := os.MkdirAll(filepath.Join(root, "app"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "app/sent"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, want string
		use        func() error
	}{
		{"nothing", "", func() error { return nil }},
		{"existence, size and list", "", func() error {
			info, err := os.Stat(big)
			if err == nil && info.Size() != 9<<30 {
				err = errors.New("wrong size")
			}
			list, listErr := os.ReadDir(filepath.Dir(big))
			if len(list) != 1 {
				return errors.New("wrong list")
			}
			return errors.Join(err, listErr)
		}},
		{"a sent file beside one", "", func() error { _, err := os.ReadFile(filepath.Join(root, "app/sent")); return err }},
		{"an opened file", "assets/big bin", func() error {
			f, err := os.Open(big)
			if err == nil {
				err = f.Close()
			}
			return err
		}},
		{"through a link", "data", func() error {
			link := filepath.Join(t.TempDir(), "link")
			if err := os.Symlink(filepath.Join(root, "app/data"), link); err != nil {
				return err
			}
			_, err := os.ReadFile(link)
			return err
		}},
	} {
		w, err := a.showUnsent(root)
		if err != nil {
			t.Fatal(err)
		}
		ctx, stop := w.until(t.Context())
		if err := tc.use(); err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
		if tc.want != "" {
			select {
			case <-ctx.Done():
			case <-time.After(10 * time.Second):
				t.Errorf("%s: the compilation would go on", tc.name)
			}
		} else if ctx.Err() != nil {
			t.Errorf("%s: stopped", tc.name)
		}
		if got := w.result(); got != tc.want {
			t.Errorf("%s: reported %q, want %q", tc.name, got, tc.want)
		}
		stop()
		w.close()
		if err := errors.Join(os.Remove(big), os.Remove(filepath.Join(root, "app/data"))); err != nil {
			t.Fatal(err)
		}
	}
	// A report that arrives just before the end must not be lost.
	for range 200 {
		w, err := a.showUnsent(root)
		if err != nil {
			t.Fatal(err)
		}
		_, stop := w.until(context.Background())
		if _, err := os.ReadFile(filepath.Join(root, "app/data")); err != nil {
			t.Fatal(err)
		}
		if w.result() != "data" {
			t.Fatal("lost a report")
		}
		stop()
		w.close()
		os.Remove(big)
		os.Remove(filepath.Join(root, "app/data"))
	}
	if _, err := (Action{PackageDir: "/app", Unsent: []Unsent{{"/app/sent", 1}}}).showUnsent(root); err == nil {
		t.Error("replaced a sent file")
	}
	if !strings.Contains((&ReadError{"data"}).Error(), "a macro read data") || !errors.Is(&ReadError{"data"}, ErrRead) {
		t.Error("unclear error")
	}
}
