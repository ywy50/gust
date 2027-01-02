package kept

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

type message struct {
	Op string // update, list or stop
	Request
}

// answer is sent for an update, either with an error or with its result.
type answer struct {
	Error string
	Busy  bool
	Update
}

// Lease is exclusive use of a compiler. Close without Accept stops it.
type Lease struct {
	Update
	conn net.Conn
}

// Accept returns the compiler for the next build.
func (l *Lease) Accept() {
	_, _ = l.conn.Write([]byte{1})
	// Wait until the keeper has it back, so that the next build finds it idle.
	_ = l.conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _ = l.conn.Read(make([]byte, 1))
}

func (l *Lease) Close() { l.conn.Close() }

// openDir returns the keeper's directory. An open directory also gives a
// socket path of any length a short name.
func openDir(cache string, create bool) (*os.File, error) {
	path := filepath.Join(cache, "compilers")
	if create {
		if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	}
	dir, err := os.OpenFile(path, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	info, err := dir.Stat()
	if err == nil && (int(info.Sys().(*syscall.Stat_t).Uid) != os.Getuid() || info.Mode().Perm()&0077 != 0) {
		err = fmt.Errorf("%s is not a private directory", path)
	}
	if err != nil {
		dir.Close()
		return nil, err
	}
	return dir, nil
}

func inDir(dir *os.File, name string) string {
	return fmt.Sprintf("/proc/self/fd/%d/%s", dir.Fd(), name)
}

func dial(cache string, create bool) (net.Conn, error) {
	dir, err := openDir(cache, create)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return net.Dial("unix", inDir(dir, "socket"))
}

// env is what the keeper inherits. Each build sends its compiler's own.
var env = []string{}

func launch(cache string) error {
	if Command == "" {
		return errors.New("this program cannot keep compilers")
	}
	cmd := exec.Command(Command, "__keep-zig", cache)
	cmd.Dir, cmd.Env = "/", env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func connect(cache string) (net.Conn, error) {
	if c, err := dial(cache, true); err == nil {
		return c, nil
	}
	if err := launch(cache); err != nil {
		return nil, err
	}
	var c net.Conn
	err := errors.New("the keeper did not start")
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if c, err = dial(cache, true); err == nil {
			return c, nil
		}
	}
	return nil, err
}

// Ask updates the compiler for r, starting it if necessary. Cancelling
// ctx abandons the update.
func Ask(ctx context.Context, cache string, r Request) (*Lease, error) {
	conn, err := connect(cache)
	if err != nil {
		return nil, err
	}
	l := &Lease{conn: conn}
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			conn.Close()
		case <-done:
		}
	}()
	if err := json.NewEncoder(conn).Encode(message{"update", r}); err != nil {
		conn.Close()
		return nil, err
	}
	var a answer
	if err := json.NewDecoder(conn).Decode(&a); err != nil {
		conn.Close()
		return nil, fmt.Errorf("the keeper stopped: %w", err)
	}
	if a.Error != "" {
		conn.Close()
		if a.Busy {
			return nil, ErrBusy
		}
		return nil, errors.New(a.Error)
	}
	l.Update = a.Update
	return l, nil
}

func query(cache, op string) ([]Compiler, error) {
	c, err := dial(cache, false)
	if err != nil {
		return nil, nil // No keeper, so no compilers.
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	if err := json.NewEncoder(c).Encode(message{Op: op}); err != nil {
		return nil, err
	}
	var list []Compiler
	return list, json.NewDecoder(c).Decode(&list)
}

// List returns the kept compilers of one Gust cache directory.
func List(cache string) ([]Compiler, error) { return query(cache, "list") }

// Stop kills them, including one that a build is using.
func Stop(cache string) (int, error) {
	list, err := query(cache, "stop")
	return len(list), err
}
