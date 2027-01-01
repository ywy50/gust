package fleet

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"testing"

	"gust/internal/store"
	"gust/internal/zig"
)

func TestPreferredWorkerAcrossBuilds(t *testing.T) {
	names := fleetOf(sample)
	pool := func(names []string) *Pool {
		p := New(t.Context(), Config{Workers: names, Route: "remote"}, nil, zig.Tool{}, "")
		t.Cleanup(p.Close)
		return p
	}
	p := pool(names)
	slices.Reverse(names)
	q, smaller := pool(names), pool(names[1:])
	counts := make([]int, sample)
	for i := range 4096 {
		key := store.Sum(fmt.Append(nil, i))
		order := p.preferred(key)
		counts[order]++
		name := p.workerName(order)
		if q.workerName(q.preferred(key)) != name {
			t.Fatalf("reordering moved action %d off %s", i, name)
		}
		if name != names[0] && smaller.workerName(smaller.preferred(key)) != name {
			t.Fatalf("removing another worker moved action %d off %s", i, name)
		}
	}
	for i, count := range counts {
		if count < 160 || count > 350 {
			t.Fatalf("skewed assignment to worker %d: %v", i, counts)
		}
	}
	if p.WorkersRequested()+q.WorkersRequested()+smaller.WorkersRequested() != 0 {
		t.Fatal("ranking contacted workers")
	}
}

func TestJumpGrowth(t *testing.T) {
	counts := make([]int, 32)
	for seed := range uint64(8192) {
		i := jump(seed, len(counts))
		counts[i]++
		if i != len(counts)-1 && jump(seed, len(counts)-1) != i {
			t.Fatalf("appending one worker moved seed %d between old workers", seed)
		}
		if j := jump(seed, math.MaxInt); j < 0 || j >= math.MaxInt {
			t.Fatal("out of range", j)
		}
	}
	for _, count := range counts {
		if count < 160 || count > 350 {
			t.Fatal("skewed jump assignment", counts)
		}
	}
}

func TestSparseReservations(t *testing.T) {
	p := New(t.Context(), Config{Workers: []string{"[gust-1..gust-1000000000]", "gust-extra"}, Route: "remote"}, nil, zig.Tool{}, "")
	defer p.Close()
	key := fixturePlan().Key()
	first, err := p.takeFor(nil, key)
	if err != nil || first.host.order != p.preferred(key) || first.host.order < 10 {
		t.Fatal("wrong sparse position", err)
	}
	defer p.release(first, nil, nil, nil)
	// Bridge adjacent runs, fill the prefix on collision and select the explicit tail.
	for _, pair := range [][2]int{{4, 4}, {2, 2}, {3, 3}, {4, 0}, {0, 1}, {1, 5}, {1000000000, 1000000000}} {
		s := p.reserve(nil, pair[0], nil, false)
		if s == nil || s.host.order != pair[1] {
			t.Fatal("wrong reservation", pair, s)
		}
		defer p.release(s, nil, nil, nil)
		if _, err := p.destination(s.host); err != nil {
			t.Fatal("invalid indexed destination", err)
		}
	}
	if p.WorkersRequested() != 8 || p.firstUnused() != 6 || p.hosts[1000000000].name != "gust-extra" {
		t.Fatal("sparse enrollment grew or lost a member")
	}
}

func TestPreferredWorkerAvailability(t *testing.T) {
	p := fakePool(t, "gust-a", "gust-b", "gust-c")
	p.config.WorkerSlots = 2
	inputs := someInputs(2)
	// Start out of order and reuse this stream for sequential work.
	first := p.reserve(inputs, 2, nil, false)
	if err := p.connect(p.ctx, first); err != nil {
		t.Fatal(err)
	}
	p.release(first, nil, inputs, nil)
	if got := p.reserve(inputs, 0, nil, false); got != first || len(p.hosts) != 1 {
		t.Fatal("affinity opened an unnecessary connection")
	}
	p.release(first, nil, nil, nil)
	for i, err := range p.Check() {
		if err != nil || p.hosts[i].name != p.config.Workers[i] {
			t.Fatal("bulk check lost enrollment order", i, err)
		}
	}
	// A ready worker wins an affinity tie over another worker's input
	// bytes. A busier or excluded worker must still lose.
	for _, pair := range [][2]int{{1, 1}, {1, 2}, {1, 0}} {
		s := p.reserve(inputs, pair[0], nil, false)
		if s == nil || s.host.order != pair[1] {
			t.Fatal("unexpected placement", pair, s)
		}
		defer p.release(s, nil, nil, nil)
	}
	if s := p.reserve(inputs, 1, p.hosts[1], true); s != nil {
		t.Fatal("retry opened another connection")
	}
}

func TestAutomaticAffinityFailover(t *testing.T) {
	p := autoPool(t, 1, "gust-ok", "gust-down")
	key := ""
	for i := range 64 {
		candidate := store.Sum(fmt.Append(nil, i))
		if p.preferred(candidate) == 1 {
			key = candidate
			break
		}
	}
	if key == "" {
		t.Fatal("failed to select the second worker")
	}
	if _, err := p.takeFor(nil, key); !errors.Is(err, ErrLocal) {
		t.Fatal("automatic route skipped a free local slot", err)
	}
	defer p.local.release()
	contacts(t)
	s, err := p.takeFor(nil, key)
	if err != nil || s.host.name != "gust-ok" {
		t.Fatal("failed worker prevented fallback", err)
	}
	p.release(s, nil, nil, nil)
	contacts(t, "gust-down", "gust-ok")
}

func BenchmarkPreferredWorker(b *testing.B) {
	for _, n := range []int{2, 16, 1000000000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			names := []string{"[gust-1..gust-1000000000]"}
			if n <= sample {
				names = fleetOf(n)
			}
			p := New(b.Context(), Config{Workers: names}, nil, zig.Tool{}, "")
			defer p.Close()
			key := fixturePlan().Key()
			b.ReportAllocs()
			for b.Loop() {
				p.preferred(key)
			}
		})
	}
}
