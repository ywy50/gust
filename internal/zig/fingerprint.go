package zig

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"gust/internal/store"
)

// Pure Zig jobs do not use C runtimes or C++ headers. A compiler report
// referring to any skipped path disqualifies the entire result (CheckInputs).
func inToolchain(name string) bool {
	if !fs.ValidPath(name) || name == "." {
		return false
	}
	part, _, _ := strings.Cut(name, "/")
	switch part {
	case "libc", "libcxx", "libcxxabi", "libtsan", "libunwind":
		return false
	}
	return true
}

// WalkToolchain describes the compiler and the library tree that is eligible
// for pure Zig actions. Empty directories do not affect the identity.
func (t Tool) WalkToolchain(visit func(name, path string, info fs.FileInfo) error) error {
	snapshot, err := t.snapshot(false)
	if err != nil {
		return err
	}
	return snapshot.visit(func(name string, info fs.FileInfo) error {
		return visit(name, t.toolPath(name), info)
	})
}

func (t Tool) toolPath(name string) string {
	if name == "zig" {
		return t.Exe
	}
	return filepath.Join(t.Lib, filepath.FromSlash(name[len("lib/"):]))
}

type toolchainSnapshot struct {
	compiler fs.FileInfo
	files    libraryTree
}

func (t Tool) snapshot(all bool) (toolchainSnapshot, error) {
	info, err := os.Stat(t.Exe)
	if err != nil {
		return toolchainSnapshot{}, err
	}
	if !info.Mode().IsRegular() {
		return toolchainSnapshot{}, errors.New("unexpected compiler executable")
	}
	files, err := libraryFiles(t.Lib, all)
	return toolchainSnapshot{info, files}, err
}

func (s toolchainSnapshot) visit(fn func(string, fs.FileInfo) error) error {
	if err := fn("zig", s.compiler); err != nil {
		return err
	}
	return s.files.visit(fn)
}

type libraryTree []libraryFile

type libraryFile struct {
	name     string // lib/ followed by the slash-separated path
	info     fs.FileInfo
	children libraryTree
}

func (files libraryTree) same(other libraryTree) bool {
	return slices.EqualFunc(files, other, func(a, b libraryFile) bool {
		if a.name != b.name {
			return false
		}
		if a.info == nil {
			return a.children.same(b.children)
		}
		return store.StampOf(a.info) == store.StampOf(b.info)
	})
}

