package fleet

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"gust/internal/store"
	"gust/internal/worker"
)

// TestRepeatRacesWorker runs one job of a compiler that replaces a command. A
// worker takes it at once, and the only local slot becomes free later.
func TestRepeatRacesWorker(t *testing.T) {
	errLocal, errRemote := errors.New("killed"), fmt.Errorf("%w: lost", worker.ErrAction)
	const s = time.Second
	for _, tc := range []struct {
		name                 string
		worker, free, client time.Duration
		workerErr, clientErr error
		noRace               bool
		done                 Done // Worker, Overtook and Repeated
		err                  error
		at                   time.Duration
		starts, retries      int
	}{
		{name: "the worker answers before the repeat", worker: 59 * s, client: 10 * s, done: Done{Worker: "gust-a"}, at: 59 * s},
		{name: "the worker answers right after the repeat began", worker: 61 * s, client: 200 * s, done: Done{Worker: "gust-a", Repeated: true}, at: 62 * s, starts: 1},
		{name: "the repeat finishes first", worker: 200 * s, client: 30 * s, done: Done{Overtook: "gust-a", Repeated: true}, at: 90 * s, starts: 1},
		{name: "no free slot for a while", worker: 200 * s, free: 100 * s, client: 30 * s, done: Done{Overtook: "gust-a", Repeated: true}, at: 130 * s, starts: 1},
		{name: "no free slot before the worker answers", worker: 99 * s, free: 100 * s, client: 30 * s, done: Done{Worker: "gust-a"}, at: 99 * s},
		{name: "the repeat ends early and the worker succeeds", worker: 120 * s, client: 5 * s, clientErr: errLocal, done: Done{Worker: "gust-a", Repeated: true}, at: 120 * s, starts: 1},
		{name: "the repeat ends early and the worker fails", worker: 120 * s, client: 5 * s, clientErr: errLocal, workerErr: errRemote, done: Done{Repeated: true}, err: errLocal, at: 120 * s, starts: 1, retries: 1},
		{name: "the worker fails during the repeat", worker: 70 * s, client: 30 * s, workerErr: errRemote, done: Done{Repeated: true}, at: 90 * s, starts: 1, retries: 1},
		{name: "the worker fails before the repeat", worker: 20 * s, client: 30 * s, workerErr: errRemote, at: 50 * s, starts: 1, retries: 1},
		{name: "a compiler that cannot race", worker: 61 * s, client: 30 * s, noRace: true, at: 90 * s, starts: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := raceFixture(t)
				began := time.Now()
				slot := p.local.request(false)
				<-slot
				time.AfterFunc(max(tc.free, s), p.local.release)
				starts, running, retries := 0, 0, 0
				done, err := p.do(nil, func(*worker.Conn) (worker.Outcome, error) {
					time.Sleep(tc.worker)
					return worker.Outcome{}, tc.workerErr
				}, func(ctx context.Context) (store.Result, error) {
					if tc.noRace && Racing(ctx) {
						return store.Result{}, ErrNoRace
					}
					if tc.noRace && Overtaken(ctx) != "gust-a" {
						t.Errorf("overtakes %q", Overtaken(ctx))
					}
					starts++
					running++
					defer func() { running-- }()
					select {
					case <-time.After(tc.client):
						return store.Result{}, tc.clientErr
					case <-ctx.Done():
						time.Sleep(s) // A compiler needs a moment to stop.
						return store.Result{}, ctx.Err()
					}
				}, func(string, error) { retries++ })
				if running != 0 {
					t.Error("returned while the local compiler was running")
				}
				if at := time.Since(began); at != tc.at {
					t.Errorf("finished after %s, want %s", at, tc.at)
				}
				if !errors.Is(err, tc.err) || done.Worker != tc.done.Worker || done.Overtook != tc.done.Overtook || done.Repeated != tc.done.Repeated {
					t.Errorf("%+v, %v", done, err)
				}
				if starts != tc.starts || retries != tc.retries {
					t.Errorf("%d local compiles and %d retries, want %d and %d", starts, retries, tc.starts, tc.retries)
				}
				p.background.Wait()
				p.cancel()
				time.Sleep(200 * s) // The slot of the other job.
				p.local.mu.Lock()
				defer p.local.mu.Unlock()
				if p.local.free != 1 || len(p.local.idle)+len(p.local.first) != 0 {
					t.Errorf("local slots: %d free", p.local.free)
				}
			})
		})
	}
}

func TestInterruptedRepeat(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := raceFixture(t)
		ctx, cancel := context.WithCancel(p.ctx)
		p.ctx = ctx
		p.spare = ctx
		time.AfterFunc(70*time.Second, cancel)
		stopped := false
		_, err := p.do(nil, func(*worker.Conn) (worker.Outcome, error) {
			<-ctx.Done()
			return worker.Outcome{}, ctx.Err()
		}, func(ctx context.Context) (store.Result, error) {
			<-ctx.Done()
			time.Sleep(time.Second)
			stopped = true
			return store.Result{}, ctx.Err()
		}, func(string, error) { t.Error("an interrupted build tried again") })
		if err == nil || !stopped {
			t.Errorf("stopped %t, %v", stopped, err)
		}
		p.background.Wait()
	})
}

func raceFixture(t *testing.T) *Pool {
	p := newPool(t.Context(), Config{Route: "auto", LocalJobs: 1, WorkerSlots: 1, Workers: []string{"gust-a"}}, nil, worker.Hello{})
	p.stopDials = true
	p.patience = time.Minute
	p.mu.Lock()
	h := p.host()
	h.limit = 1
	h.slots = []*slot{{host: h, conn: &transport{cancel: func() {}, conn: &worker.Conn{}, in: nopCloser{}, out: nopCloser{}}}}
	p.file(h)
	p.mu.Unlock()
	return p
}
