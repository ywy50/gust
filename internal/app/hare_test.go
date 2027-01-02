package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"gust/internal/fleet"
	"gust/internal/store"
)

func TestHareLaunchers(t *testing.T) {
	path := t.TempDir()
	t.Setenv("PATH", path)
	ctx := t.Context()
	if runHare(ctx, options{}, nil) != 127 {
		t.Fatal("missing driver")
	}
	write := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(path, name), []byte("#!/bin/sh\nexit 42\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write("hare")
	if _, err := hareLaunchers(t.TempDir(), "/gust"); err == nil {
		t.Fatal("missing compilers")
	}
	for _, name := range []string{"harec", "qbe"} {
		write(name)
	}
	dir := t.TempDir()
	if _, err := hareLaunchers(dir, "/unsafe path"); err == nil {
		t.Fatal("invalid interpreter")
	}
	if _, err := hareLaunchers(dir+"/absent", "/gust"); err == nil {
		t.Fatal("unwritable directory")
	}
	paths, err := hareLaunchers(dir, "/gust")
	if err != nil {
		t.Fatal(err)
	}
	for name, path := range paths {
		before, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		after, err := os.Stat(filepath.Join(dir, name))
		if err != nil || !before.ModTime().Equal(after.ModTime()) {
			t.Fatal("driver cache timestamp changed")
		}
	}
	if Main(ctx, []string{"__hare", "absent"}, "", "") != 2 {
		t.Fatal("accepted wrong stage")
	}
	for _, args := range [][]string{nil, {"run", "-h"}, {"version"}, {"test"}} {
		if hareSupported(args) || runHare(ctx, options{}, args) != 42 {
			t.Fatal(args)
		}
	}
	for _, key := range []string{"HAREC", "QBE", "HARECFLAGS", "QBEFLAGS", "HARE_TD_private", "LD_PRELOAD", "BUILD_PATH_PREFIX_MAP"} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, "")
			if hareSupported([]string{"build"}) {
				t.Fatal("override ignored")
			}
		})
	}
}

