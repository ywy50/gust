package fleet

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"gust/internal/store"
)

// A keeper process parks verified worker pipe FDs between builds over a private
// Unix socket without proxying data; unreturned streams close so interrupted
// builds cannot corrupt framing.

const (
	defaultIdle  = 10 * time.Minute
	maxIdle      = 24 * time.Hour
	renewTimeout = 5 * time.Second
	// Linux and macOS limit a socket path to 108 and 104 bytes.
	maxSocketPath = 100
)

// Link describes one stream held open between builds.
type Link struct {
	Worker string    `json:"worker"`
	Via    string    `json:"via,omitempty"`
	InUse  bool      `json:"in_use"`
	Opened time.Time `json:"opened"`
	Used   time.Time `json:"used"`
}

type keepRequest struct {
	Op      string // lease, park, release, list, list-route or stop
	Key     string
	Route   string
	Workers []string // one, or all that a relay holds
	Via     string
	Idle    time.Duration
}

type keepReply struct {
	OK    bool
	Links []Link
}

func parseIdle(text string) (time.Duration, error) {
	switch text {
	case "":
		return defaultIdle, nil
	case "off", "0":
		return 0, nil
	}
	d, err := time.ParseDuration(text)
	if err != nil || d < time.Second || d > maxIdle {
		return 0, errors.New("GUST_KEEPALIVE must be off or a duration from 1s to 24h")
	}
	return d, nil
}

// idleSeconds rounds a keepalive up so the relay, which stores whole seconds,
// never expires a session before the requested idle time.
func idleSeconds(d time.Duration) int64 {
	if d <= 0 {
		return 0
	}
	return int64((d + time.Second - 1) / time.Second)
}

// A gateway's SSH command alone cannot identify the provider behind it.
func (c Config) keepRoute() string {
	provider := strings.Fields(c.provider())
	if c.provider() == sortieProvider {
		provider = append(provider, cmp.Or(c.Sortie, sortieProvider))
	}
	return store.Sum([]byte(c.Via + "\x00" + strings.Join(provider, "\x00")))
}

// linkKey includes the remote command and worker binary, independent of toolchain.
func (c Config) linkKey(cmd *exec.Cmd) string {
	return store.Sum([]byte(c.keepRoute() + "\x00" + cmd.Path + "\x00" + strings.Join(cmd.Args, "\x00")))
}

// keepDir returns a directory only this user can enter.
func keepDir() (string, error) {
	base := os.Getenv("XDG_RUNTIME_DIR")
	name := "gust"
	if !filepath.IsAbs(base) {
		base, name = os.TempDir(), fmt.Sprintf("gust-%d", os.Getuid())
	}
	dir := filepath.Join(base, name)
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	owner, ok := st.Sys().(*syscall.Stat_t)
	if !ok || !st.IsDir() || int(owner.Uid) != os.Getuid() || st.Mode().Perm()&0077 != 0 {
		return "", fmt.Errorf("%s is not a private directory", dir)
	}
	if len(socketPath(dir)) > maxSocketPath {
		return "", errors.New("the runtime directory path is too long for a socket")
	}
	return dir, nil
}

func socketPath(dir string) string { return filepath.Join(dir, "keep2.sock") }

func writeMessage(c *net.UnixConn, value any, files ...*os.File) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	var rights []byte
	if len(files) > 0 {
		var fds []int
		// Fd would switch a pipe to blocking mode and disable deadlines.
		for _, f := range files {
			raw, err := f.SyscallConn()
			if err != nil {
				return err
			}
			if err := raw.Control(func(fd uintptr) { fds = append(fds, int(fd)) }); err != nil {
				return err
			}
		}
		rights = syscall.UnixRights(fds...)
	}
	_, _, err = c.WriteMsgUnix(append(data, '\n'), rights, nil)
	return err
}

func readMessage(c *net.UnixConn, value any) ([]*os.File, error) {
	var data []byte
	var files []*os.File
	fail := func(err error) ([]*os.File, error) {
		closeAll(files)
		return nil, err
	}
	buf, oob := make([]byte, 16<<10), make([]byte, 128)
	for !bytes.HasSuffix(data, []byte("\n")) {
		n, on, _, _, err := c.ReadMsgUnix(buf, oob)
		if on > 0 {
			messages, parseErr := syscall.ParseSocketControlMessage(oob[:on])
			if parseErr != nil {
				return fail(parseErr)
			}
			for _, m := range messages {
				fds, parseErr := syscall.ParseUnixRights(&m)
				if parseErr != nil {
					return fail(parseErr)
				}
				for _, fd := range fds {
					syscall.CloseOnExec(fd)
					if err := syscall.SetNonblock(fd, true); err != nil {
						syscall.Close(fd)
						return fail(err)
					}
					files = append(files, os.NewFile(uintptr(fd), "worker stream"))
					if len(files) > 3 {
						return fail(errors.New("invalid keeper message"))
					}
				}
			}
		}
		if err != nil {
			return fail(err)
		}
		data = append(data, buf[:n]...)
		if n == 0 || len(data) > 1<<20 {
			return fail(errors.New("invalid keeper message"))
		}
	}
	if err := json.Unmarshal(data, value); err != nil {
		return fail(err)
	}
	return files, nil
}

