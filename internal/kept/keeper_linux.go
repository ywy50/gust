package kept

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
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

// compiler is one running Zig. The user that set busy owns every field after
// it. The keeper's mutex guards the fields before it.
type compiler struct {
	key, name, project string
	pid                int
	memory             int64
	used               time.Time
	timer              *time.Timer
	busy               bool

	updates atomic.Int64
	process *os.Process
	slot    *slot
	stdin   io.WriteCloser
	stdout  io.ReadCloser
	head    []byte // version and configuration, sent once
	inputs  []Input
	dead    chan struct{}
}

// Keeper owns the compilers of one process. Several processes can share its
// directory. The limits then hold for all of them.
type Keeper struct {
	dir   string
	empty func() // called after a compiler stopped

	stopping  sync.Mutex
	mu        sync.Mutex
	compilers map[string]*compiler
	closed    bool
}

// New returns a keeper that works in an existing private directory.
func New(dir string) *Keeper {
	return &Keeper{dir: dir, empty: func() {}, compilers: map[string]*compiler{}}
}

func (k *Keeper) closeIfEmpty() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.closed = k.closed || len(k.compilers) == 0
	return k.closed
}

// Stop kills every compiler, including one in use.
func (k *Keeper) Stop() {
	k.stopping.Lock() // A second caller waits for the first.
	defer k.stopping.Unlock()
	k.mu.Lock()
	k.closed = true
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

func (k *Keeper) List() []Compiler {
	k.mu.Lock()
	defer k.mu.Unlock()
	list := []Compiler{}
	for _, c := range k.compilers {
		list = append(list, Compiler{c.name, c.project, c.pid, c.busy, int(c.updates.Load()), c.memory, c.used})
	}
	slices.SortFunc(list, func(a, b Compiler) int { return cmp.Compare(a.PID, b.PID) })
	return list
}

// Held is exclusive use of a compiler. Close without Accept stops it.
type Held struct {
	Update
	k    *Keeper
	c    *compiler
	idle time.Duration
	done bool
}

// Lease updates the compiler for r, starting it if necessary. Cancelling ctx
// kills it.
func (k *Keeper) Lease(ctx context.Context, r Request) (*Held, error) {
	c, u, err := k.lease(r)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, c.kill)
	err = c.update(&u)
	if !stop() && err == nil {
		err = context.Cause(ctx)
	}
	if err != nil {
		k.drop(c)
		return nil, err
	}
	return &Held{Update: u, k: k, c: c, idle: min(max(r.Idle, time.Second), maxIdle)}, nil
}

// Accept returns the compiler for the next update.
func (h *Held) Accept() {
	if !h.done {
		h.done = true
		h.k.release(h.c, h.idle)
	}
}

func (h *Held) Close() {
	if !h.done {
		h.done = true
		h.k.drop(h.c)
	}
}

// drop stops a compiler and forgets it.
func (k *Keeper) drop(c *compiler) {
	// Forget it first, so that nobody finds a dying compiler busy.
	k.mu.Lock()
	if k.compilers[c.key] == c {
		delete(k.compilers, c.key)
	}
	k.mu.Unlock()
	c.kill()
	k.empty()
}

// lease returns the compiler for r, marked busy.
// ponytail: staged sources are copied under the lock. Stage outside it if
// programs with thousands of files hold up other steps.
func (k *Keeper) lease(r Request) (*compiler, Update, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	fail := func(err error) (*compiler, Update, error) { return nil, Update{}, err }
	if k.closed {
		return fail(errors.New("the keeper is stopping"))
	}
	if !store.ValidHash(r.Key) || len(r.Args) == 0 {
		return fail(errors.New("invalid request"))
	}
	why := "no compiler was running"
	if c := k.compilers[r.Key]; c != nil {
		if c.busy {
			return fail(ErrBusy)
		}
		c.timer.Stop()
		if why = c.follow(&r); why == "" {
			c.busy = true
			return c, c.describe(), nil
		}
		delete(k.compilers, r.Key)
		c.kill()
	}
	s, err := k.takeSlot(r.Since)
	if err != nil {
		return fail(err)
	}
	c, err := start(s, r)
	if err != nil {
		return fail(err)
	}
	k.compilers[r.Key] = c
	u := c.describe()
	u.Started, u.Reason = true, why
	return c, u, nil
}

func (c *compiler) describe() Update {
	return Update{Dir: c.slot.dir, Sources: filepath.Join(c.slot.dir, "src"), PID: c.pid}
}

// follow gives the compiler the new inputs, or says why an update would not
// be enough.
func (c *compiler) follow(r *Request) string {
	select {
	case <-c.dead:
		return "the kept compiler had exited"
	default:
	}
	if r.Fresh {
		return "its last answer was wrong"
	}
	if why := restart(c.inputs, r.Inputs); why != "" {
		return why
	}
	if r.Stage != nil {
		if err := r.stage(filepath.Join(c.slot.dir, "src"), c.inputs); err != nil {
			return err.Error()
		}
	}
	for i, in := range r.Inputs {
		if in.unseen(c.inputs[i]) {
			return in.Path + " changed but kept its size and time"
		}
	}
	c.inputs = r.Inputs
	return ""
}

