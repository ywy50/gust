package fleet

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"gust/internal/zig"
)

func busyGateway(t *testing.T, ctx context.Context, jobs int) *Pool {
	t.Helper()
	p := New(ctx, Config{Workers: []string{"gust-1", "gust-2"}, Via: "gateway", LocalJobs: jobs}, nil, zig.Tool{}, "")
	p.binary = func() (binary, error) { return binary{}, errors.New("offline") }
	for range jobs {
		if _, err := p.take(nil); !errors.Is(err, ErrLocal) {
			t.Fatal("free slot sent away", err)
		}
	}
	return p
}

func enqueue(t *testing.T, p *Pool) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		_, err := p.take(nil)
		done <- err
	}()
	synctest.Wait()
	return done
}

func TestShortQueueUsesClientBeforeGateway(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := busyGateway(t, t.Context(), 2)
		first, second := enqueue(t, p), enqueue(t, p)
		time.Sleep(time.Second - 1)
		p.local.release()
		synctest.Wait()
		select {
		case err := <-first:
			if !errors.Is(err, ErrLocal) {
				t.Fatal(err)
			}
		default:
			t.Fatal("first waiter did not get the first free slot")
		}
		p.local.release()
		if err := <-second; !errors.Is(err, ErrLocal) {
			t.Fatal(err)
		}
		time.Sleep(time.Second)
		p.Close()
		if p.WorkersRequested() != 0 || p.waiting.Len()+p.wanting.Len() != 0 {
			t.Fatal("an empty queue requested a worker or leaked waiters")
		}
	})
}

func TestGatewayDeadlineSurvivesQueueTurnover(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := busyGateway(t, t.Context(), 1)
		failed := make(chan string, 2)
		p.Unavailable = func(name string, err error) { failed <- name }
		first := enqueue(t, p)
		time.Sleep(900 * time.Millisecond)
		p.local.release()
		if err := <-first; !errors.Is(err, ErrLocal) {
			t.Fatal(err)
		}
		second := enqueue(t, p)
		if p.WorkersRequested() != 0 {
			t.Fatal("worker requested early")
		}
		time.Sleep(100 * time.Millisecond)
		synctest.Wait()
		if p.WorkersRequested() != 1 || len(failed) != 1 || <-failed != "gust-1" {
			t.Fatal("missed the original deadline or retried a shared setup failure")
		}
		p.local.release()
		if err := <-second; !errors.Is(err, ErrLocal) {
			t.Fatal("failed gateway lost local fallback", err)
		}
		p.Close()
	})
}

func TestBurstStartsGatewayImmediately(t *testing.T) {
	for _, jobs := range []int{1, 2, 8} {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			p := busyGateway(t, ctx, jobs)
			var pending []<-chan error
			for range min(jobs, 2) {
				pending = append(pending, enqueue(t, p))
				if p.WorkersRequested() != 0 {
					t.Fatal("first batch started a worker")
				}
			}
			pending = append(pending, enqueue(t, p))
			if p.WorkersRequested() != 2 {
				t.Fatal("backlog did not dispatch both workers")
			}
			cancel()
			for _, done := range pending {
				if err := <-done; !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			}
			p.Close()
		})
	}
}

func TestCancelBeforeGatewayOpens(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		p := busyGateway(t, ctx, 1)
		done := enqueue(t, p)
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		p.Close()
		if p.WorkersRequested() != 0 || len(p.local.first) != 0 || p.waiting.Len()+p.wanting.Len() != 0 {
			t.Fatal("cancellation left a worker or waiter")
		}
	})
}

func TestGatewayDelayOnlyOnColdAutomaticZig(t *testing.T) {
	p := keepPool(t, "gust-1")
	behindGateway(t, p)
	c := p.config
	c.Route, c.LocalJobs = "auto", 1
	cold := New(p.ctx, c, nil, zig.Tool{}, "")
	cold.mu.Lock()
	delay := cold.waitForClient()
	cold.mu.Unlock()
	cold.Close()
	if !delay {
		t.Fatal("enabled keepalive alone implied an open gateway")
	}
	if p.gatewayQueue != 0 {
		t.Fatal("forced remote route could delay the first connection")
	}
	compiles(t, p)
	p.Close()
	p.config = c
	n := next(t, p)
	if _, err := n.take(nil); !errors.Is(err, ErrLocal) {
		t.Fatal(err)
	}
	compiles(t, n)
	if n.gatewayTimer || n.WorkersRequested() != 1 {
		t.Fatal("kept connection did not bypass the delay")
	}
	logins(t, "relay")
	contacts(t, "gust-1")
}