func (files libraryTree) visit(fn func(string, fs.FileInfo) error) error {
	for _, f := range files {
		var err error
		if f.info == nil {
			err = f.children.visit(fn)
		} else {
			err = fn(f.name, f.info)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// ReadDir sorts each directory. Fill child slots in parallel, then traverse
// them in place to preserve WalkDir order without a second, global sort.
func libraryFiles(lib string, all bool) (libraryTree, error) {
	var (
		mu    sync.Mutex
		files libraryTree
		errs  []error
		work  sync.WaitGroup
		slots = make(chan struct{}, 8)
		walk  func(string, *libraryTree)
	)
	walk = func(dir string, dst *libraryTree) {
		slots <- struct{}{}
		defer func() { <-slots }()
		entries, err := os.ReadDir(filepath.Join(lib, dir))
		found := make(libraryTree, len(entries))
		*dst = found
		for i, d := range entries {
			if d.IsDir() {
				if all || dir != "" || inToolchain(d.Name()) {
					work.Go(func() { walk(dir+d.Name()+"/", &found[i].children) })
				}
				continue
			}
			info, infoErr := d.Info()
			if infoErr == nil && (!d.Type().IsRegular() || !info.Mode().IsRegular()) {
				infoErr = errors.New("non-regular Zig library entry")
			}
			if infoErr != nil {
				err = errors.Join(err, infoErr)
				break
			}
			found[i] = libraryFile{name: "lib/" + dir + d.Name(), info: info}
		}
		if err != nil {
			mu.Lock()
			errs = append(errs, err)
			mu.Unlock()
		}
	}
	work.Go(func() { walk("", &files) })
	work.Wait()
	return files, errors.Join(errs...)
}

// Fingerprint hashes the compiler and eligible stdlib files (content-based across hosts;
// memoized while path/size/mode/ctime match).
func (t Tool) Fingerprint(cache string) (string, error) {
	id, _, err := t.fingerprint(cache, false)
	return id, err
}

// Both identities start with the same framed compiler bytes. Keep the
// intermediate state immutable and local to this preflight's Tool.
type compilerPrefix struct {
	path  string
	stamp store.Stamp
	state hash.Hash
}

func cloneHash(h hash.Hash) hash.Hash {
	if c, ok := h.(hash.Cloner); ok {
		if clone, err := c.Clone(); err == nil {
			return clone
		}
	}
	return nil
}

func (t Tool) fingerprint(cache string, all bool) (string, *compilerPrefix, error) {
	snapshot, err := t.snapshot(all)
	if err != nil {
		return "", nil, err
	}
	h := sha256.New()
	version := "zig-only-v2"
	if all {
		version = "zig-all-v1"
	}
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00", version, t.Exe, t.Lib)
	var line []byte
	start, settled := time.Now(), true
	snapshot.visit(func(name string, info fs.FileInfo) error {
		st := store.StampOf(info)
		settled = settled && st.SettledAt(start)
		line = append(line[:0], name...)
		line = strconv.AppendInt(append(line, 0), st.Size, 10)
		line = strconv.AppendUint(append(line, '/'), uint64(st.Mode), 10)
		line = strconv.AppendInt(append(line, '/'), st.Modified, 10)
		line = strconv.AppendInt(append(line, '/'), st.Change, 10)
		h.Write(append(line, '\n'))
		return nil
	})
	memo := filepath.Join(cache, "support", "fingerprints", hex.EncodeToString(h.Sum(nil)))
	if b, err := os.ReadFile(memo); err == nil && store.ValidHash(string(b)) {
		return string(b), nil, nil
	}
	id, prefix, err := t.hashSnapshot(snapshot, all, start)
	if err != nil || !settled {
		return id, prefix, err // The next edit could leave the same metadata.
	}
	return id, prefix, store.Atomic(memo, 0600, func(w io.Writer) error { _, err := io.WriteString(w, id); return err })
}

var errToolchainChanged = errors.New("toolchain changed while hashing")

func (t Tool) hashSnapshot(s toolchainSnapshot, all bool, start time.Time) (string, *compilerPrefix, error) {
	stamp := store.StampOf(s.compiler)
	var h hash.Hash
	if p := t.prefix; all && p != nil && p.path == t.Exe && p.stamp == stamp && stamp.SettledAt(start) {
		h = cloneHash(p.state)
	}
	size := 128 << 10
	readAhead := h == nil && stamp.Size > 1<<20
	if readAhead {
		size = 512 << 10
	}
	buf := make([]byte, size)
	var line []byte
	write := func(name string, info fs.FileInfo) error {
		line = append(line[:0], name...)
		line = strconv.AppendInt(append(line, 0), info.Size(), 10)
		h.Write(append(line, 0))
		// Don't block on a substituted FIFO or follow a library symlink.
		flags := os.O_RDONLY | syscall.O_NONBLOCK
		if name != "zig" {
			flags |= syscall.O_NOFOLLOW
		}
		in, err := os.OpenFile(t.toolPath(name), flags, 0)
		if err != nil {
			return err
		}
		defer in.Close()
		if opened, err := in.Stat(); err != nil || store.StampOf(opened) != store.StampOf(info) {
			return errors.Join(errToolchainChanged, err)
		}
		return hashToolFile(h, in, info.Size(), buf, readAhead && name == "zig")
	}
	var prefix *compilerPrefix
	if h == nil {
		h = sha256.New()
		if err := write("zig", s.compiler); err != nil {
			return "", nil, err
		}
		if !all && stamp.SettledAt(start) {
			if state := cloneHash(h); state != nil {
				prefix = &compilerPrefix{t.Exe, stamp, state}
			}
		}
	}
	if err := s.files.visit(write); err != nil {
		return "", nil, err
	}
	after, err := t.snapshot(all)
	if err != nil {
		return "", nil, err
	}
	if store.StampOf(after.compiler) != stamp || !s.files.same(after.files) {
		return "", nil, errToolchainChanged
	}
	return hex.EncodeToString(h.Sum(nil)), prefix, nil
}

func hashToolFile(h hash.Hash, in io.Reader, size int64, buf []byte, readAhead bool) error {
	limit := io.LimitReader(in, size+1)
	var n int64
	var err error
	if readAhead {
		n, err = readCompiler(h, limit, buf)
	} else {
		n, err = io.CopyBuffer(h, limit, buf)
	}
	if err == nil && n != size {
		return errToolchainChanged
	}
	return err
}

// Sending the next half on an unbuffered channel waits until the previous
// half has been hashed. Only then can the reader reuse that previous half.
func readCompiler(h hash.Hash, in io.Reader, buf []byte) (int64, error) {
	chunks := make(chan []byte)
	var readErr error
	go func() {
		defer close(chunks)
		a, b := buf[:len(buf)/2], buf[len(buf)/2:]
		for {
			n, err := in.Read(a)
			if n > 0 {
				chunks <- a[:n]
				a, b = b, a
			}
			if err != nil {
				if err != io.EOF {
					readErr = err
				}
				return
			}
		}
	}()
	var total int64
	for chunk := range chunks {
		h.Write(chunk)
		total += int64(len(chunk))
	}
	return total, readErr
}
