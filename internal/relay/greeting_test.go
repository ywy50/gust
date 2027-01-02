package relay

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

func TestClampSeconds(t *testing.T) {
	if got := clampSeconds(5+1<<55, 0); got != 24*time.Hour {
		t.Fatalf("overflowing wait became %s", got)
	}
	if got := clampSeconds(5+1<<55, time.Second); got != 24*time.Hour {
		t.Fatalf("overflowing idle became %s", got)
	}
	if got := clampSeconds(0, time.Second); got != time.Second {
		t.Fatalf("zero idle became %s", got)
	}
	if got := clampSeconds(30, 0); got != 30*time.Second {
		t.Fatalf("30s wait became %s", got)
	}
	if got := clampedSeconds(-9223372037, time.Second); got != time.Second {
		t.Fatalf("negative overflowing idle became %s", got)
	}
	if got := clampedSeconds(-9223372037, 0); got != 0 {
		t.Fatalf("negative overflowing wait became %s", got)
	}
}

func TestGreetingFrameOwnership(t *testing.T) {
	var want bytes.Buffer
	if err := newWire(nil, &want).sendJSON(hello, 0, greeting{Version}, nil); err != nil {
		t.Fatal(err)
	}
	clear(Hello())
	if !bytes.Equal(Hello(), want.Bytes()) {
		t.Fatal("a caller can alter later relay greetings")
	}
}

// Withhold opened until the complete greeting is in hand. No latency threshold.
func TestGreetingBeforeOpened(t *testing.T) {
	for _, mode := range []string{"fresh", "reused", "cancel", "refused"} {
		t.Run(mode, func(t *testing.T) {
			left, right := net.Pipe()
			defer left.Close()
			defer right.Close()
			deadline := time.Now().Add(5 * time.Second)
			left.SetDeadline(deadline)
			right.SetDeadline(deadline)
			c, err := Connect(io.MultiReader(bytes.NewReader(Hello()), left), left)
			if err != nil {
				t.Fatal(err)
			}
			greeting := bytes.Repeat([]byte{0x7f}, maxData)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				s, reused, err := c.OpenWithHello(ctx, Request{Name: "gust-1"}, greeting)
				if err == nil {
					if reused != (mode == "reused") || s.allowed != window-len(greeting) {
						err = errors.New("incorrect reuse or send window")
					}
					s.Close()
				}
				done <- err
			}()
			peer := newWire(right, right)
			if k, id, _, err := peer.receive(); err != nil || k != open || id != 1 {
				t.Fatalf("open: %d %d %v", k, id, err)
			}
			if k, id, body, err := peer.receive(); err != nil || k != data || id != 1 || !bytes.Equal(body, greeting) {
				t.Fatalf("greeting: %d %d %v", k, id, err)
			}
			if mode == "refused" {
				if err := peer.send(end, 1, []byte("refused"), nil); err != nil {
					t.Fatal(err)
				}
				if err := <-done; err == nil || err.Error() != "worker session ended (refused)" {
					t.Fatal("lost refusal", err)
				}
				return
			}
			if mode == "cancel" {
				cancel()
			} else if err := peer.sendJSON(opened, 1, response{Reused: mode == "reused"}, nil); err != nil {
				t.Fatal(err)
			}
			if k, id, _, err := peer.receive(); err != nil || k != reset || id != 1 {
				t.Fatalf("reset: %d %d %v", k, id, err)
			}
			if err := <-done; mode == "cancel" && !errors.Is(err, context.Canceled) || mode != "cancel" && err != nil {
				t.Fatal("unexpected stream result", err)
			}
		})
	}
}

type failGreeting struct{}

func (failGreeting) Write(p []byte) (int, error) {
	if kind(p[0]) == data {
		return 0, io.ErrClosedPipe
	}
	return len(p), nil
}

func TestFailedGreetingRetiresStream(t *testing.T) {
	c := &Client{w: newWire(nil, failGreeting{}), streams: make(map[uint32]*Stream)}
	if _, _, err := c.OpenWithHello(t.Context(), Request{}, make([]byte, maxData+1)); err == nil || c.next != 0 {
		t.Fatal("oversized greeting reached the wire")
	}
	if _, _, err := c.OpenWithHello(t.Context(), Request{}, Hello()); !errors.Is(err, io.ErrClosedPipe) || len(c.streams) != 0 {
		t.Fatal("failed greeting did not retire stream", err)
	}
}
