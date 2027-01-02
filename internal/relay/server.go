package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"sync"
	"time"
)

// grace is how long a command may take to end after its input closed.
const grace = time.Second

// Serve runs the relay until EOF, cancel, or client silence, then stops all child commands.
// Callers should exit on return since a silent peer may still block reads/writes.
func Serve(ctx context.Context, in io.Reader, out io.Writer, command func(Request) (*Command, error)) error {
	s := &server{w: newWire(in, out), command: command, streams: map[uint32]*session{}, idle: map[string][]*process{}}
	expired := make(chan struct{})
	s.watch = time.AfterFunc(silence, func() { close(expired) })
	served := make(chan error, 1)
	go func() { served <- s.serve() }()
	var err error
	select {
	case err = <-served:
	case <-expired:
		err = errors.New("the client fell silent")
	case <-ctx.Done():
		err = context.Cause(ctx)
	}
	s.watch.Stop()
	closed := make(chan struct{})
	go func() { s.close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(10 * grace):
	}
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

type server struct {
	w       *wire
	command func(Request) (*Command, error)
	watch   *time.Timer // runs out when the client falls silent

	mu        sync.Mutex
	streams   map[uint32]*session
	idle      map[string][]*process
	processes sync.WaitGroup
	closed    bool
}

// session is the relay's end of one stream.
type session struct {
	*flow
	p *process // set once the command runs
}

type process struct {
	Request
	*Command
	expire *time.Timer
	user   *session // nil while idle
	ended  bool
	once   sync.Once // guards stop
}

func (s *server) serve() error {
	greeted := false
	for {
		k, id, body, err := s.w.receive()
		if err != nil {
			return err
		}
		if greeted != (k != hello) {
			return errors.New("unexpected relay greeting")
		}
		if !s.watch.Reset(silence) {
			return errors.New("the client fell silent")
		}
		switch k {
		case hello:
			var g greeting
			if err := json.Unmarshal(body, &g); err != nil || g.Version != Version {
				return errors.New("the client expects a different relay")
			}
			greeted, err = true, s.w.sendJSON(hello, 0, greeting{Version}, nil)
		case bye:
			var p parting
			if err := json.Unmarshal(body, &p); err != nil {
				return err
			}
			greeted, err = false, s.farewell()
			s.watch.Reset(silence + clampedSeconds(p.Wait, 0))
		case ping:
		case open:
			var r Request
			if err := json.Unmarshal(body, &r); err != nil {
				return err
			}
			err = s.open(id, r)
		default:
			s.mu.Lock()
			t := s.streams[id]
			s.mu.Unlock()
			if t == nil {
				continue // The command ended before the client knew.
			}
			switch k {
			case data:
				err = t.push(body)
			case credit:
				err = t.grant(body)
			case reset, keep:
				s.leave(t, k == keep)
			default:
				err = fmt.Errorf("unexpected relay frame %d", k)
			}
		}
		if err != nil {
			return err
		}
	}
}

func (s *server) open(id uint32, r Request) error {
	t := &session{flow: newFlow(s.w, id)}
	s.mu.Lock()
	if s.streams[id] != nil {
		s.mu.Unlock()
		return errors.New("relay stream opened twice")
	}
	s.streams[id] = t
	if list := s.idle[r.Key]; len(list) > 0 && !r.Fresh {
		p := list[len(list)-1]
		s.forget(p)
		p.Request = r
		s.attach(p, t)
		s.mu.Unlock()
		return s.w.sendJSON(opened, id, response{Reused: true}, t.flow)
	}
	s.mu.Unlock()
	// Starting a command must not hold up the other streams.
	s.processes.Go(func() {
		if err := s.start(t, r); err != nil {
			s.finish(t, err.Error())
		}
	})
	return nil
}

func (s *server) start(t *session, r Request) error {
	command, err := s.command(r)
	if err != nil {
		return err
	}
	p := &process{Request: r, Command: command}
	s.mu.Lock()
	gone := s.closed || s.streams[t.id] != t
	if !gone {
		s.attach(p, t)
	}
	s.mu.Unlock()
	if gone {
		p.stop()
	} else {
		// If the stream has ended meanwhile, leave stopped the command.
		_ = s.w.sendJSON(opened, t.id, response{}, t.flow)
	}
	// Read only now, so that the first output and the end follow "opened".
	s.processes.Go(func() { s.read(p) })
	return nil
}

// attach connects a command to a stream. The caller holds mu.
func (s *server) attach(p *process, t *session) {
	p.user, t.p = t, p
	s.processes.Go(func() {
		// This ends when the stream does, or when the command stops reading.
		_, _ = io.Copy(p.In, struct{ io.Reader }{t})
	})
}

// read forwards a command's output to whichever stream uses it.
func (s *server) read(p *process) {
	buf := make([]byte, maxData)
	for {
		n, err := p.Out.Read(buf)
		s.mu.Lock()
		t := p.user
		if t == nil {
			s.forget(p) // An idle worker that speaks or ends is of no use.
		}
		s.mu.Unlock()
		if n > 0 {
			if t == nil {
				p.stop()
			} else if _, err := t.Write(buf[:n]); err != nil {
				continue // The stream ended. leave stops the command.
			}
		}
		if err != nil {
			break
		}
	}
	p.stop()
	last := p.Wait()
	s.mu.Lock()
	t := p.user
	p.ended = true
	s.forget(p)
	s.mu.Unlock()
	if t != nil {
		s.finish(t, last)
	}
}

// finish tells the client that a stream has ended, unless it already left.
func (s *server) finish(t *session, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.streams[t.id] == t {
		delete(s.streams, t.id)
		t.fail(io.EOF)
		_ = s.w.send(end, t.id, []byte(reason), nil)
	}
}

// leave ends a stream for the client. Nothing is sent for it afterwards.
func (s *server) leave(t *session, keep bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.streams, t.id)
	p := t.p
	t.fail(io.EOF)
	if p == nil {
		return // start notices that the stream is gone.
	}
	p.user = nil
	if !keep || p.ended {
		s.processes.Go(p.stop)
		return
	}
	s.idle[p.Key] = append(s.idle[p.Key], p)
	p.expire = time.AfterFunc(clampedSeconds(p.Idle, time.Second), func() {
		s.mu.Lock()
		waiting := slices.Contains(s.idle[p.Key], p)
		s.forget(p)
		s.mu.Unlock()
		if waiting {
			p.stop()
		}
	})
}

