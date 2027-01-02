package app

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"gust/internal/fleet"
	"gust/internal/zig"
)

// reportMu keeps concurrent handler traces from interleaving on stderr.
var reportMu sync.Mutex

type event struct {
	Event               string `json:"event"`
	Key                 string `json:"key,omitempty"`
	Command             string `json:"command,omitempty"`
	Name                string `json:"name,omitempty"`
	Package             string `json:"package,omitempty"`
	Worker              string `json:"worker,omitempty"`
	Cached              bool   `json:"cached"`
	Discovered          bool   `json:"discovered,omitempty"`
	Sent                int64  `json:"sent_bytes"`
	Received            int64  `json:"received_bytes"`
	WireSent            int64  `json:"wire_sent_bytes,omitempty"`
	WireReceived        int64  `json:"wire_received_bytes,omitempty"`
	InputBytes          int64  `json:"input_bytes,omitempty"`
	OutputBytes         int64  `json:"output_bytes,omitempty"`
	Duration            int64  `json:"duration_ms"`
	Scan                int64  `json:"scan_ms,omitempty"`
	ScanWait            int64  `json:"scan_wait_ms,omitempty"`
	Probe               int64  `json:"probe_ms,omitempty"`
	IncrementalDisabled bool   `json:"incremental_disabled,omitempty"`
	Reason              string `json:"reason,omitempty"`
	Hits                int64  `json:"hits,omitempty"`
	Local               int64  `json:"local,omitempty"`
	Remote              int64  `json:"remote,omitempty"`
	WorkersRequested    *int   `json:"workers_requested,omitempty"`
	Pass                int64  `json:"pass,omitempty"`
	Jobs                uint64 `json:"zig_jobs,omitempty"`
	*ZigSpans
	*RemoteMetrics
	*fleet.DiscoveryStats
}

// ZigSpans places one Zig action on the build's clock. Start is the offset
// from the start of the build. Restore ends when the output is published.
type ZigSpans struct {
	Start   int64 `json:"start_ms"`
	Ready   int   `json:"ready_jobs"`
	Lookup  int64 `json:"lookup_ms"`
	Restore int64 `json:"restore_ms"`
	Raced   bool  `json:"raced"`
	After   int64 `json:"race_after_ms"`
	CPU     int64 `json:"client_cpu_ms"`
}

// RemoteMetrics is exported because encoding/json cannot fill an embedded
// pointer to an unexported type.
type RemoteMetrics struct {
	ToolSetup    int64 `json:"tool_setup_ms"`
	ToolSent     int64 `json:"tool_sent_bytes"`
	ToolWireSent int64 `json:"tool_wire_sent_bytes"`
	Send         int64 `json:"send_ms"`
	Receive      int64 `json:"receive_ms"`
	Schedule     int64 `json:"schedule_ms"`
	Queue        int64 `json:"queue_ms"`
	Compile      int64 `json:"compile_ms"`
	Stage        int64 `json:"stage_ms"`
	Connect      int64 `json:"connect_ms"`
	// Uncompressed bytes sent unasked that the other side already had.
	SpareSent     int64 `json:"spare_sent_bytes"`
	SpareReceived int64 `json:"spare_received_bytes"`
}

