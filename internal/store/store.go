// Package store holds immutable blobs and action records (never hard-linked into build trees).
package store

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const (
	MaxFiles  = 100_000
	MaxBytes  = 8 << 30
	MaxRecord = 32 << 20
)

var ErrContent = errors.New("content mismatch")

type Store struct{ Dir string }

// UserDir resolves Gust's private build cache before changing directories.
func UserDir() (string, error) {
	if dir := os.Getenv("GUST_CACHE_DIR"); dir != "" {
		return filepath.Abs(dir)
	}
	base, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "gust"), nil
}

type File struct {
	Path string
	Hash string
	Size int64
	Exec bool
}

// umask is read while the program starts, before anything creates files.
var umask = func() fs.FileMode {
	mask := syscall.Umask(0)
	syscall.Umask(mask)
	return fs.FileMode(mask)
}()

// Mode is what a compiler would give the file.
func (f File) Mode() fs.FileMode {
	if f.Exec {
		return 0777 &^ umask
	}
	return 0666 &^ umask
}

type Result struct {
	Reply []byte
	Files []File
}

func Open(dir string) (*Store, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err := secureDir(abs); err != nil {
		return nil, err
	}
	for _, part := range []string{"actions", "blobs", "tmp"} {
		if err := secureDir(filepath.Join(abs, part)); err != nil {
			return nil, err
		}
	}
	return &Store{Dir: abs}, nil
}

// secureDir creates path if needed, then refuses a cache another user owns
// and strips group and other access from a directory this user owns.
func secureDir(path string) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	owner, ok := st.Sys().(*syscall.Stat_t)
	if !ok || !st.IsDir() || int(owner.Uid) != os.Getuid() {
		return fmt.Errorf("%s is not a private directory", path)
	}
	if st.Mode().Perm()&0077 != 0 {
		if err := os.Chmod(path, 0700); err != nil {
			return err
		}
	}
	return nil
}