func TestHareRecovery(t *testing.T) {
	if os.Getenv("GUST_WORKER_BIN") == "" || runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("make harecheck supplies the native worker")
	}
	root := t.TempDir()
	t.Setenv("GUST_CACHE_DIR", root+"/store")
	s, err := store.Open(root + "/store")
	if err != nil {
		t.Fatal(err)
	}
	b := &hareBuild{ctx: t.Context(), cache: s, paths: map[string]string{}, local: fleet.NewLocalSlots(1),
		cfg: fleet.Config{Workers: []string{"gust-fixture"}, Route: "remote", WorkerSlots: 1,
			Provider: "env -i HOME=" + root + "/{name} PATH=/usr/bin:/bin GOMAXPROCS=2 sh -c {script}"}}
	defer func() {
		if b.pool != nil {
			b.pool.Close()
			b.links.Close()
		}
	}()
	for _, stage := range []string{"harec", "qbe"} {
		tool, err := exec.LookPath(stage)
		if err != nil {
			t.Skip(err)
		}
		b.paths[stage] = root + "/" + stage
		if err := os.Symlink(tool, b.paths[stage]); err != nil {
			t.Fatal(err)
		}
	}
	var local, recorded int
	execLocal := func(context.Context) (store.Result, error) { local++; return store.Result{}, nil }
	record := func(context.Context) (*compilerReply, error) { recorded++; return &compilerReply{}, nil }
	run := func(stage string, args ...string) *compilerReply {
		return b.compile(rustRequest{Compiler: b.paths[stage], Args: args}, execLocal, record)
	}
	run("qbe", "unknown.ssa")
	run("harec", "-unsupported")
	if b.err != nil || local != 2 {
		t.Fatal("unexpected admission", b.err, local)
	}
	src, out := root+"/x.ha", root+"/x.ssa.tmp"
	args := []string{"-a", "x86_64", "-M", root + "/", "-o", out, "-t", root + "/x.ssa.td.tmp", src}
	if err := os.WriteFile(src, []byte("export fn main() void = bad;"), 0600); err != nil {
		t.Fatal(err)
	}
	run("harec", args...)
	if recorded != 1 {
		t.Fatal("compiler diagnostic did not return to the client")
	}
	if err := os.WriteFile(src, []byte("export fn main() void = void;"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(out, 0700); err != nil {
		t.Fatal(err)
	}
	if run("harec", args...) != nil || local != 3 {
		t.Fatal("failed install did not retry locally")
	}
	if err := os.Remove(out); err != nil {
		t.Fatal(err)
	}
	// An unwritable record directory must not discard a verified build.
	actions := filepath.Join(s.Dir, "actions")
	if err := os.Remove(actions); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(actions, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if run("harec", args...) == nil {
		t.Fatal("record write failure broke compilation")
	}
	if st, err := os.Stat(out); err != nil || st.Size() == 0 {
		t.Fatal("unpublished compiler output")
	}
	ssa := strings.TrimSuffix(out, ".tmp")
	if err := os.Rename(out, ssa); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ssa, []byte("# replaced after compilation\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if run("qbe", "-t", "amd64_sysv", "-o", root+"/x.s.tmp", ssa) != nil || local != 4 || recorded != 1 {
		t.Fatal("replaced SSA reached the worker")
	}
	if err := os.Remove(b.paths["qbe"]); err != nil {
		t.Fatal(err)
	}
	if run("harec", args...) != nil || local != 5 {
		t.Fatal("stale tool identity accepted")
	}
}

func TestHareFallback(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("linux amd64 only")
	}
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "GUST_") && !strings.HasPrefix(k, "GUST_HEADLESS") || strings.HasPrefix(k, "LD_") || strings.HasPrefix(k, "HARE") || strings.HasPrefix(k, "QBE") || k == "BUILD_PATH_PREFIX_MAP" || k == "GLIBC_TUNABLES" {
			t.Setenv(k, "")
			os.Unsetenv(k)
		}
	}
	path := t.TempDir()
	t.Setenv("PATH", path)
	t.Setenv("GUST_CONFIG", path+"/config")
	t.Setenv("GUST_CACHE_DIR", path+"/cache")
	t.Setenv("TMPDIR", path)
	if err := os.Symlink("/bin/true", path+"/hare"); err != nil {
		t.Fatal(err)
	}
	build := func(expected int) {
		t.Helper()
		if code := Main(t.Context(), []string{"hare", "build"}, "", ""); code != expected {
			t.Fatalf("exit %d, expected %d", code, expected)
		}
	}
	if !hareSupported([]string{"build"}) {
		t.Skip("unsupported runtime")
	}
	t.Run("configuration", func(t *testing.T) { t.Setenv("GUST_ROUTE", "bad"); build(2) })
	t.Run("missing-home", func(t *testing.T) {
		for _, k := range []string{"GUST_CACHE_DIR", "HOME", "XDG_CACHE_HOME"} {
			t.Setenv(k, "")
		}
		build(0)
	})
	t.Run("cache-failure", func(t *testing.T) { t.Setenv("GUST_CACHE_DIR", path+"/hare"); build(0) })
	t.Run("tmp-failure", func(t *testing.T) { t.Setenv("TMPDIR", path+"/absent"); build(0) })
	build(0)
	for _, tool := range []string{"harec", "qbe"} {
		if err := os.Symlink("/bin/true", path+"/"+tool); err != nil {
			t.Fatal(err)
		}
	}
	long := path + "/" + strings.Repeat("a", 110)
	if err := os.Mkdir(long, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", long)
	build(0)
	b := &hareBuild{ctx: t.Context(), local: fleet.NewLocalSlots(1), paths: map[string]string{"harec": path + "/harec"}}
	for _, exe := range []string{"/another/harec", path + "/harec"} {
		executed := false
		b.compile(rustRequest{Compiler: exe}, func(context.Context) (store.Result, error) { executed = true; return store.Result{}, nil }, nil)
		if !executed {
			t.Fatal("failed to delegate")
		}
	}
}
