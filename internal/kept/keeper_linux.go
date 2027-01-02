package kept

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"gust/internal/store"
)

// compiler is one running Zig. The build that set busy owns every field that
// follows it. The keeper's mutex guards the fields before it.
type compiler struct {
	key, name, project string
	pid                int
	memory             int64
	used               time.Time
	timer              *time.Timer
	busy               bool

	updates atomic.Int64
	process *os.Process
	dir     string
	stdin   io.WriteCloser
	stdout  io.ReadCloser
	head    []byte // version and configuration, sent once
	inputs  []Input
	dead    chan struct{}
}

type keeper struct {
	dir       string // absolute, for compilers
	ln        net.Listener
	mu        sync.Mutex
	compilers map[string]*compiler
	serial    int
	closed    bool
}

// Keep serves one Gust cache directory until its last compiler stops.
func Keep(cache string) error {
	dir, err := openDir(cache, true)
	if err != nil {
		return err
	}
	defer dir.Close()
	lock, err := os.OpenFile(inDir(dir, "lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	// The previous keeper may be about to exit.
	for tries := 0; ; tries++ {
		err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			return err
		}
		if tries == 100 {
			return nil // Another build started one first.
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Whatever a killed keeper left behind is useless now.
	entries, err := os.ReadDir(dir.Name())
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.Name() != "lock" {
			if err := os.RemoveAll(filepath.Join(dir.Name(), e.Name())); err != nil {
				return err
			}
		}
	}
	ln, err := net.Listen("unix", inDir(dir, "socket"))
	if err != nil {
		return err
	}
	k := &keeper{dir: dir.Name(), ln: ln, compilers: map[string]*compiler{}}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer signal.Stop(signals)
	go func() {
		<-signals
		k.stop()
	}()
	time.AfterFunc(5*time.Second, k.exitIfEmpty)
	var builds sync.WaitGroup
	for {
		c, err := ln.Accept()
		if err != nil {
			break
		}
		builds.Go(func() { k.serve(c) })
	}
	k.stop()
	builds.Wait()
	return os.RemoveAll(filepath.Join(dir.Name(), "socket"))
}

func (k *keeper) exitIfEmpty() {
	k.mu.Lock()
	defer k.mu.Unlock()
	if len(k.compilers) == 0 {
		k.closed = true
		k.ln.Close()
	}
}

// stop kills every compiler. Builds that are using one see it die.
func (k *keeper) stop() {
	k.mu.Lock()
	k.closed = true
	k.ln.Close()
	var gone []*compiler
	for _, c := range k.compilers {
		gone = append(gone, c)
	}
	clear(k.compilers)
	k.mu.Unlock()
	for _, c := range gone {
		c.kill()
	}
}

func (k *keeper) list() []Compiler {
	list := []Compiler{}
	for _, c := range k.compilers {
		list = append(list, Compiler{c.name, c.project, c.pid, c.busy, int(c.updates.Load()), c.memory, c.used})
	}
	slices.SortFunc(list, func(a, b Compiler) int { return cmp.Compare(a.PID, b.PID) })
	return list
}

func (k *keeper) serve(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	var m message
	if err := json.NewDecoder(conn).Decode(&m); err != nil {
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	reply := json.NewEncoder(conn)
	switch m.Op {
	case "list", "stop":
		k.mu.Lock()
		list := k.list()
		k.mu.Unlock()
		if m.Op == "stop" {
			k.stop()
		}
		_ = reply.Encode(list)
	case "update":
		c, u := k.lease(m.Request)
		if c == nil {
			_ = reply.Encode(u)
			return
		}
		// The build sends one byte when it accepts the result. If it goes away
		// first, the compiler's state is unknown.
		accepted := make(chan bool, 1)
		go func() {
			n, _ := conn.Read(make([]byte, 1))
			if n == 0 {
				c.kill()
			}
			accepted <- n == 1
		}()
		err := c.update(&u)
		u.OK = err == nil
		if err != nil {
			u.Reason = err.Error()
		}
		sent := reply.Encode(u) == nil
		if err != nil || !sent {
			k.drop(c)
			return
		}
		ok := false
		select {
		case ok = <-accepted:
		case <-c.dead: // stopped. The build may take long to notice.
		}
		if ok {
			k.release(c, m.Idle)
			_, _ = conn.Write([]byte{1})
		} else {
			k.drop(c)
		}
	}
}

// drop stops a compiler and forgets it.
func (k *keeper) drop(c *compiler) {
	// Forget it first, so that nobody finds a dying compiler busy.
	k.mu.Lock()
	if k.compilers[c.key] == c {
		delete(k.compilers, c.key)
	}
	k.mu.Unlock()
	c.kill()
	time.AfterFunc(time.Second, k.exitIfEmpty) // The next step may need it now.
}

// lease returns the compiler for r, marked busy. Without one, the update says why.
func (k *keeper) lease(r Request) (*compiler, Update) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.closed {
		return nil, Update{Reason: "the keeper is stopping"}
	}
	if !store.ValidHash(r.Key) || len(r.Args) == 0 {
		return nil, Update{Reason: "invalid request"}
	}
	why := "no compiler was running"
	if c := k.compilers[r.Key]; c != nil {
		if c.busy {
			return nil, Update{Busy: true}
		}
		c.timer.Stop()
		why = restart(c.inputs, r.Inputs)
		select {
		case <-c.dead:
			why = "the kept compiler had exited"
		default:
		}
		if why == "" {
			c.busy, c.inputs = true, r.Inputs
			return c, Update{}
		}
		delete(k.compilers, r.Key)
		c.kill()
	}
	for len(k.compilers) >= maxCompilers {
		if !k.evict(r.Since) {
			return nil, Update{Reason: fmt.Sprintf("%d compilers are already kept", maxCompilers)}
		}
	}
	k.serial++
	c, err := start(filepath.Join(k.dir, strconv.Itoa(k.serial)), r)
	if err != nil {
		return nil, Update{Reason: err.Error()}
	}
	k.compilers[r.Key] = c
	return c, Update{Started: true, Reason: why}
}

// evict stops the compiler unused for longest, if no build needed it since.
func (k *keeper) evict(since time.Time) bool {
	var oldest *compiler
	for _, c := range k.compilers {
		if !c.busy && c.used.Before(since) && (oldest == nil || c.used.Before(oldest.used)) {
			oldest = c
		}
	}
	if oldest == nil {
		return false
	}
	oldest.timer.Stop()
	delete(k.compilers, oldest.key)
	oldest.kill()
	return true
}

func (k *keeper) release(c *compiler, idle time.Duration) {
	memory := residentMemory(c.pid)
	unlocked := c.unlock() == nil
	k.mu.Lock()
	c.busy, c.used, c.memory = false, time.Now(), memory
	total := func() (n int64) {
		for _, c := range k.compilers {
			n += c.memory
		}
		return n
	}
	keep := k.compilers[c.key] == c && memory > 0 && unlocked
	for keep && total() > maxMemory {
		if !k.evict(c.used) {
			keep = false
		}
	}
	if keep {
		c.timer = time.AfterFunc(min(max(idle, time.Second), maxIdle), func() {
			k.mu.Lock()
			// A build can have taken and returned it while this was waiting.
			expired := k.compilers[c.key] == c && !c.busy && time.Since(c.used) >= min(max(idle, time.Second), maxIdle)
			if expired {
				delete(k.compilers, c.key)
			}
			k.mu.Unlock()
			if expired {
				c.kill()
				k.exitIfEmpty()
			}
		})
	}
	k.mu.Unlock()
	if !keep {
		k.drop(c)
	}
}

func start(dir string, r Request) (*compiler, error) {
	if err := os.Mkdir(dir, 0700); err != nil {
		return nil, err
	}
	log, err := os.OpenFile(filepath.Join(dir, "log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return nil, err
	}
	defer log.Close()
	args := append(slices.Clone(r.Args[1:]), "-fincremental", "--cache-dir", dir, "--listen=-")
	cmd := exec.Command(r.Args[0], args...)
	cmd.Dir, cmd.Env, cmd.Stderr = r.Dir, r.Env, log
	// Linux kills the compiler if the keeper dies.
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	c := &compiler{key: r.Key, project: r.Dir, busy: true, dir: dir, inputs: r.Inputs, dead: make(chan struct{})}
	if i := slices.Index(r.Args, "--name"); i >= 0 && i+1 < len(r.Args) {
		c.name = r.Args[i+1]
	}
	if c.stdin, err = cmd.StdinPipe(); err != nil {
		return nil, err
	}
	// Wait would close a StdoutPipe under a reader.
	out, in, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	c.stdout, cmd.Stdout = out, in
	started := make(chan error)
	go func() {
		// The death signal follows the thread that started the compiler, so
		// this thread stays until the compiler is gone.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		err := cmd.Start()
		in.Close()
		started <- err
		if err == nil {
			_ = cmd.Wait()
			out.Close()
			_ = os.RemoveAll(dir)
			close(c.dead)
		}
	}()
	if err := <-started; err != nil {
		out.Close()
		_ = os.RemoveAll(dir)
		return nil, err
	}
	c.process, c.pid = cmd.Process, cmd.Process.Pid
	return c, nil
}

// kill returns when the compiler and its directory are gone.
func (c *compiler) kill() {
	_ = c.process.Kill()
	<-c.dead
}

var updateMessage = [8]byte{1}

// update runs one update and collects a conversation that looks like a new
// compiler's. The caller interprets everything but the frames.
func (c *compiler) update(u *Update) error {
	u.Dir, u.PID = c.dir, c.pid
	died := func(err error) error {
		log, _ := os.ReadFile(filepath.Join(c.dir, "log"))
		return fmt.Errorf("the kept compiler failed: %w: %.300s", err, log)
	}
	if _, err := c.stdin.Write(updateMessage[:]); err != nil {
		return died(err)
	}
	var reply bytes.Buffer
	reply.Write(c.head)
	for {
		at := reply.Len()
		if _, err := io.CopyN(&reply, c.stdout, 8); err != nil {
			return died(err)
		}
		tag := binary.LittleEndian.Uint32(reply.Bytes()[at:])
		size := binary.LittleEndian.Uint32(reply.Bytes()[at+4:])
		if int64(reply.Len())+int64(size) > maxReply {
			return died(errors.New("the answer is too long"))
		}
		if _, err := io.CopyN(&reply, c.stdout, int64(size)); err != nil {
			return died(err)
		}
		switch tag {
		case 0, 13: // version and configuration
			c.head = bytes.Clone(reply.Bytes())
		case 1: // errors, or none. This ends every update.
			log, err := os.ReadFile(filepath.Join(c.dir, "log"))
			if err != nil {
				return died(err)
			}
			u.Updates, u.Log, u.Reply = int(c.updates.Add(1)), string(log), reply.Bytes()
			return nil
		}
	}
}

func residentMemory(pid int) int64 {
	data, _ := os.ReadFile(fmt.Sprintf("/proc/%d/statm", pid))
	fields := strings.Fields(string(data))
	if len(fields) < 2 {
		return 0
	}
	pages, _ := strconv.ParseInt(fields[1], 10, 64)
	return pages * int64(os.Getpagesize())
}

const pidfdGetfd = 438 // on every architecture

// unlock releases the file locks of an idle compiler. Zig keeps a shared lock
// on its runtime library's cache entry until it exits, although it has linked
// the library for good. Another Zig that wants to refresh the entry would wait.
func (c *compiler) unlock() error {
	dir := fmt.Sprintf("/proc/%d/fdinfo", c.pid)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil || !bytes.Contains(data, []byte("\nlock:")) {
			continue
		}
		fd, err := strconv.Atoi(e.Name())
		if err != nil {
			return err
		}
		// A duplicate shares the lock, so it can also release it.
		var failed error
		err = c.process.WithHandle(func(pidfd uintptr) {
			own, _, errno := syscall.Syscall(pidfdGetfd, pidfd, uintptr(fd), 0)
			if errno != 0 {
				failed = errno
				return
			}
			failed = errors.Join(syscall.Flock(int(own), syscall.LOCK_UN), syscall.Close(int(own)))
		})
		if err = errors.Join(err, failed); err != nil {
			return err
		}
	}
	return nil
}
