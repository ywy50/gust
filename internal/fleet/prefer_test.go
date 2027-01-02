package fleet

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"gust/internal/worker"
)

func TestPreferredWorker(t *testing.T) {
	p := fakePool(t, "gust-1", "gust-2", "gust-3")
	p.auto = false
	var retried []string
	retry := func(name string, _ error) { retried = append(retried, name) }
	busy := fmt.Errorf("%w: %w", worker.ErrAction, worker.ErrBusy)
	broken := fmt.Errorf("%w: no such option", worker.ErrAction)
	run := func(name string, answers ...error) (string, error) {
		retried = nil
		done, err := p.doPreferred(name, nil, func(*worker.Conn) (worker.Outcome, error) {
			err := answers[0]
			answers = answers[1:]
			return worker.Outcome{}, err
		}, retry)
		if len(answers) != 0 {
			t.Errorf("%s: %d attempts are missing", name, len(answers))
		}
		return done.Worker, err
	}
	for range 2 { // Also once it is connected.
		if name, err := run("gust-3", nil); name != "gust-3" || err != nil {
			t.Errorf("used %s: %v", name, err)
		}
	}
	if name, err := run("gust-9", nil); name == "" || err != nil {
		t.Errorf("an unknown worker: %q %v", name, err)
	}
	if name, err := run("gust-3", busy, nil); name == "gust-3" || err != nil || len(retried) != 1 || retried[0] != "gust-3" {
		t.Errorf("a busy compiler: %s after %q: %v", name, retried, err)
	}
	if name, err := run("gust-3", broken); name != "gust-3" || !errors.Is(err, worker.ErrAction) || len(retried) != 0 {
		t.Errorf("a refused job ran again on %s: %v", name, err)
	}

	// All streams of the preferred worker are in use.
	var held []*slot
	for s := p.prefer("gust-3", 0); s != nil; s = p.prefer("gust-3", 0) {
		held = append(held, s)
	}
	if len(held) == 0 {
		t.Fatal("no stream to hold")
	}
	if name, err := run("gust-3", nil); name == "gust-3" || err != nil {
		t.Errorf("waited for %s: %v", name, err)
	}
	time.AfterFunc(20*time.Millisecond, func() { p.release(held[0], nil, nil, nil) })
	if name, err := run("gust-3", nil); name != "gust-3" || err != nil {
		t.Errorf("did not wait a moment: %s %v", name, err)
	}
	for _, s := range held[1:] {
		p.release(s, nil, nil, nil)
	}
}