// stage writes the inputs that differ from old and records what Zig will see.
func (r *Request) stage(dir string, old []Input) error {
	var changed []string
	for i, in := range r.Inputs {
		if old == nil || in.Hash != old[i].Hash {
			changed = append(changed, in.Path)
		}
	}
	if err := r.Stage(dir, changed); err != nil {
		return err
	}
	r.Inputs = slices.Clone(r.Inputs)
	for i, in := range r.Inputs {
		info, err := os.Stat(filepath.Join(dir, in.Path))
		if err != nil {
			return err
		}
		r.Inputs[i].Stamp = store.StampOf(info)
	}
	return nil
}

// evict stops the compiler unused for longest, if no build needed it since.
func (k *Keeper) evict(since time.Time) bool {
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

func (k *Keeper) release(c *compiler, idle time.Duration) {
	memory := residentMemory(c.pid)
	unlocked := c.unlock() == nil
	k.mu.Lock()
	c.used, c.memory = time.Now(), memory
	c.slot.record(memory)
	keep := k.compilers[c.key] == c && memory > 0 && unlocked
	for keep && k.memory() > memoryLimit() {
		keep = k.evict(c.used)
	}
	if keep {
		c.busy = false
		used := c.used
		c.timer = time.AfterFunc(idle, func() {
			k.mu.Lock()
			// A build can have taken and returned it while this was waiting.
			expired := k.compilers[c.key] == c && !c.busy && c.used.Equal(used)
			if expired {
				delete(k.compilers, c.key)
			}
			k.mu.Unlock()
			if expired {
				c.kill()
				k.empty()
			}
		})
	}
	k.mu.Unlock()
	if !keep {
		k.drop(c)
	}
}

// slot is the right to keep one compiler in the directory. The lock file
// records the compiler's memory for other processes.
type slot struct {
	lock *os.File
	dir  string
}

func (k *Keeper) tryLock(i int) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(k.dir, strconv.Itoa(i)+".lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, nil
	}
	return f, nil
}

func (k *Keeper) takeSlot(since time.Time) (*slot, error) {
	for {
		for i := range maxCompilers {
			f, err := k.tryLock(i)
			if err != nil {
				return nil, err
			}
			if f == nil {
				continue
			}
			s := &slot{f, filepath.Join(k.dir, strconv.Itoa(i))}
			// A killed process can have left its compiler's files.
			if err := errors.Join(os.RemoveAll(s.dir), os.Mkdir(s.dir, 0700)); err != nil {
				f.Close()
				return nil, err
			}
			s.record(0)
			return s, nil
		}
		if !k.evict(since) {
			return nil, fmt.Errorf("%d compilers are already kept", maxCompilers)
		}
	}
}

func (s *slot) record(memory int64) {
	_, _ = s.lock.WriteAt([]byte(fmt.Sprintf("%20d\n", memory)), 0)
}

// free returns when the compiler's files are gone.
func (s *slot) free() {
	_ = os.RemoveAll(s.dir)
	s.record(0)
	s.lock.Close()
}

// memory adds up all compilers in the directory.
func (k *Keeper) memory() (total int64) {
	for i := range maxCompilers {
		data, _ := os.ReadFile(filepath.Join(k.dir, strconv.Itoa(i)+".lock"))
		n, _ := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
		if n == 0 {
			continue
		}
		// Whoever recorded it may have been killed.
		if f, _ := k.tryLock(i); f != nil {
			f.Close()
			continue
		}
		total += n
	}
	return total
}

// memoryLimit leaves half of a small machine to everything else.
var memoryLimit = sync.OnceValue(func() int64 {
	var info syscall.Sysinfo_t
	if syscall.Sysinfo(&info) != nil {
		return maxMemory
	}
	return min(maxMemory, int64(info.Totalram)*int64(info.Unit)/2)
})

func start(s *slot, r Request) (_ *compiler, err error) {
	defer func() {
		if err != nil {
			s.free()
		}
	}()
	dir := s.dir
	if r.Stage != nil {
		r.Dir = filepath.Join(dir, "src")
		if err := os.Mkdir(r.Dir, 0700); err != nil {
			return nil, err
		}
		if err := r.stage(r.Dir, nil); err != nil {
			return nil, err
		}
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
	c := &compiler{key: r.Key, project: r.Dir, busy: true, slot: s, inputs: r.Inputs, dead: make(chan struct{})}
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
			s.free()
			close(c.dead)
		}
	}()
	if err := <-started; err != nil {
		out.Close()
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
	before := bytesRead(c.pid)
	died := func(err error) error {
		log, _ := os.ReadFile(filepath.Join(c.slot.dir, "log"))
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
			log, err := os.ReadFile(filepath.Join(c.slot.dir, "log"))
			if err != nil {
				return died(err)
			}
			u.Read = bytesRead(c.pid) - before
			if u.Started {
				u.Read += before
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

// bytesRead counts what the compiler has read so far. An update that reuses
// its work reads little more than the edited files.
func bytesRead(pid int) int64 {
	data, _ := os.ReadFile(fmt.Sprintf("/proc/%d/io", pid))
	_, after, _ := strings.Cut(string(data), "rchar: ")
	line, _, _ := strings.Cut(after, "\n")
	n, _ := strconv.ParseInt(line, 10, 64)
	return n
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
