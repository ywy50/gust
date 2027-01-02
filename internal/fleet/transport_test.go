package fleet

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gust/internal/delta"
	"gust/internal/store"
)

func testBinary(t *testing.T, body string) binary {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write([]byte(body)); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return binary{id: store.Sum([]byte(body)), payload: func() ([]byte, error) { return buf.Bytes(), nil }}
}

// The bootstrap is the real shell fragment passed to Sortie. Run it in a
// private directory with only a harmless executable that echoes its input.
func TestBootstrapIntegrityAndFrameBoundary(t *testing.T) {
	dir := isolatedConfig(t)
	t.Setenv("PATH", "/usr/bin:/bin")
	if _, err := exec.LookPath("sha256sum"); err != nil {
		t.Skip("Linux worker bootstrap requires sha256sum")
	}
	const body = "#!/bin/sh\nset -eu\ntest \"$1\" = __worker\nexec cat\n"
	bin := testBinary(t, body)
	path := filepath.Join(dir, ".cache", "gust", "worker", "bin", bin.id)
	next := []byte{0, 0, 0, 3, 0xff, 0, 0x0a}
	run := func(upload binary, send bool, want string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "/bin/sh", "-c", bootstrap(upload, len(next), "__worker"))
		cmd.Env = []string{"HOME=" + dir, "PATH=/usr/bin:/bin"}
		input := next
		if send {
			data, err := upload.payload()
			if err != nil {
				t.Fatal(err)
			}
			input = bytes.Join([][]byte{next, fmt.Appendf(nil, "%d\n", len(data)), data, next}, nil)
		}
		cmd.Stdin = bytes.NewReader(input)
		got, err := cmd.CombinedOutput()
		if want == "" {
			if err == nil || bytes.Contains(got, next) {
				t.Fatalf("corrupt binary executed: %q, %v", got, err)
			}
			return
		}
		if err != nil || !bytes.Equal(got, append([]byte(want+"\n"), next...)) {
			t.Fatalf("bootstrap sent %q, %v", got, err)
		}
	}
	// A transport whose bytes disagree with the expected digest must fail
	// before publication, even if those bytes form a valid gzip member.
	bad := testBinary(t, body+"\n")
	bad.id = bin.id
	run(bad, true, "")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("wrong executable published")
	}
	run(bin, true, "GUST-SEND")
	run(bin, false, "GUST-HAVE")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 99\n"), 0700); err != nil {
		t.Fatal(err)
	}
	run(bin, true, "GUST-SEND")
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0700 {
		t.Fatalf("unexpected mode: %v, %v", st, err)
	}
	if names, err := os.ReadDir(filepath.Dir(path)); err != nil || len(names) != 1 {
		t.Fatalf("bootstrap left temporary files: %v, %v", names, err)
	}
}

func TestLazyUploadRejectsExecutableReplacement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker")
	if err := os.WriteFile(path, []byte("first"), 0700); err != nil {
		t.Fatal(err)
	}
	id, err := store.Describe(path, "gust")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := compressBinary(path, id); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("other"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := compressBinary(path, id); err == nil {
		t.Fatal("compressed a replacement binary under the old hash")
	}
}

func TestRejectForeignWorkerExecutable(t *testing.T) {
	isolatedConfig(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GUST_WORKER_BIN", exe)
	// This Go test executable is native, but not the Gust command.
	if _, err := loadBinary(); err == nil {
		t.Fatal("accepted a different Go program")
	}
}

func TestConcurrentBootstrapPublication(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "gust")
	cmd := exec.CommandContext(t.Context(), "go", "build", "-trimpath", "-o", path, "../../cmd/gust")
	cmd.Env = append(os.Environ(), "GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("worker build: %v\n%s", err, out)
	}
	t.Setenv("GUST_WORKER_BIN", path)
	t.Setenv("GUST_CACHE_DIR", dir)
	bin, err := loadBinary()
	if err != nil {
		t.Fatal(err)
	}
	if bin.cacheMu == nil {
		t.Fatal("missing pool publication lock")
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() { cacheBootstrapBinary(dir, bin) })
	}
	wg.Wait()
	dest := filepath.Join(dir, "bootstrap", bin.id)
	cached, err := store.Describe(dest, "gust")
	if err != nil || cached.Hash != bin.id || cached.Size != bin.size || cached.Exec {
		t.Fatalf("incorrect published copy: %+v %v", cached, err)
	}
}

