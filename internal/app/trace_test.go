package app

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"gust/internal/fleet"
	"gust/internal/worker"
	"gust/internal/zig"
)

func TestZigWorkerRequestSummary(t *testing.T) {
	p := fleet.New(t.Context(), fleet.Config{Workers: []string{"gust-1"}}, nil, zig.Tool{}, "")
	p.Close()
	log, err := os.CreateTemp(t.TempDir(), "trace")
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	orig := os.Stderr
	defer func() { os.Stderr = orig }()
	os.Stderr = log
	b := build{pool: p, opts: options{json: true}}
	b.report(event{Event: "local"})
	b.report(event{Event: "summary", Local: 1})
	b.opts = options{trace: true}
	b.report(event{Event: "summary", Local: 1})
	b.pool = nil
	b.report(event{Event: "summary", Local: 1})
	data, err := os.ReadFile(log.Name())
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	var summary event
	if len(lines) != 4 || strings.Contains(lines[0], "workers_requested") ||
		json.Unmarshal([]byte(lines[1]), &summary) != nil || summary.WorkersRequested == nil ||
		*summary.WorkersRequested != 0 || summary.Local != 1 ||
		!strings.Contains(lines[2], "0 workers requested") || strings.Contains(lines[3], "workers requested") {
		t.Fatalf("incorrect worker reservation accounting: %s", data)
	}
}

func TestGraphName(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"build-exe", "-rpath", "lib", "--name", "two words", "--listen=-"}, "two words"},
		{nil, ""},
		{[]string{"build-lib", "--name"}, ""},
		{[]string{"build-lib", "--name", "/private/lib"}, ""},
		{[]string{"build-lib", "--name", "--listen=-"}, ""},
		{[]string{"build-lib", "--name", "one", "--name", "two"}, ""},
	} {
		if got := graphName(tc.args); got != tc.want {
			t.Fatalf("%q: got %q, want %q", tc.args, got, tc.want)
		}
	}
}

func TestZigSpans(t *testing.T) {
	log, err := os.CreateTemp(t.TempDir(), "trace")
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	orig := os.Stderr
	defer func() { os.Stderr = orig }()
	os.Stderr = log
	start := time.Now()
	b := build{opts: options{json: true}, began: start.Add(-5 * time.Second)}
	p := zig.Plan{Action: zig.Action{Args: []string{"build-exe"}}, Name: "app", Scan: 3 * time.Millisecond, CPU: 11 * time.Millisecond}
	done := fleet.Done{Worker: "gust-1", Raced: true, RaceAfter: 12 * time.Millisecond, Ready: 4, Lookup: 6 * time.Millisecond,
		Outcome: worker.Outcome{Schedule: 7 * time.Millisecond, Compile: 9 * time.Millisecond, Queue: 8 * time.Millisecond}}
	b.record(start, "remote", "key", p, done, 2*time.Millisecond, "")
	b.record(start, "hit", "key", p, fleet.Done{}, 0, "")
	data, err := os.ReadFile(log.Name())
	if err != nil {
		t.Fatal(err)
	}
	remote, hit, _ := strings.Cut(string(data), "\n")
	for _, field := range []string{`"start_ms":5000`, `"scan_ms":3`, `"ready_jobs":4`, `"lookup_ms":6`, `"schedule_ms":7`, `"queue_ms":8`, `"compile_ms":9`, `"restore_ms":2`, `"raced":true`, `"race_after_ms":12`, `"client_cpu_ms":11`} {
		if !strings.Contains(remote, field) {
			t.Errorf("missing %s in %s", field, remote)
		}
	}
	if !strings.Contains(hit, `"raced":false`) || strings.Contains(hit, "compile_ms") {
		t.Errorf("a hit compiled nothing: %s", hit)
	}
}

// Tests decode traces into event. encoding/json refuses to fill an embedded
// pointer to an unexported type, so those types have to stay exported.
func TestEventRoundTrip(t *testing.T) {
	want := event{Event: "remote", Key: "k", Name: "app", Worker: "gust-1", Scan: 3, WorkersRequested: new(2),
		ZigSpans:       &ZigSpans{Start: 5, Ready: 4, Lookup: 6, Restore: 2, Raced: true, After: 12, CPU: 11},
		RemoteMetrics:  &RemoteMetrics{Send: 1, Receive: 7, Schedule: 8, Queue: 9, Compile: 10, Stage: 13, Connect: 14},
		DiscoveryStats: &fleet.DiscoveryStats{ResultLookups: 15}}
	data, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	var got event
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
}
