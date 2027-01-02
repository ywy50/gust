package relay

import (
	"context"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// A killed client can leave the far end of its connection open. The relay must
// still end, because its commands may hold locks that other builds need.
func TestSilentClientIsDropped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fromClient, out := io.Pipe()
		in, toClient := io.Pipe()
		freed := make(chan time.Time, 1)
		served := make(chan error, 1)
		go func() {
			served <- Serve(t.Context(), fromClient, toClient, func(Request) (*Command, error) {
				return Conversation(t.Context(), func(_ context.Context, in io.Reader, _ io.Writer) error {
					_, err := io.Copy(io.Discard, in) // waits for an upload, like a worker with a lock
					freed <- time.Now()
					return err
				}), nil
			})
		}()
		go out.Write(Hello())
		c, err := Connect(in, out)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := c.Open(t.Context(), Request{Name: "gust-1"}); err != nil {
			t.Fatal(err)
		}
		// Long compilations send nothing, but the client is still there.
		time.Sleep(3 * time.Hour)
		select {
		case <-freed:
			t.Fatal("a waiting client was dropped")
		case err := <-served:
			t.Fatal("the relay left a waiting client:", err)
		default:
		}
		// From here on the client is gone, and nobody closed its connection.
		died := time.Now()
		c.alive.fail(io.EOF)
		if waited := (<-freed).Sub(died); waited > silence {
			t.Fatalf("the command was held for %s", waited)
		}
		if err := <-served; err == nil || !strings.Contains(err.Error(), "silent") {
			t.Fatal(err)
		}
		fromClient.Close()
		toClient.Close()
	})
}

// Nobody pings a parked connection, so it ends by itself some time after the
// moment the next build had to arrive.
func TestParkedConnectionEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fromClient, out := io.Pipe()
		in, toClient := io.Pipe()
		served := make(chan error, 1)
		go func() { served <- Serve(t.Context(), fromClient, toClient, nil) }()
		const wait = 10 * time.Minute
		for range 2 { // The second client arrives in time.
			go out.Write(Hello())
			c, err := Connect(in, out)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := c.Detach(t.Context(), wait); err != nil {
				t.Fatal(err)
			}
			time.Sleep(wait)
			synctest.Wait()
			select {
			case err := <-served:
				t.Fatal("the connection ended too early:", err)
			default:
			}
		}
		parked := time.Now()
		if err := <-served; err == nil || time.Since(parked) > silence {
			t.Fatalf("ended after %s: %v", time.Since(parked), err)
		}
		fromClient.Close()
		toClient.Close()
	})
}

func TestIdleSeconds(t *testing.T) {
	for _, c := range []struct {
		in   time.Duration
		want int64
	}{
		{0, 0},
		{time.Second, 1},
		{1500 * time.Millisecond, 2},
		{10 * time.Minute, 600},
	} {
		if got := idleSeconds(c.in); got != c.want {
			t.Errorf("idleSeconds(%s)=%d, want %d", c.in, got, c.want)
		}
	}
}