// forget removes an idle command from the list. The caller holds mu.
func (s *server) forget(p *process) {
	if i := slices.Index(s.idle[p.Key], p); i >= 0 {
		p.expire.Stop()
		if s.idle[p.Key] = slices.Delete(s.idle[p.Key], i, i+1); len(s.idle[p.Key]) == 0 {
			delete(s.idle, p.Key)
		}
	}
}

// farewell confirms no further frames follow and ends unclosed streams.
func (s *server) farewell() error {
	s.mu.Lock()
	open := slices.Collect(maps.Values(s.streams))
	s.mu.Unlock()
	for _, t := range open {
		s.leave(t, false)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	names := farewell{Idle: []string{}}
	for _, list := range s.idle {
		for _, p := range list {
			names.Idle = append(names.Idle, p.Name)
		}
	}
	slices.Sort(names.Idle)
	return s.w.sendJSON(bye, 0, names, nil)
}

func (s *server) close() {
	s.mu.Lock()
	s.closed = true
	var all []*process
	for _, t := range s.streams {
		t.fail(io.EOF)
		if t.p != nil {
			all = append(all, t.p)
		}
	}
	clear(s.streams)
	for _, list := range s.idle {
		for _, p := range list {
			p.expire.Stop()
			all = append(all, p)
		}
	}
	clear(s.idle)
	s.mu.Unlock()
	for _, p := range all {
		s.processes.Go(p.stop)
	}
	s.processes.Wait()
}

// clampedSeconds maps a wire second count onto [floor, 24h] without overflow.
func clampedSeconds(seconds int64, floor time.Duration) time.Duration {
	const maxSeconds = int64(24 * time.Hour / time.Second)
	if seconds > maxSeconds {
		seconds = maxSeconds
	}
	if d := time.Duration(seconds) * time.Second; d >= floor {
		return d
	}
	return floor
}
