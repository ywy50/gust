// Uploadbench compares how fast one large file reaches a worker through Gust
// and through plain provider sessions. See docs/designs/large-uploads.md.
//
//	uploadbench -worker gust-1 -gust main=bin/gust -rounds 3
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type result struct {
	Round     int     `json:"round"`
	Treatment string  `json:"treatment"`
	Data      string  `json:"data"`
	Bytes     int     `json:"bytes"`
	Wire      int64   `json:"wire_bytes,omitempty"`
	MS        int64   `json:"ms"`
	SendMS    int64   `json:"send_ms,omitempty"`
	MBps      float64 `json:"mb_per_s"`
	Load      string  `json:"load,omitempty"`
	Error     string  `json:"error,omitempty"`
}

// content returns bytes that no earlier run has sent, so that a worker cannot
// already have them.
func content(kind string, size int, seed ...any) []byte {
	r := rand.NewChaCha8(sha256.Sum256(fmt.Append(nil, seed...)))
	if kind == "random" {
		data := make([]byte, size)
		_, _ = r.Read(data)
		return data
	}
	words := make([]string, 4096)
	for i := range words {
		words[i] = fmt.Sprintf("%x", r.Uint64()>>(20+r.Uint64()%30))
	}
	data := make([]byte, 0, size+32)
	for len(data) < size {
		n := r.Uint64()
		// A skewed choice repeats some words far more often, like real text.
		data = append(data, words[(n%64)*(n>>8%64)]...)
		data = append(data, " \n"[n>>20%8/7])
	}
	return data[:size]
}

const buildZig = `const std = @import("std");
pub fn build(b: *std.Build) void {
    const object = b.addObject(.{ .name = "upload", .root_module = b.createModule(.{
        .root_source_file = b.path("main.zig"),
        .target = b.resolveTargetQuery(.{ .cpu_arch = .x86_64, .os_tag = .linux, .abi = .musl }),
        .optimize = .ReleaseSmall,
        .strip = true,
    }) });
    b.getInstallStep().dependOn(&b.addInstallFile(object.getEmittedBin(), "upload.o").step);
}
`

type event struct {
	Event    string `json:"event"`
	Worker   string `json:"worker"`
	Cached   bool   `json:"cached"`
	Reason   string `json:"reason"`
	Sent     int64  `json:"sent_bytes"`
	Wire     int64  `json:"wire_sent_bytes"`
	Duration int64  `json:"duration_ms"`
	Connect  int64  `json:"connect_ms"`
	Schedule int64  `json:"schedule_ms"`
	Stage    int64  `json:"stage_ms"`
	Queue    int64  `json:"queue_ms"`
	Compile  int64  `json:"compile_ms"`
	Receive  int64  `json:"receive_ms"`
	Send     int64  `json:"send_ms"`
}

// transfer reads the trace of one build and refuses anything but one fresh
// compile on the named worker that received the whole file.
func transfer(trace []byte, worker string, size int) (event, int64, error) {
	var found *event
	for line := range bytes.Lines(trace) {
		var e event
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		switch e.Event {
		case "remote":
			if found != nil {
				return e, 0, errors.New("more than one remote job")
			}
			found = &e
		case "local", "hit", "retry", "pass", "unavailable", "overtaken":
			return e, 0, fmt.Errorf("unexpected %s event: %s", e.Event, e.Reason)
		}
	}
	if found == nil {
		return event{}, 0, errors.New("no remote job")
	}
	e := *found
	if e.Worker != worker || e.Cached || e.Sent < int64(size) {
		return e, 0, fmt.Errorf("worker %q cached=%t sent=%d", e.Worker, e.Cached, e.Sent)
	}
	return e, e.Duration - e.Connect - e.Schedule - e.Stage - e.Queue - e.Compile - e.Receive, nil
}

func gust(ctx context.Context, exe, worker string, data []byte) (event, int64, error) {
	dir, err := os.MkdirTemp("", "uploadbench-")
	if err != nil {
		return event{}, 0, err
	}
	defer os.RemoveAll(dir)
	for name, text := range map[string][]byte{
		"build.zig": []byte(buildZig), "big.bin": data,
		"main.zig": []byte("export fn first() u8 {\n    return @embedFile(\"big.bin\")[0];\n}\n"),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), text, 0600); err != nil {
			return event{}, 0, err
		}
	}
	cmd := exec.CommandContext(ctx, exe, "--trace=json", "zig", "build", "-j1")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GUST_ROUTE=remote", "GUST_WORKERS="+worker, "GUST_KEEPALIVE=off", "GUST_CACHE_DIR="+filepath.Join(dir, "gust"))
	var trace bytes.Buffer
	cmd.Stderr = &trace
	if err := cmd.Run(); err != nil {
		return event{}, 0, fmt.Errorf("%w: %.300s", err, trace.Bytes())
	}
	return transfer(trace.Bytes(), worker, len(data))
}

