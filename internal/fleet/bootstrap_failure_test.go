package fleet

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"gust/internal/zig"
)

func TestAutomaticSharedSetupFailure(t *testing.T) {
	for _, kind := range []string{"binary", "login", "enrollment", "provider", "missing-ssh", "scratch"} {
		t.Run(kind, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := Config{Workers: []string{"[gust-01..gust-64]"}, LocalJobs: 1}
				switch kind {
				case "login":
					c.Via = "gateway"
				case "enrollment":
					c.Workers = append(c.Workers, "-invalid")
				case "provider":
					c.Sortie = filepath.Join(t.TempDir(), "missing-gust-test-provider")
				case "missing-ssh":
					t.Setenv("PATH", t.TempDir())
					c.Via = "gateway"
				case "scratch":
					c.Sortie = "/bin/false"
					t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "missing"))
				}
				p := New(t.Context(), c, nil, zig.Tool{}, "")
				defer p.Close()
				missing := errors.New("missing worker payload")
				p.binary = func() (binary, error) {
					if kind == "binary" {
						return binary{}, missing
					}
					return binary{}, nil
				}
				if kind == "login" {
					p.gateway.failed = fmt.Errorf("cached: %w", errLogin)
				}
				var failures atomic.Int32
				p.Unavailable = func(name string, err error) {
					if failures.Add(1) == 1 && (name != "gust-01" || err == nil ||
						kind == "binary" && !errors.Is(err, missing) || kind == "login" && !errors.Is(err, errLogin)) {
						t.Errorf("lost first failure: %q %v", name, err)
					}
				}
				if _, err := p.take(nil); !errors.Is(err, ErrLocal) {
					t.Fatal(err)
				}
				first := enqueue(t, p)
				time.Sleep(time.Second)
				synctest.Wait()
				second := enqueue(t, p)
				if n := p.WorkersRequested(); n != 1 || failures.Load() != 1 {
					t.Errorf("shared %s failure reserved %d workers and reported %d errors", kind, n, failures.Load())
				}
				for _, done := range []<-chan error{first, second} {
					p.local.release()
					if err := <-done; !errors.Is(err, ErrLocal) {
						t.Fatal("lost local fallback", err)
					}
				}
				p.local.release()
				synctest.Wait()
				if p.active != 0 || p.local.free != 1 || p.waiting.Len()+p.wanting.Len() != 0 {
					t.Fatal("shared failure leaked a reservation")
				}
			})
		})
	}
}

func TestAutomaticSetupFailureKeepsConnectedWorker(t *testing.T) {
	p := autoPool(t, 1, "gust-one", "gust-two", "gust-three")
	p.config.WorkerSlots = 1
	if _, err := p.take(nil); !errors.Is(err, ErrLocal) {
		t.Fatal(err)
	}
	defer p.local.release()
	s, err := p.take(nil)
	if err != nil {
		t.Fatal(err)
	}
	// The original connection survives removal of the test-only provider.
	if err := os.Remove(filepath.Join(os.Getenv("HOME"), "sortie")); err != nil {
		t.Fatal(err)
	}
	failed := make(chan error, 2)
	p.Unavailable = func(_ string, err error) { failed <- err }
	type result struct {
		slot *slot
		err  error
	}
	got := make(chan result, 1)
	go func() {
		w, err := p.take(nil)
		got <- result{w, err}
	}()
	select {
	case err := <-failed:
		if !errors.Is(err, errPoolSetup) {
			t.Fatal(err)
		}
	case <-p.ctx.Done():
		t.Fatal("missing provider was not reported")
	}
	p.release(s, nil, nil, nil)
	next := <-got
	if next.err != nil || next.slot != s || p.WorkersRequested() != 2 {
		t.Fatalf("healthy stream lost or failed setup retried: %+v", next)
	}
	p.release(s, nil, nil, nil)
	contacts(t, "gust-one")
}
