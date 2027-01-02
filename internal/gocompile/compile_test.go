package gocompile

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"gust/internal/store"
)

func TestSandboxOutputs(t *testing.T) {
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tools := filepath.Join(runtime.GOROOT(), "pkg/tool/linux_amd64")
	const text = "package demo\nconst N=1\n"
	src := store.File{Path: "src/main.go", Size: int64(len(text)), Hash: store.Sum([]byte(text))}
	action := Action{Tool: "compile", Package: "demo", Trim: "demo", AMD64: "v1", Language: "go1.27", GoVersion: runtime.Version(), Epoch: "100", Files: []store.File{src}}
	run := func(s *store.Store, wantError bool) store.Result {
		t.Helper()
		var elapsed time.Duration
		r, err := action.Compile(t.Context(), tools, s, &elapsed)
		if (err != nil) != wantError {
			t.Fatalf("Go result: %v err=%v, wantError=%v", r, err, wantError)
		}
		return r
	}
	run(&store.Store{Dir: t.TempDir()}, true)
	run(s, true)
	if err := s.Put(src, strings.NewReader(text)); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"dev", "importcfg/subdir"} {
		action.Files[0].Path = path
		run(s, true)
	}
	action.Files[0].Path = src.Path
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" || !static(tools+"/compile") || exec.Command("/usr/bin/bwrap", "--unshare-all", "--ro-bind", "/", "/", "/bin/true").Run() != nil {
		t.Skip("needs static Go compiler and Bubblewrap")
	}
	action.Language = "bad language"
	run(s, true)
	action.Language = "go1.27"
	result := run(s, false)
	if len(result.Files) != 1 || result.Files[0].Path != "artifact" || result.Files[0].Size == 0 {
		t.Fatalf("sandbox compile produced %+v", result.Files)
	}
	got, err := os.ReadFile(s.Blob(result.Files[0].Hash))
	if err != nil || !strings.HasPrefix(string(got), "!<arch>\n") {
		t.Fatalf("sandbox output is not a Go archive: %v", err)
	}
	blob := s.Blob(result.Files[0].Hash)
	if err := os.Remove(blob); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(blob, 0700); err != nil {
		t.Fatal(err)
	}
	run(s, true)
}
