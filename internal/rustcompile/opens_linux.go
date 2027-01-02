package rustcompile

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// openWatch reports files that any process opens. The kernel queues a report
// inside the open call, so none is missing once the processes have ended.
type openWatch struct {
	file  *os.File
	fd    int
	dirs  map[int32]string
	names map[string]string
	found chan string
}

func watchOpens(names map[string]string) (*openWatch, error) {
	fd, err := syscall.InotifyInit1(syscall.IN_CLOEXEC | syscall.IN_NONBLOCK)
	if err != nil {
		return nil, err
	}
	w := &openWatch{file: os.NewFile(uintptr(fd), "inotify"), fd: fd, dirs: map[int32]string{}, names: names}
	watched := map[string]bool{}
	var probe string
	for path := range names {
		probe = path
		dir := filepath.Dir(path)
		if watched[dir] {
			continue
		}
		watched[dir] = true
		wd, err := syscall.InotifyAddWatch(fd, dir, syscall.IN_OPEN|syscall.IN_ONLYDIR)
		if err != nil {
			w.close()
			return nil, err
		}
		w.dirs[int32(wd)] = dir
	}
	// Some file systems might not report. Trust none without a test.
	f, err := os.Open(probe)
	if err == nil {
		f.Close()
		if w.drain() == "" {
			err = errors.New("no report for an opened file")
		}
	}
	if err != nil {
		w.close()
		return nil, err
	}
	return w, nil
}

func (w *openWatch) close() { w.file.Close() }

// until returns a context that ends at the first opened file.
func (w *openWatch) until(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	w.found = make(chan string, 1)
	go func() {
		buf := make([]byte, 64<<10)
		for {
			n, err := w.file.Read(buf)
			if err != nil {
				w.found <- w.drain()
				return
			}
			if name := w.opened(buf[:n]); name != "" {
				cancel()
				w.found <- name
				return
			}
		}
	}()
	return ctx, cancel
}

// result names an opened file after the processes have ended.
func (w *openWatch) result() string {
	_ = w.file.SetReadDeadline(time.Unix(1, 0))
	return <-w.found
}

// drain reads the reports that are already queued.
func (w *openWatch) drain() string {
	buf := make([]byte, 64<<10)
	for {
		n, err := syscall.Read(w.fd, buf)
		if err == syscall.EINTR {
			continue
		}
		if err == syscall.EAGAIN {
			return ""
		}
		if err != nil || n <= 0 {
			return "an unknown file"
		}
		if name := w.opened(buf[:n]); name != "" {
			return name
		}
	}
}

func (w *openWatch) opened(events []byte) string {
	for len(events) >= syscall.SizeofInotifyEvent {
		wd, mask := int32(binary.NativeEndian.Uint32(events)), binary.NativeEndian.Uint32(events[4:])
		end := syscall.SizeofInotifyEvent + int(binary.NativeEndian.Uint32(events[12:]))
		if end > len(events) {
			return "an unknown file"
		}
		name := strings.TrimRight(string(events[syscall.SizeofInotifyEvent:end]), "\x00")
		events = events[end:]
		if mask&syscall.IN_ISDIR != 0 {
			continue // listing a folder gives true answers
		}
		if mask&syscall.IN_OPEN == 0 {
			return "an unknown file" // reports were lost
		}
		if name, ok := w.names[filepath.Join(w.dirs[wd], name)]; ok {
			return name
		}
	}
	return ""
}
