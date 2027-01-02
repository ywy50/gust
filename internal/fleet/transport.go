package fleet

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"gust/internal/delta"
	"gust/internal/relay"
	"gust/internal/store"
	"gust/internal/worker"
)

type binary struct {
	id       string
	path     string
	size     int64
	cacheDir string
	cacheMu  *sync.Mutex // shared by copies of this pool's binary
	payload  func() ([]byte, error)
}

func loadBinary() (binary, error) {
	path := os.Getenv("GUST_WORKER_BIN")
	if path == "" {
		var err error
		path, err = os.Executable()
		if err != nil {
			return binary{}, err
		}
	}
	info, err := buildinfo.ReadFile(path)
	if err != nil {
		return binary{}, err
	}
	values := map[string]string{}
	for _, v := range info.Settings {
		values[v.Key] = v.Value
	}
	if info.Path != "gust/cmd/gust" || values["GOOS"] != "linux" || values["GOARCH"] != "amd64" || values["-trimpath"] != "true" {
		return binary{}, errors.New("set GUST_WORKER_BIN to the matching Linux amd64 Gust binary built with -trimpath")
	}
	file, err := store.Describe(path, "gust")
	if err != nil {
		return binary{}, err
	}
	cacheDir, _ := store.UserDir()
	// Hash once to identify binary; gzip lazily only on remote cache miss.
	return binary{
		id:       file.Hash,
		path:     path,
		size:     file.Size,
		cacheDir: cacheDir,
		cacheMu:  new(sync.Mutex),
		payload: sync.OnceValues(func() ([]byte, error) {
			return compressBinary(path, file)
		}),
	}, nil
}

// copyBinary writes only to an unpublished destination. Verify before committing it.
func copyBinary(out io.Writer, path string, file store.File) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), io.LimitReader(f, file.Size+1))
	if err != nil {
		return err
	}
	if n != file.Size || hex.EncodeToString(h.Sum(nil)) != file.Hash {
		return errors.New("worker executable changed during bootstrap")
	}
	return nil
}

func compressBinary(path string, file store.File) ([]byte, error) {
	var compressed bytes.Buffer
	gz, _ := gzip.NewWriterLevel(&compressed, gzip.DefaultCompression)
	if err := copyBinary(gz, path, file); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return compressed.Bytes(), nil
}

// patches memoizes one binary delta per predecessor version across the fleet.
var patches sync.Map // string -> func() []byte

func deltaBinary(cacheDir, oldID string, bin binary) ([]byte, bool) {
	compute, _ := patches.LoadOrStore(cacheDir+"\x00"+oldID+"\x00"+bin.id, sync.OnceValue(func() []byte {
		patch, _ := encodeBinary(cacheDir, oldID, bin)
		return patch
	}))
	patch := compute.(func() []byte)()
	return patch, patch != nil
}

func encodeBinary(cacheDir, oldID string, bin binary) ([]byte, bool) {
	if cacheDir == "" || !store.ValidHash(oldID) || bin.path == "" || bin.size <= 0 || bin.size > delta.MaxBytes {
		return nil, false
	}
	oldPath := filepath.Join(cacheDir, "bootstrap", oldID)
	oldBytes, err := os.ReadFile(oldPath)
	if err != nil || store.Sum(oldBytes) != oldID || len(oldBytes) > delta.MaxBytes {
		return nil, false
	}
	newBytes, err := os.ReadFile(bin.path)
	if err != nil || int64(len(newBytes)) != bin.size || store.Sum(newBytes) != bin.id {
		return nil, false
	}
	patch, err := delta.Encode(oldBytes, newBytes)
	if err != nil {
		return nil, false
	}
	return patch, true
}

