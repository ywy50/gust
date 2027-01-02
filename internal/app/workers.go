package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"gust/internal/delta"
	"gust/internal/fleet"
	"gust/internal/relay"
	"gust/internal/report"
	"gust/internal/store"
	"gust/internal/worker"
	"gust/internal/zig"
)

// distcc runs the absolute Gust executable as its SSH transport. Only this
// process owns the remote byte stream. No output may precede the protocol.
func serveDistcc(ctx context.Context, args []string) int {
	self, err := os.Executable()
	if err != nil || os.Getenv("DISTCC_SSH") != self {
		fmt.Fprintln(os.Stderr, "gust: invalid distcc transport selection")
		return 2
	}
	c, err := fleet.Load("", "")
	if err != nil {
		fmt.Fprintln(os.Stderr, "gust:", err)
		return 2
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	cmd, err := c.DistccSession(ctx, args, os.Getenv("GUST_DISTCCD"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "gust:", err)
		return 2
	}
	if os.Getenv("GUST_INTERNAL_DISTCC_TRACE") == "1" || os.Getenv("GUST_TRACE") == "1" {
		fmt.Fprintln(os.Stderr, "gust: distcc   connecting to", args[0])
	}
	return run(cmd)
}

func serve(ctx context.Context) int {
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	s, err := store.Open(home + "/.cache/gust/worker")
	if err == nil {
		defer worker.StopCompilers(s)
		// One process serves every job the client sends to this machine.
		err = relay.Serve(ctx, os.Stdin, os.Stdout, func(relay.Request) (*relay.Command, error) {
			return relay.Conversation(ctx, func(ctx context.Context, in io.Reader, out io.Writer) error {
				return worker.Serve(ctx, s, in, out)
			}), nil
		})
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "gust worker:", err)
		return 1
	}
	return 0
}

// patchBinary applies a stdin binary delta to a local predecessor (bootstrap shell verifies final SHA-256).
func patchBinary(args []string) int {
	if len(args) == 1 && args[0] == "--probe" {
		return 0
	}
	if len(args) != 2 {
		fmt.Fprintln(os.Stderr, "gust patch: expected <base> <out>")
		return 2
	}
	base, err := os.ReadFile(args[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, "gust patch:", err)
		return 1
	}
	patch, err := io.ReadAll(io.LimitReader(os.Stdin, delta.MaxBytes+1))
	if err != nil {
		fmt.Fprintln(os.Stderr, "gust patch:", err)
		return 1
	}
	if len(patch) > delta.MaxBytes {
		fmt.Fprintln(os.Stderr, "gust patch: patch exceeds size limit")
		return 1
	}
	out, err := delta.Decode(base, patch, -1)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gust patch:", err)
		return 1
	}
	if err := os.WriteFile(args[1], out, 0700); err != nil {
		fmt.Fprintln(os.Stderr, "gust patch:", err)
		return 1
	}
	return 0
}

const workersHelp = `USAGE
  gust [--via=HOST] workers [list | set NAME... | check | disconnect | clear] [--json]
  gust workers set --rustc=/absolute/path/to/rustc NAME...
  gust workers set --ranges START..END [NAME...]

COMMANDS
  list        Show your workers without connecting
  set         Replace the selection with these machines
  check       Connect and compare each worker's compiler with yours
  disconnect  Close sessions kept open between builds
  clear       Forget the selection and disconnect. The machines keep running

RANGES
  --ranges    Expand one increasing numeric interval, then any literal names.
              Match the prefix and use equal widths for padded suffixes.
              Without this flag, dots in worker names stay literal.

EXAMPLES
  gust workers set gust-1 gust-2             Use two local Sortie sessions
  gust workers set --ranges gust-01..gust-04 Use four numbered sessions
  GUST_PROVIDER=ssh gust workers set office  Use a machine you can reach over SSH
  gust --via=buildhost workers set gust-1    Reach Sortie over SSH
  gust workers check                         Verify before building
`

func workers(ctx context.Context, opts options, p parsed) (int, error) {
	const enroll = "Enroll sessions with gust workers set NAME..."
	var config fleet.Config
	var err error
	switch p.name {
	case "workers disconnect":
		return disconnect(p.json)
	case "workers clear":
		if err := config.Save(); err != nil {
			return 0, err
		}
		if _, err := fleet.Disconnect(); err != nil {
			return 0, report.As("network", "The sessions close by themselves when idle", err)
		}
		if err := forgetPrograms(); err != nil {
			return 0, err
		}
		return show(config, p.json)
	case "workers set":
		opts.names = strings.Join(p.args, ",")
	}
	load := fleet.Load
	if p.has("--ranges") {
		load = fleet.LoadRanges
	} else if p.name == "workers list" {
		load = fleet.LoadPool
	}
	if config, err = load(opts.names, opts.via); err != nil {
		return 0, report.As("config", enroll, err)
	}
	switch p.name {
	case "workers set":
		config.Rustc = p.values["--rustc"]
		if p.has("--rustc") && config.Rustc == "" {
			return 0, report.New("usage", "Pass an absolute executable path to --rustc", "--rustc requires a path")
		}
		if err := config.Save(); err != nil {
			return 0, report.As("config", "Correct the worker enrollment or compiler path", err)
		}
	case "workers check":
		if len(config.Workers) == 0 {
			return 0, report.New("config", enroll, "no workers configured")
		}
		if err := fleet.ValidateRustc(getenv("GUST_RUSTC", config.Rustc)); err != nil {
			return 0, report.As("config", "Correct the saved compiler or GUST_RUSTC", err)
		}
		return check(ctx, config, p.json)
	}
	return show(config, p.json)
}