func closeAll(files []*os.File) {
	for _, f := range files {
		f.Close()
	}
}

func dialKeeper() (*net.UnixConn, error) {
	dir, err := keepDir()
	if err != nil {
		return nil, err
	}
	c, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: socketPath(dir), Net: "unix"})
	if err != nil {
		return nil, err
	}
	// The keeper answers from memory. Never let it delay a build.
	return c, c.SetDeadline(time.Now().Add(2 * time.Second))
}

func ask(c *net.UnixConn, r keepRequest, files ...*os.File) (keepReply, []*os.File, error) {
	var reply keepReply
	if err := writeMessage(c, r, files...); err != nil {
		return reply, nil, err
	}
	got, err := readMessage(c, &reply)
	return reply, got, err
}

// lease takes a kept stream from the keeper, or returns nil.
func lease(key string) *transport {
	c, err := dialKeeper()
	if err != nil {
		return nil
	}
	reply, files, err := ask(c, keepRequest{Op: "lease", Key: key})
	if err != nil || !reply.OK || len(files) != 3 {
		closeAll(files)
		c.Close()
		return nil
	}
	_ = c.SetDeadline(time.Time{})
	t := &transport{key: key, in: files[0], out: files[1], files: files, lease: c}
	t.cancel = func() { closeAll(files); c.Close() }
	return t
}

// KeeperCommand is set only by the real gust binary (prevents go test binaries
// from recursively re-executing themselves on __keep).
var KeeperCommand string

// startKeeper is a variable so tests can run a keeper in their own process.
var startKeeper = func(dir string) error {
	if KeeperCommand == "" {
		return errors.New("this program cannot keep sessions")
	}
	cmd := exec.Command(KeeperCommand, "__keep", dir)
	cmd.Dir = "/"
	cmd.Env = []string{}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	// Reap the keeper if it exits while this build is still running.
	go func() { _ = cmd.Wait() }()
	return nil
}