func (b *build) report(e event) {
	reportMu.Lock()
	defer reportMu.Unlock()
	if e.Event == "summary" && b.pool != nil {
		e.WorkersRequested = new(b.pool.WorkersRequested())
		e.DiscoveryStats = b.pool.DiscoveryStats()
		e.Jobs = b.jobs
	}
	if b.opts.json {
		data, err := json.Marshal(e)
		if err == nil {
			_, _ = os.Stderr.Write(append(data, '\n'))
		}
		return
	}
	if !b.opts.trace && e.Event != "retry" && e.Event != "unavailable" && e.Event != "warning" {
		return
	}
	d := time.Duration(e.Duration) * time.Millisecond
	switch e.Event {
	case "summary":
		workers := ""
		if e.WorkersRequested != nil {
			workers = fmt.Sprintf("   %d workers requested", *e.WorkersRequested)
		}
		fmt.Fprintf(os.Stderr, "gust: summary   %d hits   %d local   %d remote   %d pass-through%s   %s\n", e.Hits, e.Local, e.Remote, e.Pass, workers, d)
	case "remote":
		fmt.Fprintf(os.Stderr, "gust: remote    %.12s   %s %s   %s   cached=%t   sent=%d   received=%d   wire=%d/%d   %s\n", e.Key, e.Command, e.Name, e.Worker, e.Cached, e.Sent, e.Received, e.WireSent, e.WireReceived, d)
	case "retry":
		fmt.Fprintf(os.Stderr, "gust: retrying %s locally after %s (%s)\n", e.Name, e.Worker, e.Reason)
	case "overtaken":
		fmt.Fprintf(os.Stderr, "gust: overtaken %.12s   %s %s   %s   %s   %s\n", e.Key, e.Command, e.Name, e.Worker, d, e.Reason)
	case "unavailable":
		fmt.Fprintf(os.Stderr, "gust: continuing without %s (%s)\n", e.Worker, e.Reason)
	case "script":
		fmt.Fprintf(os.Stderr, "gust: script    %.12s   build.zig   cached=%t   %s\n", e.Key, e.Cached, d)
	case "local", "hit":
		note := ""
		if e.Reason != "" {
			note = "   " + e.Reason
		}
		fmt.Fprintf(os.Stderr, "gust: %-9s %.12s   %s %s   %s%s\n", e.Event, e.Key, e.Command, e.Name, d, note)
	default:
		name := ""
		if e.Event == "pass" && e.Name != "" {
			name = e.Name + "   "
		}
		fmt.Fprintf(os.Stderr, "gust: %-9s %s%s\n", e.Event, name, e.Reason)
	}
}

func (b *build) trace(format string, args ...any) {
	b.report(event{Event: "cache", Reason: fmt.Sprintf(format, args...)})
}

func (b *build) record(start time.Time, kind, key string, p zig.Plan, done fleet.Done, restore time.Duration, reason string) {
	// The build script is Zig's own overhead, so it is not counted among the
	// project's compilations.
	if p.Script {
		b.report(event{Event: "script", Key: key, Command: p.Args[0], Name: p.Name, Cached: kind == "hit", Duration: time.Since(start).Milliseconds()})
		return
	}
	switch kind {
	case "hit":
		b.hits.Add(1)
	case "local":
		b.local.Add(1)
	case "remote":
		b.remote.Add(1)
	}
	var spans *RemoteMetrics
	if kind != "hit" {
		spans = nativeMetrics(done.Outcome)
	}
	b.report(event{Event: kind, Key: key, Command: p.Args[0], Name: p.Name, Scan: p.Scan.Milliseconds(), RemoteMetrics: spans,
		ZigSpans: &ZigSpans{Start: start.Sub(b.began).Milliseconds(), Ready: done.Ready, Lookup: done.Lookup.Milliseconds(), Restore: restore.Milliseconds(), Raced: done.Raced, After: done.RaceAfter.Milliseconds(), CPU: p.CPU.Milliseconds()},
		Worker:   done.Worker, Cached: kind == "hit" || done.Cached, Discovered: done.Discovered, Sent: done.Sent, Received: done.Received, WireSent: done.WireSent, WireReceived: done.WireReceived, Reason: reason, Duration: time.Since(start).Milliseconds()})
}

func (b *build) overtaken(key string, p zig.Plan, a fleet.Attempt) {
	reason := "client finished first"
	if a.Err != nil {
		reason += ", attempt stopped: " + a.Err.Error()
	}
	b.report(event{Event: "overtaken", Key: key, Command: p.Args[0], Name: p.Name, Worker: a.Worker, Cached: a.Cached, Reason: reason,
		Duration: a.Held.Milliseconds(), RemoteMetrics: nativeMetrics(a.Outcome)})
}

// Planning can stop before the build runner's --name option. Report only
// an explicit artifact name, never the unvalidated compiler argument list.
func graphName(args []string) string {
	i := slices.Index(args, "--name")
	if i < 1 || i+1 >= len(args) || slices.Contains(args[i+1:], "--name") {
		return ""
	}
	name := args[i+1]
	if strings.HasPrefix(name, "-") || strings.ContainsAny(name, "/\\\x00\r\n") {
		return ""
	}
	return name
}

func (b *build) fallback(err error, graphArgs ...string) {
	b.fallbacks.Add(1)
	b.report(event{Event: "pass", Name: graphName(graphArgs), Reason: err.Error()})
}
