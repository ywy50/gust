package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"gust/internal/fleet"
	"gust/scripts/internal/zigcheck"
)

// Persistent streams make worker language comparisons independent of the
// time to boot a session and upload an executable. The same local pipe bridge
// is used by both coordinators. It never serves a production checkout.
type link struct {
	ln     net.Listener
	input  io.WriteCloser
	output *bufio.Reader
	cmd    *exec.Cmd
	cancel context.CancelFunc
	done   chan error
}

func (l *link) exchange(request []byte) ([]byte, error) {
	if len(request) > 16<<20+32 {
		return nil, errors.New("invalid request length")
	}
	if err := binary.Write(l.input, binary.LittleEndian, uint32(len(request))); err != nil {
		return nil, err
	}
	if _, err := l.input.Write(request); err != nil {
		return nil, err
	}
	return frame(l.output)
}

func frame(in io.Reader) ([]byte, error) {
	var n uint32
	if err := binary.Read(in, binary.LittleEndian, &n); err != nil {
		return nil, err
	}
	if n < 1 || n > 64<<20 {
		return nil, errors.New("invalid frame length")
	}
	b := make([]byte, n)
	_, err := io.ReadFull(in, b)
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return b, err
}

func forward(in io.Reader, out io.Writer, fetch func([]byte) ([]byte, error)) error {
	for {
		b, err := frame(in)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		ans, err := fetch(b)
		if err != nil {
			return err
		}
		if err := binary.Write(out, binary.LittleEndian, uint32(len(ans))); err != nil {
			return err
		}
		if _, err := out.Write(ans); err != nil {
			return err
		}
	}
}

func bridge(path, index string) error {
	i, err := strconv.ParseUint(index, 10, 5)
	if err != nil {
		return err
	}
	c, err := net.DialTimeout("unix", fmt.Sprintf("%s%d", path, i), 10*time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	if err := c.SetDeadline(time.Now().Add(90 * time.Second)); err != nil {
		return err
	}
	return forward(os.Stdin, os.Stdout, func(b []byte) ([]byte, error) {
		if err := binary.Write(c, binary.LittleEndian, uint32(len(b))); err != nil {
			return nil, err
		}
		if _, err := c.Write(b); err != nil {
			return nil, err
		}
		return frame(c)
	})
}

func (l *link) serve() {
	for {
		c, err := l.ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				err = nil
			}
			l.done <- err
			return
		}
		err = forward(c, c, l.exchange)
		c.Close()
		if err != nil {
			l.ln.Close()
			l.done <- err
			return
		}
	}
}

func (l *link) close() error {
	if l == nil {
		return nil
	}
	l.ln.Close()
	l.input.Close()
	timeout := time.AfterFunc(8*time.Second, l.cancel)
	defer timeout.Stop()
	defer l.cancel()
	err := <-l.done
	return errors.Join(err, l.cmd.Wait())
}

func startLink(ctx context.Context, cfg fleet.Config, name, path, exe string, i int, jobs []job) (*link, error) {
	data, err := os.ReadFile(exe)
	if err != nil {
		return nil, err
	}
	if home := os.Getenv("HOME"); len(home) > 1 && bytes.Contains(data, []byte(home+"/")) {
		return nil, errors.New("build benchmark programs with -trimpath")
	}
	var zipped bytes.Buffer
	z := gzip.NewWriter(&zipped)
	if _, err := z.Write(data); err != nil {
		return nil, err
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	body := fmt.Sprintf(`set -eu
umask 077
d=$(mktemp -d)
trap "rm -r \"$d\"" EXIT
cd "$d"
head -c %d | gzip -d > engine
echo "%x  engine" | sha256sum -c - >/dev/null
chmod 700 engine
mkdir cache
unset DISPLAY WAYLAND_DISPLAY WAYLAND_SOCKET DBUS_SESSION_BUS_ADDRESS XAUTHORITY
export PATH="$HOME/.cache/gust/worker/tools/0.17.1:$PATH"
test "$(zig version)" = 0.17.1
echo READY
./engine worker "$d/cache" %d`, zipped.Len(), sha256.Sum256(data), i)
	child, cancel := context.WithCancel(ctx)
	cmd, err := cfg.Exec(child, name, body)
	if err != nil {
		cancel()
		return nil, err
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		_ = in.Close()
		if stdin, ok := cmd.Stdin.(io.Closer); ok {
			_ = stdin.Close()
		}
		cancel()
		return nil, err
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, err
	}
	success := false
	defer func() {
		if !success {
			cancel()
			_ = cmd.Wait()
		}
	}()
	deadline := time.AfterFunc(2*time.Minute, cancel)
	defer deadline.Stop()
	if _, err := io.Copy(in, &zipped); err != nil {
		return nil, err
	}
	l := &link{cmd: cmd, input: in, output: bufio.NewReader(out), cancel: cancel, done: make(chan error, 1)}
	if b, err := l.output.ReadSlice('\n'); err != nil || string(b) != "READY\n" {
		return nil, fmt.Errorf("startup for %s failed: %q %v", name, b, err)
	}
	for n, j := range jobs {
		_, src := source(n, false)
		key := sha256.Sum256(src)
		reply, err := l.exchange(append(key[:], src...))
		if err != nil {
			return nil, err
		}
		if len(reply) < 37 || reply[0] != 0 {
			return nil, errors.New("invalid warmup worker reply")
		}
		rec := reply[1:]
		size := int(binary.LittleEndian.Uint32(rec[32:]))
		if size >= len(rec)-36 {
			return nil, errors.New("short worker record")
		}
		if _, err := verifyRecord(rec, rec[36:36+size], j); err != nil {
			return nil, err
		}
	}
	l.ln, err = net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	go l.serve()
	success = true
	return l, nil
}

func (s *suite) openLinks(ctx context.Context) (func() error, error) {
	cfg, err := zigcheck.Enrolled()
	if err != nil {
		return nil, err
	}
	if len(cfg.Workers) != s.slots {
		return nil, fmt.Errorf("network benchmark needs exactly %d enrolled workers", s.slots)
	}
	links := make([]*link, s.slots*2)
	errs := make([]error, len(links))
	var wg sync.WaitGroup
	for i := range links {
		wg.Go(func() {
			role := []string{"G", "Z"}[i/s.slots]
			slot := i % s.slots
			path := filepath.Join(s.root, role+strconv.Itoa(slot))
			links[i], errs[i] = startLink(ctx, cfg, cfg.Workers[slot], path, s.bins[role], slot, s.jobs)
		})
	}
	wg.Wait()
	closeAll := func() error {
		for i, l := range links {
			wg.Go(func() { errs[i] = l.close() })
		}
		wg.Wait()
		return errors.Join(errs...)
	}
	if err := errors.Join(errs...); err != nil {
		_ = closeAll()
		return nil, err
	}
	s.network = true
	return closeAll, nil
}

// Each timed cold compile needs a fresh source key on every remote VM.
// Vary only a trailing comment and check the same exported machine code.
func (s *suite) fresh(v variant, round, n int) error {
	for i := range n {
		_, src := source(i, false)
		src = fmt.Appendf(src, "// %s %03d\n", v, round+1)
		s.jobs[i].key = fmt.Sprintf("%x", sha256.Sum256(src))
		if err := os.WriteFile(filepath.Join(s.project, s.jobs[i].name), src, 0600); err != nil {
			return err
		}
	}
	return nil
}
