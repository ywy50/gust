package relay

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

var greetingFrame = sync.OnceValue(func() []byte {
	var frame bytes.Buffer
	w := wire{out: bufio.NewWriterSize(&frame, 64)}
	_ = w.sendJSON(hello, 0, greeting{Version}, nil)
	return frame.Bytes()
})

// Hello is the initial frame (may be pipelined before knowing if relay is running).
func Hello() []byte {
	return bytes.Clone(greetingFrame())
}

// Client is the local end of a connection.
type Client struct {
	w     *wire
	alive *flow // carries pings and ends before the bye

	mu      sync.Mutex
	streams map[uint32]*Stream
	next    uint32
	err     error
	handed  bool // the relay confirmed Detach
	left    farewell
	done    chan struct{} // closed when no more frames will be read
}

// Connect waits for the answer to a Hello that was already sent.
func Connect(in io.Reader, out io.Writer) (*Client, error) {
	w := newWire(in, out)
	c := &Client{w: w, alive: newFlow(w, 0), streams: map[uint32]*Stream{}, done: make(chan struct{})}
	k, _, body, err := c.w.receive()
	if err != nil {
		return nil, err
	}
	var g greeting
	if k != hello || json.Unmarshal(body, &g) != nil || g.Version != Version {
		return nil, errors.New("the gateway runs a different relay")
	}
	go c.read()
	go c.ping()
	return c, nil
}

func (c *Client) ping() {
	tick := time.NewTicker(beat)
	defer tick.Stop()
	for {
		select {
		case <-tick.C:
			if c.w.send(ping, 0, nil, c.alive) != nil {
				return
			}
		case <-c.done:
			return
		}
	}
}

// Stream is a connection to one command.
type Stream struct {
	*flow
	c       *Client
	started *response
}

func (c *Client) read() {
	defer close(c.done)
	for {
		k, id, body, err := c.w.receive()
		if err == nil && k == bye {
			if err = json.Unmarshal(body, &c.left); err == nil {
				c.handed = true
				c.fail(errors.New("the relay connection was handed over"))
				return
			}
		}
		if err == nil {
			err = c.handle(k, id, body)
		}
		if err != nil {
			c.fail(fmt.Errorf("relay connection lost: %w", err))
			return
		}
	}
}

func (c *Client) handle(k kind, id uint32, body []byte) error {
	c.mu.Lock()
	s := c.streams[id]
	if k == end {
		delete(c.streams, id)
	}
	c.mu.Unlock()
	if s == nil {
		return nil // Frames sent before the relay saw this stream end.
	}
	switch k {
	case opened:
		var r response
		if err := json.Unmarshal(body, &r); err != nil {
			return err
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.started != nil {
			return errors.New("relay opened a stream twice")
		}
		s.started = &r
		s.changed.Broadcast()
		return nil
	case data:
		return s.push(body)
	case credit:
		return s.grant(body)
	case end:
		if len(body) > 0 {
			s.fail(fmt.Errorf("worker session ended (%s)", body))
		} else {
			s.fail(io.EOF)
		}
		return nil
	}
	return fmt.Errorf("unexpected relay frame %d", k)
}

func (c *Client) fail(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err == nil {
		c.err = err
	}
	for id, s := range c.streams {
		s.fail(err)
		delete(c.streams, id)
	}
}

// Err returns the reason why the connection can no longer be used.
func (c *Client) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Open starts a stream, reporting whether it reused an idle command.
func (c *Client) Open(ctx context.Context, r Request) (*Stream, bool, error) {
	return c.OpenWithHello(ctx, r, nil)
}

// OpenWithHello queues one source-free greeting while the command starts.
// The server installs the receive window before launching the command.
func (c *Client) OpenWithHello(ctx context.Context, r Request, greeting []byte) (*Stream, bool, error) {
	if ctx.Err() != nil {
		return nil, false, context.Cause(ctx)
	}
	if len(greeting) > maxData {
		return nil, false, errors.New("relay greeting exceeds one data frame")
	}
	c.mu.Lock()
	if c.err != nil {
		defer c.mu.Unlock()
		return nil, false, c.err
	}
	c.next++
	s := &Stream{flow: newFlow(c.w, c.next), c: c}
	c.streams[s.id] = s
	c.mu.Unlock()
	if err := c.w.sendJSON(open, s.id, r, s.flow); err != nil {
		s.Close()
		return nil, false, err
	}
	stop := context.AfterFunc(ctx, func() { s.fail(context.Cause(ctx)) })
	defer stop()
	if _, err := s.Write(greeting); err != nil {
		// Preserve a concurrent opened reply so callers can retry stale leases.
		s.fail(err)
	}
	s.mu.Lock()
	for s.err == nil && s.started == nil {
		s.changed.Wait()
	}
	started, err := s.started, s.err
	s.mu.Unlock()
	if started == nil {
		s.Close()
		return nil, false, err
	}
	return s, started.Reused, nil
}

func (s *Stream) leave(k kind, err error) error {
	s.c.mu.Lock()
	known := s.c.streams[s.id] == s
	delete(s.c.streams, s.id)
	s.c.mu.Unlock()
	s.fail(err)
	if !known {
		return errors.New("the stream has already ended")
	}
	return s.w.send(k, s.id, nil, nil)
}

// Close ends the command.
func (s *Stream) Close() error {
	_ = s.leave(reset, io.ErrClosedPipe)
	return nil
}

// Keep parks a finished conversation's command for reuse under the same key.
func (s *Stream) Keep() error {
	s.mu.Lock()
	unread := s.held
	s.mu.Unlock()
	if unread > 0 {
		_ = s.Close()
		return errors.New("the stream still has unread data")
	}
	return s.leave(keep, io.ErrClosedPipe)
}

// Detach parks the connection for handoff within idle timeout, returning idle command names.
func (c *Client) Detach(ctx context.Context, wait time.Duration) ([]string, error) {
	c.mu.Lock()
	busy, err := len(c.streams), c.err
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if busy > 0 {
		return nil, errors.New("the relay connection is still in use")
	}
	c.alive.fail(io.EOF)
	if err := c.w.sendJSON(bye, 0, parting{idleSeconds(wait)}, nil); err != nil {
		return nil, err
	}
	select {
	case <-c.done:
		if !c.handed {
			return nil, c.Err()
		}
		return c.left.Idle, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