// hand gives the descriptors of a connection to the keeper.
func (t *transport) hand(workers []string, config Config) bool {
	if t.lease != nil {
		_ = t.lease.SetDeadline(time.Now().Add(2 * time.Second))
		reply, _, err := ask(t.lease, keepRequest{Op: "release", Workers: workers, Idle: config.Idle})
		t.once.Do(t.cancel) // The keeper has its own copies of the pipes.
		return err == nil && reply.OK
	}
	select {
	case <-t.done:
		return false
	default:
	}
	c, err := dialKeeper()
	if err != nil {
		dir, dirErr := keepDir()
		if dirErr != nil || startKeeper(dir) != nil {
			return false
		}
		for range 100 {
			if c, err = dialKeeper(); err == nil {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if err != nil {
			return false
		}
	}
	defer c.Close()
	reply, _, err := ask(c, keepRequest{Op: "park", Key: t.key, Route: config.keepRoute(), Workers: workers, Via: config.Via, Idle: config.Idle}, t.files...)
	if err != nil || !reply.OK {
		return false
	}
	// Outlives this build; exits when keeper closes the last stdin FD.
	t.once.Do(func() { closeAll(t.files) })
	return true
}

// Links lists kept streams. A keeper that is not running holds none.
func Links() []Link {
	return keptLinks(keepRequest{Op: "list"})
}

// KeptWorkers maps names on this route to whether a lease is active.
// Older keepers cannot filter by route and ignore the new operation.
func (c Config) KeptWorkers() map[string]bool {
	busy := make(map[string]bool)
	for _, l := range keptLinks(keepRequest{Op: "list-route", Route: c.keepRoute()}) {
		busy[l.Worker] = busy[l.Worker] || l.InUse
	}
	return busy
}

func keptLinks(request keepRequest) []Link {
	c, err := dialKeeper()
	if err != nil {
		return nil
	}
	defer c.Close()
	reply, _, _ := ask(c, request)
	return reply.Links
}

// Disconnect closes kept streams (in-flight builds finish normally; VMs keep running).
func Disconnect() (int, error) {
	c, err := dialKeeper()
	if err != nil {
		return 0, nil
	}
	defer c.Close()
	reply, _, err := ask(c, keepRequest{Op: "stop"})
	return len(reply.Links), err
}

type kept struct {
	Link
	route   string
	workers []string
	files   []*os.File
	timer   *time.Timer
}

func validNames(names []string) bool {
	return len(names) > 0 && !slices.ContainsFunc(names, func(s string) bool { return !machinePattern.MatchString(s) })
}

type keeper struct {
	mu     sync.Mutex
	links  map[string]*kept
	ln     net.Listener
	quit   sync.Once
	closed bool
}

// Keep serves one private directory until its last stream expires.
func Keep(dir string) error {
	lock, err := os.OpenFile(filepath.Join(dir, "keep2.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	for {
		err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil // Another build started one first.
		}
		return err
	}
	path := socketPath(dir)
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	k := &keeper{links: map[string]*kept{}, ln: ln}
	time.AfterFunc(5*time.Second, k.stopIfEmpty)
	for {
		c, err := ln.Accept()
		if err != nil {
			k.clear()
			return nil
		}
		go k.serve(c.(*net.UnixConn))
	}
}

func (k *keeper) clear() []Link {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.closed = true
	links := k.list("")
	for key, l := range k.links {
		if !l.InUse {
			k.drop(key)
		}
	}
	return links
}

func (k *keeper) stopIfEmpty() {
	k.mu.Lock()
	defer k.mu.Unlock()
	if len(k.links) == 0 {
		k.quit.Do(func() { k.ln.Close() })
	}
}

// The caller holds mu for list, drop and idle.
func (k *keeper) list(route string) []Link {
	links := make([]Link, 0, len(k.links))
	for _, l := range k.links {
		if route != "" && route != l.route {
			continue
		}
		for _, name := range l.workers {
			link := l.Link
			link.Worker = name
			links = append(links, link)
		}
	}
	return links
}

func (k *keeper) drop(key string) {
	if l := k.links[key]; l != nil {
		if l.timer != nil {
			l.timer.Stop()
		}
		closeAll(l.files)
		delete(k.links, key)
	}
}

func (k *keeper) idle(key string, l *kept, limit time.Duration) {
	l.InUse, l.Used = false, time.Now()
	l.timer = time.AfterFunc(min(max(limit, time.Second), maxIdle), func() {
		k.mu.Lock()
		if k.links[key] == l && !l.InUse {
			k.drop(key)
		}
		k.mu.Unlock()
		k.stopIfEmpty()
	})
}

func (k *keeper) serve(c *net.UnixConn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	var r keepRequest
	files, err := readMessage(c, &r)
	if err != nil {
		return
	}
	switch r.Op {
	case "list", "list-route":
		k.mu.Lock()
		links := k.list(r.Route)
		k.mu.Unlock()
		_ = writeMessage(c, keepReply{OK: true, Links: links})
	case "stop":
		// Closing the listener ends the process, so answer first.
		_ = writeMessage(c, keepReply{OK: true, Links: k.clear()})
		k.quit.Do(func() { k.ln.Close() })
	case "park":
		k.mu.Lock()
		ok := !k.closed && k.links[r.Key] == nil && len(files) == 3 && store.ValidHash(r.Key) && validNames(r.Workers)
		if ok {
			l := &kept{Link: Link{Via: r.Via, Opened: time.Now()}, route: r.Route, workers: r.Workers, files: files}
			k.links[r.Key] = l
			k.idle(r.Key, l, r.Idle)
			files = nil
		}
		k.mu.Unlock()
		_ = writeMessage(c, keepReply{OK: ok})
	case "lease":
		k.lease(c, r.Key)
	}
	closeAll(files)
}

func (k *keeper) lease(c *net.UnixConn, key string) {
	k.mu.Lock()
	l := k.links[key]
	if l == nil || l.InUse {
		k.mu.Unlock()
		_ = writeMessage(c, keepReply{})
		return
	}
	l.InUse = true
	l.timer.Stop()
	k.mu.Unlock()
	var r keepRequest
	err := writeMessage(c, keepReply{OK: true}, l.files...)
	if err == nil {
		// The build may run for hours. Its exit closes this socket.
		_ = c.SetDeadline(time.Time{})
		var extra []*os.File
		extra, err = readMessage(c, &r)
		closeAll(extra)
	}
	k.mu.Lock()
	ok := err == nil && r.Op == "release" && k.links[key] == l && validNames(r.Workers) && !k.closed
	if ok {
		l.workers = r.Workers
		k.idle(key, l, r.Idle)
	} else if k.links[key] == l {
		k.drop(key)
	}
	k.mu.Unlock()
	k.stopIfEmpty()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	_ = writeMessage(c, keepReply{OK: ok})
}