// plain sends the parts through one session each, all at once.
func plain(ctx context.Context, provider []string, worker string, parts [][]byte) (time.Duration, error) {
	type session struct {
		in  io.WriteCloser
		out *bufio.Reader
		cmd *exec.Cmd
	}
	sessions := make([]session, len(parts))
	for i := range parts {
		args := append(slices.Clone(provider[1:]), "exec", worker, "--", "echo ready; exec sha256sum")
		cmd := exec.CommandContext(ctx, provider[0], args...)
		in, err := cmd.StdinPipe()
		if err != nil {
			return 0, err
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			return 0, err
		}
		if err := cmd.Start(); err != nil {
			return 0, err
		}
		defer func() { _ = in.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() }()
		sessions[i] = session{in, bufio.NewReader(out), cmd}
	}
	for _, s := range sessions {
		if line, err := s.out.ReadString('\n'); err != nil || line != "ready\n" {
			return 0, fmt.Errorf("session answered %q: %v", line, err)
		}
	}
	start := time.Now()
	errs := make([]error, len(parts))
	var wg sync.WaitGroup
	for i, s := range sessions {
		wg.Go(func() {
			if _, err := s.in.Write(parts[i]); err != nil {
				errs[i] = err
				return
			}
			_ = s.in.Close()
			sum := sha256.Sum256(parts[i])
			if line, err := s.out.ReadString('\n'); err != nil || !strings.HasPrefix(line, hex.EncodeToString(sum[:])) {
				errs[i] = fmt.Errorf("wrong digest %q: %v", line, err)
			}
		})
	}
	wg.Wait()
	return time.Since(start), errors.Join(errs...)
}

func main() {
	type treatment struct{ name, path string }
	var treatments []treatment
	flag.Func("gust", "NAME=PATH of a Gust binary, repeatable", func(text string) error {
		name, path, ok := strings.Cut(text, "=")
		path, err := filepath.Abs(path)
		if !ok || err != nil {
			return errors.New("expected NAME=PATH")
		}
		treatments = append(treatments, treatment{name, path})
		return nil
	})
	worker := flag.String("worker", "", "enrolled worker")
	provider := flag.String("provider", "sortie", "command that runs exec WORKER -- SCRIPT")
	rounds := flag.Int("rounds", 3, "rounds")
	size := flag.Int("size", 64<<20, "bytes per file")
	kinds := flag.String("data", "random,text", "kinds of data")
	plains := flag.String("plain", "1,4", "numbers of plain sessions, or empty")
	seed := flag.String("seed", "", "text that makes the files new to the worker")
	flag.Parse()
	if *worker == "" || *seed == "" || *rounds < 1 || *size < 1 {
		flag.Usage()
		os.Exit(2)
	}
	for _, n := range strings.FieldsFunc(*plains, func(r rune) bool { return r == ',' }) {
		treatments = append(treatments, treatment{"plain-" + n, ""})
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	out, failed := json.NewEncoder(os.Stdout), false
	for round := range *rounds {
		for _, kind := range strings.Split(*kinds, ",") {
			for i := range treatments {
				t := treatments[(round+i)%len(treatments)]
				data := content(kind, *size, *seed, round, t.name, kind)
				load, _ := os.ReadFile("/proc/loadavg")
				r := result{Round: round + 1, Treatment: t.name, Data: kind, Bytes: len(data), Load: strings.SplitN(string(load)+" ", " ", 2)[0]}
				var err error
				if n, ok := strings.CutPrefix(t.name, "plain-"); ok && t.path == "" {
					var count int
					if _, err = fmt.Sscan(n, &count); err == nil && count > 0 {
						var d time.Duration
						d, err = plain(ctx, strings.Fields(*provider), *worker, slices.Collect(slices.Chunk(data, (len(data)+count-1)/count)))
						r.MS = d.Milliseconds()
					}
				} else {
					var e event
					e, r.MS, err = gust(ctx, t.path, *worker, data)
					r.Wire, r.SendMS = e.Wire, e.Send
				}
				if err != nil {
					r.Error, failed = err.Error(), true
				} else if r.MS > 0 {
					r.MBps = float64(len(data)) / 1e3 / float64(r.MS)
				}
				_ = out.Encode(r)
				if ctx.Err() != nil {
					os.Exit(1)
				}
			}
		}
	}
	if failed {
		os.Exit(1)
	}
}
