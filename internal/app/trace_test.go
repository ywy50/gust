package app

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gust/internal/fleet"
	"gust/internal/shim"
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

func TestCancelledBuildStartsNoCompiler(t *testing.T) {
	dir := t.TempDir()
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, cancelled := range []bool{false, true} {
		b := &build{dir: dir, opts: options{json: true}}
		b.ctx, b.cancel = context.WithCancel(t.Context())
		if cancelled {
			b.cancel()
		}
		client, server := net.Pipe()
		done := make(chan struct{})
		go func() { b.handle(server); close(done) }()
		if err := shim.WriteRequest(client, dir, []string{"build-exe", "--unknown", "--listen=-"}); err != nil {
			t.Fatal(err)
		}
		// An empty reply makes the shim start Zig.
		if reply, err := shim.ReadReply(client); err != nil || (len(reply) == 0) == cancelled {
			t.Errorf("cancelled=%t: reply %q, %v", cancelled, reply, err)
		}
		client.Close()
		<-done
		b.cancel()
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
