package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"time"

	"gust/internal/c3compile"
	"gust/internal/fleet"
	"gust/internal/store"
	"gust/internal/traditional"
)

func runC3(ctx context.Context, opts options, args []string) int {
	start := time.Now()
	exe, err := traditional.Lookup("c3c")
	if err != nil {
		fmt.Fprintln(os.Stderr, "gust:", err)
		return 127
	}
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Env = traditional.CleanEnv()
	b := build{opts: opts}
	pass := func(reason string) int {
		b.report(event{Event: "pass", Command: "c3c", Reason: reason})
		return run(cmd)
	}
	if opts.bypass {
		return pass("cache disabled")
	}
	cache, err := store.UserDir()
	dir, wdErr := os.Getwd()
	if err != nil || wdErr != nil {
		return pass("cannot locate cache or working directory")
	}
	s, err := store.Open(cache)
	if err != nil {
		return pass("cannot open C3 cache")
	}
	p, err := c3compile.Inspect(cache, dir, exe, args)
	if err != nil {
		return pass(err.Error())
	}
	e := event{Command: "c3c", Key: p.Key, Name: p.Output}
	defer func() { e.Duration = time.Since(start).Milliseconds(); b.report(e) }()
	current := func() bool { return p.Current(cache, dir, exe) }
	if r, ok := s.Lookup(p.Key); ok && current() {
		if err := p.Restore(s, dir, r); err == nil {
			s.Touch(p.Key)
			e.Event, e.Cached = "hit", true
			if _, err := os.Stdout.Write(r.Reply); err != nil {
				e.Reason = err.Error()
				return 1
			}
			return 0
		} else {
			b.report(event{Event: "cache", Command: "c3c", Key: p.Key, Name: p.Output, Reason: "could not restore C3 result: " + err.Error()})
		}
	}
	if p.Portable && !opts.local {
		cfg, err := fleet.LoadPool(opts.names, opts.via)
		if err != nil {
			e.Event, e.Reason = "pass", err.Error()
			fmt.Fprintln(os.Stderr, "gust:", err)
			return 2
		}
		if len(cfg.Workers) > 0 && cfg.Route == "remote" {
			retry := func(worker string, err error) {
				b.report(event{Event: "retry", Command: "c3c", Worker: worker, Name: p.Output, Reason: err.Error()})
			}
			done := cfg.C3(ctx, s, dir, exe, p, retry)
			if done.Worker != "" && current() && p.Restore(s, dir, done.Result) == nil {
				e.Event, e.Worker, e.Cached = "remote", done.Worker, done.Cached
				e.Sent, e.Received, e.WireSent, e.WireReceived = done.Sent, done.Received, done.WireSent, done.WireReceived
				e.rustRemoteMetrics = nativeMetrics(done.Outcome)
				if s.Save(p.Key, done.Result) != nil {
					e.Reason = "cache write failed"
				}
				if _, err := os.Stdout.Write(done.Result.Reply); err != nil {
					e.Reason = err.Error()
					return 1
				}
				return 0
			}
			if done.Worker != "" {
				retry(done.Worker, fmt.Errorf("changed inputs or failed C3 restore"))
			}
		}
	}
	e.Event = "local"
	// C3 detects colour on stdout. Preserve that decision when teeing the stream.
	if traditional.IsTerminal(os.Stdout) && !slices.Contains(args, "--ansi=no") && !slices.Contains(args, "--ansi=yes") {
		cmd.Args = append(cmd.Args, "--ansi=yes")
	}
	cmd.Stdin = os.Stdin
	clean := p.Stream(cmd)
	code := runWithStreams(cmd)
	if code != 0 || !clean() {
		e.Reason = "compiler failed or emitted diagnostics"
		return code
	}
	r, err := p.Capture(s, dir, []byte(p.Message))
	if err != nil || !current() || s.Save(p.Key, r) != nil {
		e.Reason = "C3 output or inputs changed, or cache unavailable"
	}
	return 0
}