func cacheBootstrapBinary(cacheDir string, bin binary) {
	if cacheDir == "" || bin.path == "" || !store.ValidHash(bin.id) {
		return
	}
	dir := filepath.Join(cacheDir, "bootstrap")
	dest := filepath.Join(dir, bin.id)
	if bin.cacheMu != nil {
		bin.cacheMu.Lock()
		defer bin.cacheMu.Unlock()
	}
	if st, err := os.Lstat(dest); err == nil && st.Mode().IsRegular() && st.Size() == bin.size {
		return
	}
	if err := store.Atomic(dest, 0600, func(w io.Writer) error {
		return copyBinary(w, bin.path, store.File{Hash: bin.id, Size: bin.size})
	}); err != nil {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) <= 2 {
		return
	}
	type item struct {
		name string
		mod  time.Time
	}
	var items []item
	for _, e := range entries {
		if !store.ValidHash(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		items = append(items, item{name: e.Name(), mod: info.ModTime()})
	}
	slices.SortFunc(items, func(a, b item) int {
		if a.name == bin.id {
			return -1
		}
		if b.name == bin.id {
			return 1
		}
		return b.mod.Compare(a.mod)
	})
	for i := 2; i < len(items); i++ {
		_ = os.Remove(filepath.Join(dir, items[i].name))
	}
}

// Bootstrap script (constant except SHA-256 and sizes) shares binary-safe stdio:
// cached workers read the pipelined Hello directly; misses discard it, advertise
// any patchable predecessor, verify the patched/gzipped upload, and read a fresh Hello.
func bootstrap(bin binary, helloSize int, mode string) string {
	return fmt.Sprintf(`set -eu
umask 077
base="$HOME/.cache/gust/worker"
mkdir -p "$base/bin"
bin="$base/bin/%[1]s"
check() { echo "%[1]s  $1" | sha256sum -c - >/dev/null 2>&1; }
if test -x "$bin" && check "$bin"; then
  echo GUST-HAVE
else
  head -c %[2]d >/dev/null
  prev=""
  for cand in "$base/bin/"*; do
    test -x "$cand" || continue
    name="${cand##*/}"
    case "$name" in %[1]s|.*) continue ;; esac
    if test "${#name}" -eq 64 && "$cand" __patch --probe >/dev/null 2>&1; then
      prev="$name"
      break
    fi
  done
  if test -n "$prev"; then
    echo "GUST-SEND $prev"
  else
    echo GUST-SEND
  fi
  IFS= read -r header
  mode=G
  size="$header"
  case "$header" in
    "P "*) mode=P; size="${header#P }" ;;
    "G "*) mode=G; size="${header#G }" ;;
  esac
  case "$size" in *[!0-9]*|"") exit 1 ;; esac
  tmp=$(mktemp "$base/bin/.upload.XXXXXXXX")
  trap "rm -f \"$tmp\"" EXIT
  if test "$mode" = P && test -n "$prev"; then
    head -c "$size" | "$base/bin/$prev" __patch "$base/bin/$prev" "$tmp"
  else
    head -c "$size" | gzip -d > "$tmp"
  fi
  check "$tmp"
  chmod 700 "$tmp"
  mv -f "$tmp" "$bin"
  trap - EXIT
fi
exec "$bin" %[3]s`, bin.id, helloSize, mode)
}

type transport struct {
	key    string
	in     io.WriteCloser
	out    io.ReadCloser
	files  []*os.File    // in, out and the unlinked stderr of a process
	stream *relay.Stream // set instead of files on a relay
	cancel func()
	conn   *worker.Conn
	once   sync.Once
	done   chan struct{} // closed when a process started here exits
	code   int           // its exit status, valid once done is closed
	lease  *net.UnixConn // set when a keeper owns the session
}

func (t *transport) detail(err error) error {
	if t.files == nil {
		return err // The relay adds the last words itself.
	}
	log := t.files[2]
	if log == nil {
		return err
	}
	st, statErr := log.Stat()
	if statErr != nil {
		return err
	}
	buf := make([]byte, 4096)
	n, _ := log.ReadAt(buf, max(0, st.Size()-int64(len(buf))))
	if text := strings.TrimSpace(string(buf[:n])); text != "" {
		return fmt.Errorf("%w (%s)", err, text)
	}
	return err
}

func (t *transport) close() {
	t.once.Do(func() {
		t.in.Close()
		t.out.Close()
		if t.done != nil {
			// Give the normal EOF a chance to reach the remote worker.
			timer := time.AfterFunc(time.Second, t.cancel)
			<-t.done
			timer.Stop()
		}
		t.cancel()
	})
}

// closeLog releases the unlinked stderr file. Callers that still need
// detail() after close must close the log afterwards.
func (t *transport) closeLog() {
	if len(t.files) > 2 && t.files[2] != nil {
		_ = t.files[2].Close()
		t.files[2] = nil
	}
}

func (t *transport) drop() {
	t.close()
	t.closeLog()
}

// login retries SSH MaxStartups refusals with jittered backoff; other errors are final.
func (c Config) login(ctx context.Context, attempt func() (*transport, error)) (*transport, error) {
	for pause := 100 * time.Millisecond; ; pause *= 2 {
		t, err := attempt()
		if err == nil || c.Via == "" || !loginRefused(err) || pause > 5*time.Second {
			return t, err
		}
		select {
		case <-time.After(pause/2 + rand.N(pause)):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// SSH reports MaxStartups refusals only in stderr text with the same exit code.
func loginRefused(err error) bool {
	text := err.Error()
	return strings.Contains(text, "kex_exchange_identification") || strings.Contains(text, "Exceeded MaxStartups")
}

const openTimeout = 4 * time.Minute

// within bounds one exchange by timeout/cancel, closing the stream on expiry.
func (t *transport) within(ctx context.Context, limit time.Duration, exchange func() error) error {
	timer := time.AfterFunc(limit, t.cancel)
	stop := context.AfterFunc(ctx, t.cancel)
	err := exchange()
	intime := timer.Stop()
	if !stop() && err == nil {
		err = context.Cause(ctx)
	}
	if !intime && err == nil {
		err = context.DeadlineExceeded
	}
	return err
}

// launch starts a session process on pipes that can outlive this build.
func launch(cmd *exec.Cmd, cancel func(), keep bool) (*transport, error) {
	if keep {
		// Keep Ctrl-C in the terminal from reaching a session we may keep.
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	}
	// Own read end so Wait runs immediately without leaking open stdout from helpers.
	var files []*os.File
	fail := func(err error) (*transport, error) {
		closeAll(files)
		cancel()
		return nil, err
	}
	stdin, in, err := os.Pipe()
	if err != nil {
		return fail(err)
	}
	files = append(files, stdin, in)
	out, stdout, err := os.Pipe()
	if err != nil {
		return fail(err)
	}
	files = append(files, out, stdout)
	log, err := os.CreateTemp("", "gust-session-*")
	if err != nil {
		return fail(err)
	}
	files = append(files, log)
	if err := os.Remove(log.Name()); err != nil {
		return fail(err)
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, log
	if err := cmd.Start(); err != nil {
		return fail(err)
	}
	stdin.Close()
	stdout.Close()
	t := &transport{in: in, out: out, files: []*os.File{in, out, log}, done: make(chan struct{}), cancel: cancel}
	go func() {
		_ = cmd.Wait()
		t.code = cmd.ProcessState.ExitCode()
		if err := out.SetReadDeadline(time.Now().Add(250 * time.Millisecond)); err != nil {
			_ = out.Close()
		}
		close(t.done)
	}()
	return t, nil
}
