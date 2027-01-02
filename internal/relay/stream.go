// Package relay multiplexes worker command streams over one connection with
// per-direction flow windows (agnostic to compilers and Sortie).
package relay

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

// Version changes whenever a frame or its meaning does.
const Version = 2

const (
	window   = 1 << 20 // bytes in flight per stream and direction
	maxFrame = 1 << 20 // control frames carry a bootstrap script
	maxData  = 32 << 10

	// Exit after silence so killed clients cannot leave remote locks held forever.
	beat    = 15 * time.Second
	silence = time.Minute
	maxIdle = 24 * time.Hour
)

// clampSeconds caps protocol seconds at 24h before converting to a duration.
func clampSeconds(seconds int64, floor time.Duration) time.Duration {
	limit := int64(maxIdle / time.Second)
	if seconds > limit {
		return maxIdle
	}
	if seconds <= 0 {
		return floor
	}
	return max(time.Duration(seconds)*time.Second, floor)
}

type kind byte

const (
	hello  kind = iota + 1 // both: version, starts or resumes a connection
	open                   // client: start a stream
	opened                 // relay: the stream is running
	data                   // both
	credit                 // both: the reader consumed this many bytes
	end                    // relay: the command ended, with its last words
	reset                  // client: end the command
	keep                   // client: the command is idle, keep it for later
	bye                    // both: no more frames until the next hello
	ping                   // client: still here
)

type greeting struct{ Version int }

// Request names the stream command (may reuse an idle command with the same key).
type Request struct {
	Key   string
	Name  string
	Args  []string
	Fresh bool  // never reuse an idle command
	Idle  int64 // seconds an idle command may wait
}

type response struct{ Reused bool }

// parting says how many seconds the connection may wait for the next hello.
type parting struct{ Wait int64 }

// idleSeconds rounds a keepalive up so a fractional second is not truncated
// away before the relay stores the wait.
func idleSeconds(d time.Duration) int64 {
	if d <= 0 {
		return 0
	}
	return int64((d + time.Second - 1) / time.Second)
}

type farewell struct{ Idle []string }

// wire writes whole frames and reads them one at a time.
type wire struct {
	mu  sync.Mutex
	out *bufio.Writer
	in  *bufio.Reader
}

func newWire(in io.Reader, out io.Writer) *wire {
	return &wire{in: bufio.NewReaderSize(in, 128<<10), out: bufio.NewWriterSize(out, 64<<10)}
}

// send writes a frame, dropping frames for already-ended streams so nothing follows bye.
func (w *wire) send(k kind, id uint32, body []byte, f *flow) error {
	var head [9]byte
	head[0] = byte(k)
	binary.BigEndian.PutUint32(head[1:], id)
	binary.BigEndian.PutUint32(head[5:], uint32(len(body)))
	w.mu.Lock()
	defer w.mu.Unlock()
	if f != nil {
		f.mu.Lock()
		err := f.err
		f.mu.Unlock()
		if err != nil {
			return err
		}
	}
	// A bufio.Writer keeps returning its first error.
	_, _ = w.out.Write(head[:])
	_, _ = w.out.Write(body)
	return w.out.Flush()
}

func (w *wire) sendJSON(k kind, id uint32, value any, f *flow) error {
	body, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(body) > maxFrame {
		return errors.New("relay message too large")
	}
	return w.send(k, id, body, f)
}

func (w *wire) receive() (kind, uint32, []byte, error) {
	var head [9]byte
	if _, err := io.ReadFull(w.in, head[:]); err != nil {
		return 0, 0, nil, err
	}
	n := binary.BigEndian.Uint32(head[5:])
	if n > maxFrame {
		return 0, 0, nil, errors.New("invalid relay frame")
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(w.in, body); err != nil {
		return 0, 0, nil, io.ErrUnexpectedEOF
	}
	return kind(head[0]), binary.BigEndian.Uint32(head[1:]), body, nil
}

// flow is one end of a stream: a bounded receive buffer and a send window.
type flow struct {
	w  *wire
	id uint32

	mu       sync.Mutex
	changed  *sync.Cond
	received [][]byte
	held     int // bytes in received
	consumed int // bytes read since the last credit
	allowed  int // bytes the peer accepts now
	err      error
}

func newFlow(w *wire, id uint32) *flow {
	f := &flow{w: w, id: id, allowed: window}
	f.changed = sync.NewCond(&f.mu)
	return f
}

func (f *flow) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	f.mu.Lock()
	for f.held == 0 && f.err == nil {
		f.changed.Wait()
	}
	if f.held == 0 {
		defer f.mu.Unlock()
		return 0, f.err
	}
	n := 0
	for n < len(p) && len(f.received) > 0 {
		c := copy(p[n:], f.received[0])
		n += c
		if f.received[0] = f.received[0][c:]; len(f.received[0]) == 0 {
			f.received[0] = nil
			f.received = f.received[1:]
		}
	}
	f.held -= n
	f.consumed += n
	give := 0
	// Reads rarely end on a boundary. With half a window here, the other half
	// went unacknowledged and the sender waited with half its window unused.
	if f.consumed >= window/8 && f.err == nil {
		give, f.consumed = f.consumed, 0
	}
	f.mu.Unlock()
	if give > 0 {
		// A broken connection reaches this stream through fail.
		_ = f.w.send(credit, f.id, binary.BigEndian.AppendUint32(nil, uint32(give)), f)
	}
	return n, nil
}

func (f *flow) Write(p []byte) (int, error) {
	sent := 0
	for sent < len(p) {
		f.mu.Lock()
		for f.allowed == 0 && f.err == nil {
			f.changed.Wait()
		}
		if f.err != nil {
			defer f.mu.Unlock()
			return sent, f.err
		}
		n := min(len(p)-sent, f.allowed, maxData)
		f.allowed -= n
		f.mu.Unlock()
		if err := f.w.send(data, f.id, p[sent:sent+n], f); err != nil {
			return sent, err
		}
		sent += n
	}
	return sent, nil
}

// push buffers received bytes; exceeding the window signals a broken or hostile peer.
func (f *flow) push(body []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.held+len(body) > window {
		return fmt.Errorf("stream %d exceeded its window", f.id)
	}
	if f.err == nil && len(body) > 0 {
		f.received = append(f.received, body)
		f.held += len(body)
		f.changed.Broadcast()
	}
	return nil
}

func (f *flow) grant(body []byte) error {
	if len(body) != 4 {
		return errors.New("invalid relay credit")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	n := int64(binary.BigEndian.Uint32(body))
	if int64(f.allowed)+n > window {
		return fmt.Errorf("stream %d received too much credit", f.id)
	}
	f.allowed += int(n)
	f.changed.Broadcast()
	return nil
}

// fail ends the stream. Bytes that arrived earlier can still be read.
func (f *flow) fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err == nil {
		f.err = err
		f.changed.Broadcast()
	}
}
