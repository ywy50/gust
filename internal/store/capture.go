package store

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

func (s *Store) captureFile(path, name string, remaining int64) (File, error) {
	in, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return File{}, err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return File{}, err
	}
	if !info.Mode().IsRegular() || info.Size() < 0 || info.Size() > remaining {
		return File{}, errors.New("unexpected compiler output")
	}
	f := File{Path: name, Size: info.Size(), Exec: info.Mode()&0111 != 0}

	// The digest is unknown until after staging. Keep interrupted writes
	// where normal cache maintenance can find them.
	dir := filepath.Join(s.Dir, "blobs", "00")
	out, err := os.CreateTemp(dir, ".gust-*")
	if errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return File{}, err
		}
		out, err = os.CreateTemp(dir, ".gust-*")
	}
	if err != nil {
		return File{}, err
	}
	f.Hash, err = captureDigest(out, in, f.Size, info.Sys().(*syscall.Stat_t).Blocks)
	if err == nil {
		err = out.Chmod(0600)
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = s.publishCapture(f, out.Name(), path, StampOf(info))
	}
	if err != nil {
		os.Remove(out.Name())
		return File{}, err
	}
	return f, nil
}

func (s *Store) publishCapture(f File, path, source string, before Stamp) error {
	if after, err := os.Lstat(source); err != nil || StampOf(after) != before {
		return ErrContent
	}
	if err := Validate([]File{f}); err != nil {
		return err
	}
	dest := s.Blob(f.Hash)
	err := os.Rename(path, dest)
	if errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			return err
		}
		err = os.Rename(path, dest)
	}
	if errors.Is(err, syscall.EXDEV) {
		if err := s.Import(f, path); err != nil {
			return err
		}
		return os.Remove(path)
	}
	return err
}

type captureBuffer struct{ staged, source [16 << 10]byte }

// Keep at most 128 KiB idle. Concurrent captures never wait for scratch.
var captureBuffers = make(chan *captureBuffer, 4)

// Cloning can flush dirty data and preserve a costly layout on every
// restore. Use Linux's 512-byte block count only as a hint to avoid holes.
func preferClone(size, blocks int64) bool {
	return size >= 1<<20 && blocks >= (size+511)/512
}

// A fresh file can change without a new timestamp. Compare every staged
// byte with a second read of the source while hashing only the staged copy.
func captureDigest(out, in *os.File, size, blocks int64) (string, error) {
	var buf *captureBuffer
	select {
	case buf = <-captureBuffers:
	default:
		buf = new(captureBuffer)
	}
	defer func() {
		select {
		case captureBuffers <- buf:
		default:
		}
	}()
	if !preferClone(size, blocks) || clone(out, in) != nil {
		// Hide File.ReadFrom so neither copy_file_range nor the generic
		// fallback can bypass the supplied buffer.
		dst := struct{ io.Writer }{out}
		n, err := io.CopyBuffer(dst, io.LimitReader(in, size+1), buf.staged[:])
		if err != nil {
			return "", err
		}
		if n != size {
			return "", ErrContent
		}
	}
	return buf.compare(out, in, size)
}

func (buf *captureBuffer) compare(out, in io.ReaderAt, size int64) (string, error) {
	h := sha256.New()
	for offset := int64(0); offset < size; {
		chunk := min(size-offset, int64(len(buf.staged)))
		staged, source := buf.staged[:chunk], buf.source[:chunk]
		if _, err := out.ReadAt(staged, offset); err != nil {
			return "", err
		}
		if _, err := in.ReadAt(source, offset); err != nil {
			return "", err
		}
		if !bytes.Equal(staged, source) {
			return "", ErrContent
		}
		h.Write(staged)
		offset += chunk
	}
	if _, err := out.ReadAt(buf.staged[:1], size); err != io.EOF {
		return "", ErrContent
	}
	if _, err := in.ReadAt(buf.source[:1], size); err != io.EOF {
		return "", ErrContent
	}
	var raw [sha256.Size]byte
	return hex.EncodeToString(h.Sum(raw[:0])), nil
}