type closedReport struct {
	Closed int `json:"closed"`
}

type workerStatus struct {
	Name   string `json:"name"`
	Status string `json:"status"` // open, in use or closed for list, ready or failed for check
	Detail string `json:"detail,omitempty"`
}

type workerReport struct {
	Via     string         `json:"via,omitempty"`
	Rustc   string         `json:"rustc,omitempty"`
	Zig     string         `json:"zig,omitempty"`
	ToolID  string         `json:"toolchain,omitempty"`
	Workers []workerStatus `json:"workers"`
}

func (r workerReport) print(asJSON bool, last string) (int, error) {
	code := 0
	for _, w := range r.Workers {
		if w.Status == "failed" {
			code = 1
		}
	}
	if asJSON {
		if err := json.NewEncoder(os.Stdout).Encode(r); err != nil {
			return 0, err
		}
		return code, nil
	}
	if r.Rustc != "" {
		fmt.Printf("Saved Rust compiler %s\n", r.Rustc)
	}
	fmt.Printf("%-24s  %-8s  %s\n", "WORKER", "STATUS", last)
	for _, w := range r.Workers {
		fmt.Printf("%-24s  %-8s  %s\n", w.Name, w.Status, w.Detail)
	}
	return code, nil
}

// show never opens a session. It only asks the local keeper about its own.
func show(c fleet.Config, asJSON bool) (int, error) {
	if len(c.Workers) == 0 && !asJSON {
		if c.Rustc != "" {
			fmt.Printf("Saved Rust compiler %s\n", c.Rustc)
		}
		fmt.Println("No workers configured. Compiling locally.")
		return 0, nil
	}
	return workerList(c, c.KeptWorkers()).print(asJSON, "PROVIDER")
}

func workerList(c fleet.Config, busy map[string]bool) workerReport {
	if explicit, err := c.Explicit(); err == nil {
		c = explicit
	}
	r := workerReport{Via: c.Via, Rustc: c.Rustc, Workers: []workerStatus{}}
	for _, name := range c.Workers {
		w := workerStatus{Name: name, Status: "closed", Detail: c.Reach()}
		if strings.HasPrefix(name, "[") {
			w.Status = "range"
		} else if active, ok := busy[name]; ok {
			w.Status = "open"
			if active {
				w.Status = "in use"
			}
		}
		r.Workers = append(r.Workers, w)
	}
	return r
}

func disconnect(asJSON bool) (int, error) {
	n, err := fleet.Disconnect()
	if err != nil {
		return 0, report.As("network", "The sessions close by themselves when idle", err)
	}
	if asJSON {
		return 0, json.NewEncoder(os.Stdout).Encode(closedReport{n})
	}
	noun := "sessions"
	if n == 1 {
		noun = "session"
	}
	fmt.Printf("Closed %d kept %s.\n", n, noun)
	return 0, nil
}

func check(ctx context.Context, c fleet.Config, asJSON bool) (int, error) {
	path, err := store.UserDir()
	if err != nil {
		return 0, err
	}
	s, err := store.Open(path)
	if err != nil {
		return 0, err
	}
	exe, err := exec.LookPath(getenv("GUST_ZIG", "zig"))
	if err != nil {
		return 0, report.As("not_found", "Install Zig 0.17.1, or select one with GUST_ZIG", err)
	}
	t, err := zig.Discover(ctx, exe, s.Dir)
	if err != nil {
		return 0, err
	}
	id, err := t.Fingerprint(s.Dir)
	if err != nil {
		return 0, err
	}
	pool := fleet.New(ctx, c, s, t, id)
	defer pool.Close()
	r := workerReport{Via: c.Via, Rustc: c.Rustc, Zig: t.Version, ToolID: id, Workers: []workerStatus{}}
	for i, err := range pool.Check() {
		w := workerStatus{c.Workers[i], "ready", fmt.Sprintf("Zig %s  %.12s", t.Version, id)}
		if err != nil {
			w.Status, w.Detail = "failed", err.Error()
		}
		r.Workers = append(r.Workers, w)
	}
	return r.print(asJSON, "COMPILER")
}