func TestBootstrapPublicationRejectsReplacementAndRetries(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "worker")
	bin := binary{id: store.Sum([]byte("first")), size: 5, path: path, cacheMu: new(sync.Mutex)}
	for _, data := range []string{"", "firs", "other", "first+"} {
		if data != "" {
			if err := os.WriteFile(path, []byte(data), 0700); err != nil {
				t.Fatal(err)
			}
		}
		cacheBootstrapBinary(dir, bin)
		if entries, err := os.ReadDir(filepath.Join(dir, "bootstrap")); err != nil || len(entries) > 0 {
			t.Fatalf("failed copy leaked files: %v %v", entries, err)
		}
	}
	if err := os.WriteFile(path, []byte("first"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := copyBinary(&greetingSink{failAt: 1}, path, store.File{Hash: bin.id, Size: bin.size}); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal("lost write error", err)
	}
	cacheBootstrapBinary(dir, bin)
	if got, err := os.ReadFile(filepath.Join(dir, "bootstrap", bin.id)); err != nil || string(got) != "first" {
		t.Fatalf("retry: %q %v", got, err)
	}
}

func TestDropClosesSessionLog(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cmd := exec.CommandContext(ctx, "/bin/cat")
	tr, err := launch(cmd, cancel, false)
	if err != nil {
		t.Fatal(err)
	}
	log := tr.files[2]
	tr.drop()
	if _, err := log.Stat(); err == nil {
		t.Fatal("session log stayed open after drop")
	}
}

func TestBoundedDiagnostic(t *testing.T) {
	log, err := os.Create(filepath.Join(t.TempDir(), "log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	if _, err := log.WriteString(strings.Repeat("x", 5000)); err != nil {
		t.Fatal(err)
	}
	tr := &transport{files: []*os.File{nil, nil, log}}
	sentinel := errors.New("closed")
	detail := tr.detail(sentinel)
	if !errors.Is(detail, sentinel) || strings.Count(detail.Error(), "x") != 4096 {
		t.Fatalf("sentinel lost or diagnostics not bounded, length %d", len(detail.Error()))
	}
}

func TestBootstrapDeltaPatchUpgrade(t *testing.T) {
	dir := isolatedConfig(t)
	if _, err := exec.LookPath("sha256sum"); err != nil {
		t.Skip("Linux worker bootstrap requires sha256sum")
	}
	v1Body := strings.Repeat("#!/bin/sh\n# payload-block-0123456789abcdef\n", 1024)
	v2Body := strings.Replace(v1Body, "0123456789abcdef", "fedcba9876543210", 1)
	v1Path := filepath.Join(dir, "gust-v1")
	v2Path := filepath.Join(dir, "gust-v2")
	if err := os.WriteFile(v1Path, []byte(v1Body), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(v2Path, []byte(v2Body), 0700); err != nil {
		t.Fatal(err)
	}
	v1File, err := store.Describe(v1Path, "gust")
	if err != nil {
		t.Fatal(err)
	}
	v2File, err := store.Describe(v2Path, "gust")
	if err != nil {
		t.Fatal(err)
	}
	cacheDir := filepath.Join(dir, "client-cache")
	cacheBootstrapBinary(cacheDir, binary{id: v1File.Hash, path: v1Path, size: v1File.Size})

	patch, ok := deltaBinary(cacheDir, v1File.Hash, binary{id: v2File.Hash, path: v2Path, size: v2File.Size})
	if !ok {
		t.Fatal("deltaBinary failed to encode cached predecessor")
	}
	got, err := delta.Decode([]byte(v1Body), patch, v2File.Size)
	if err != nil || string(got) != v2Body {
		t.Fatalf("delta bootstrap decode mismatch: %v", err)
	}
	gz, err := compressBinary(v2Path, v2File)
	if err != nil {
		t.Fatal(err)
	}
	if len(patch) >= len(gz) {
		t.Fatalf("expected delta patch (%d) < gzip (%d)", len(patch), len(gz))
	}
	bin := binary{id: v2File.Hash, path: v2Path, size: v2File.Size, cacheDir: cacheDir,
		payload: func() ([]byte, error) { return gz, nil }}
	testUploadGreeting(t, bin, "GUST-SEND "+v1File.Hash, 'P', patch)
}