func Sum(data []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func ValidHash(s string) bool {
	if len(s) != 2*sha256.Size {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func Validate(files []File) error {
	if len(files) == 0 || len(files) > MaxFiles {
		return errors.New("invalid file count")
	}
	var total int64
	seen := make(map[string]bool, len(files))
	for _, f := range files {
		if !fs.ValidPath(f.Path) || f.Path == "." || strings.ContainsAny(f.Path, "\\\x00") || seen[f.Path] ||
			!ValidHash(f.Hash) || f.Size < 0 || f.Size > MaxBytes-total {
			return errors.New("invalid file manifest")
		}
		total += f.Size
		seen[f.Path] = true
	}
	return nil
}

func Describe(filename, name string) (File, error) {
	in, err := os.Open(filename)
	if err != nil {
		return File{}, err
	}
	return describeOpen(in, name)
}

func describeOpen(in *os.File, name string) (File, error) {
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return File{}, err
	}
	if !st.Mode().IsRegular() || st.Size() > MaxBytes {
		return File{}, errors.New("unsupported file")
	}
	h := sha256.New()
	n, err := copyForHash(h, in, st.Size())
	if err != nil {
		return File{}, err
	}
	if n != st.Size() {
		return File{}, errors.New("file size changed while hashing")
	}
	return File{Path: name, Hash: hex.EncodeToString(h.Sum(nil)), Size: n, Exec: st.Mode()&0111 != 0}, nil
}

func (s *Store) Blob(hash string) string {
	if !ValidHash(hash) {
		return ""
	}
	return filepath.Join(s.Dir, "blobs", hash[:2], hash)
}

func (s *Store) Has(f File) bool {
	st, err := os.Lstat(s.Blob(f.Hash))
	return err == nil && st.Mode().IsRegular() && st.Size() == f.Size
}

// Keep at most 256 KiB of idle scratch. A borrowed buffer belongs to a
// single copy until its last write returns. Never wait for another copy.
var hashBuffers = make(chan []byte, 8)

func copyForHash(dst io.Writer, src io.Reader, size int64) (int64, error) {
	// LimitReader also prevents os.File.WriteTo from bypassing CopyBuffer.
	in := io.LimitReader(src, size+1)
	var buf []byte
	select {
	case buf = <-hashBuffers:
	default:
		if size < 4096 {
			return io.Copy(dst, in)
		}
		buf = make([]byte, 32<<10)
	}
	n, err := io.CopyBuffer(dst, in, buf)
	select {
	case hashBuffers <- buf:
	default:
	}
	return n, err
}

func verifiedCopy(out io.Writer, in io.Reader, f File) error {
	h := sha256.New()
	n, err := copyForHash(io.MultiWriter(out, h), in, f.Size)
	if err != nil {
		return err
	}
	var digest [2 * sha256.Size]byte
	hex.Encode(digest[:], h.Sum(nil))
	if n != f.Size || string(digest[:]) != f.Hash {
		return fmt.Errorf("%w for %q", ErrContent, f.Path)
	}
	return nil
}

// verifiedClone reflinks where supported and hashes the clone before rename.
func verifiedClone(out, in *os.File, f File) error {
	if f.Size < 64<<10 || clone(out, in) != nil {
		return verifiedCopy(out, in, f)
	}
	return verifiedCopy(io.Discard, out, f)
}

// Atomic stages bytes beside their destination, so renames don't cross mounts.
func Atomic(path string, mode fs.FileMode, write func(io.Writer) error) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	out, err := os.CreateTemp(dir, ".gust-*")
	if err != nil {
		return err
	}
	defer os.Remove(out.Name())
	err = write(out)
	if err == nil {
		err = out.Chmod(mode)
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(out.Name(), path)
}

func (s *Store) Put(f File, in io.Reader) error {
	return s.PutChecked(f, in, nil)
}

// PutChecked runs check after verifying the staged blob and before publishing
// it. Callers must handle earlier failures where check never runs.
func (s *Store) PutChecked(f File, in io.Reader, check func() error) error {
	if err := Validate([]File{f}); err != nil {
		return err
	}
	return Atomic(s.Blob(f.Hash), 0600, func(w io.Writer) error {
		if err := verifiedCopy(w, in, f); err != nil || check == nil {
			return err
		}
		return check()
	})
}

func (s *Store) Import(f File, path string) error {
	in, err := os.Open(path)
	if err != nil {
		return err
	}
	defer in.Close()
	return s.Put(f, in)
}

// Install verifies blobs before exposing them, evicting corrupt blobs for refetch.
func (s *Store) Install(f File, dest string) error {
	if err := Validate([]File{f}); err != nil {
		return err
	}
	path := s.Blob(f.Hash)
	in, err := os.Open(path)
	if err != nil {
		return err
	}
	defer in.Close()
	return Atomic(dest, f.Mode(), func(w io.Writer) error {
		err := verifiedClone(w.(*os.File), in, f)
		if errors.Is(err, ErrContent) {
			_ = os.Remove(path)
		}
		return err
	})
}

// Stage materializes a validated manifest into a fresh digest directory (never a user path).
func (s *Store) Stage(files []File, dest string) error {
	if err := Validate(files); err != nil {
		return err
	}
	parent := filepath.Dir(dest)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(parent, ".gust-work-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	for _, f := range files {
		if err := s.Install(f, filepath.Join(tmp, f.Path)); err != nil {
			return err
		}
	}
	if err := os.Rename(tmp, dest); err == nil {
		return nil
	}
	// Preserve unrelated files in existing digest dirs; refuse symlinks on output paths.
	root, err := os.OpenRoot(parent)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, f := range files {
		path := filepath.Join(filepath.Base(dest), f.Path)
		if err := root.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		if err := root.Rename(filepath.Join(filepath.Base(tmp), f.Path), path); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) Capture(dir string) ([]File, error) {
	return s.CaptureFiltered(dir, nil)
}

func (s *Store) CaptureFiltered(dir string, skip func(rel string) bool) ([]File, error) {
	var files []File
	remaining := int64(MaxBytes)
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() || len(files) >= MaxFiles {
			return errors.New("unexpected compiler output")
		}
		name, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		rel := filepath.ToSlash(name)
		if skip != nil && skip(rel) {
			return nil
		}
		f, err := s.captureFile(path, rel, remaining)
		if err != nil {
			return err
		}
		remaining -= f.Size
		files = append(files, f)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return files, Validate(files)
}

func (s *Store) Save(key string, result Result) error {
	if !ValidHash(key) {
		return errors.New("invalid action key")
	}
	if err := Validate(result.Files); err != nil {
		return err
	}
	payload, err := json.Marshal(result)
	if err != nil {
		return err
	}
	if len(payload) > MaxRecord {
		return errors.New("action record too large")
	}
	return Atomic(filepath.Join(s.Dir, "actions", key[:2], key), 0600, func(w io.Writer) error {
		h := sha256.New()
		h.Write([]byte(key))
		h.Write(payload)
		_, err := w.Write(h.Sum(nil))
		if err == nil {
			_, err = w.Write(payload)
		}
		return err
	})
}

// Lookup returns a record whose outputs exist (contents verified on install).
func (s *Store) Lookup(key string) (Result, bool) {
	result, err := s.ReadAction(key)
	if err != nil {
		return Result{}, false
	}
	for _, f := range result.Files {
		if !s.Has(f) {
			return Result{}, false
		}
	}
	return result, true
}

// ReadAction checks the record only. Callers must verify every referenced
// blob. Unlike Lookup it distinguishes missing or corrupt data from I/O errors.
func (s *Store) ReadAction(key string) (Result, error) {
	if !ValidHash(key) {
		return Result{}, errors.New("invalid action key")
	}
	file, err := os.OpenFile(filepath.Join(s.Dir, "actions", key[:2], key), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return Result{}, err
	}
	return checkedRecord(file, key)
}

func readRecord(file *os.File, key string) (Result, bool) {
	r, err := checkedRecord(file, key)
	return r, err == nil
}

func checkedRecord(file *os.File, key string) (Result, error) {
	defer file.Close()
	st, err := file.Stat()
	if err != nil {
		return Result{}, err
	}
	if !st.Mode().IsRegular() {
		var probe [1]byte
		_, err := file.Read(probe[:])
		if err == nil {
			err = ErrContent
		}
		return Result{}, err
	}
	size := st.Size()
	if size < sha256.Size || size > MaxRecord+sha256.Size {
		return Result{}, ErrContent
	}
	buf := make([]byte, size+1)
	n, err := io.ReadFull(file, buf)
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		err = nil
	}
	if err != nil {
		return Result{}, err
	}
	b := buf[:n]
	if int64(len(b)) != size {
		return Result{}, ErrContent
	}
	hash, payload := b[:sha256.Size], b[sha256.Size:]
	h := sha256.New()
	h.Write([]byte(key))
	h.Write(payload)
	var result Result
	if !bytes.Equal(hash, h.Sum(nil)) || json.Unmarshal(payload, &result) != nil || Validate(result.Files) != nil {
		return Result{}, ErrContent
	}
	return result, nil
}

// Touch updates action mtime for LRU pruning (errors affect eviction order only).
func (s *Store) Touch(key string) {
	if !ValidHash(key) {
		return
	}
	path := filepath.Join(s.Dir, "actions", key[:2], key)
	now := time.Now()
	if st, err := os.Lstat(path); err == nil && now.Sub(st.ModTime()) > touchAfter {
		_ = os.Chtimes(path, now, now)
	}
}
