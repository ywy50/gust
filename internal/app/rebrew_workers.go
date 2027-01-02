package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"gust/internal/fleet"
	"gust/internal/rebrewcompile"
)

const rebrewSocketEnv = "GUST_REBREW_SOCKET"
const rebrewActionSocketEnv = "REBREW_ACTION_SOCKET"
const rebrewWorkerCommand = `PATH="$HOME/.local/bin:$PATH" exec rebrew-gust-worker`
const rebrewActionWorkerCommand = `PATH="$HOME/.local/bin:$PATH" exec rebrew toolchain execute-action`

type rebrewWorkers struct {
	config    fleet.Config
	ready     chan string
	opts      options
	active    atomic.Int64
	project   string
	tempRoots []string
}

func rebrewWorkersDisabled(opts options) bool {
	off := opts.names == "off" || opts.names == "" && os.Getenv("GUST_WORKERS") == "off"
	return off || opts.local || opts.bypass || os.Getenv("GUST_ROUTE") == "local" || os.Getenv("GUST_REBREW") == "off"
}

// A Make recipe or shell can invoke Rebrew directly without another Gust call.
func cleanRebrewEnv(opts options) {
	if rebrewWorkersDisabled(opts) {
		os.Unsetenv(rebrewSocketEnv)
		os.Unsetenv(rebrewActionSocketEnv)
	}
}

func withRebrewWorkers(ctx context.Context, opts options, buildDir string, runBuild func(string, []string) int) (int, bool) {
	if rebrewWorkersDisabled(opts) {
		return 0, false
	}
	if os.Getenv(rebrewSocketEnv) != "" || os.Getenv(rebrewActionSocketEnv) != "" {
		// A nested call already has an owning coordinator.
		return 0, false
	}
	mode := os.Getenv("GUST_REBREW")
	if mode != "" && mode != "sortie" {
		return 0, false
	}
	config, err := fleet.Load(opts.names, opts.via)
	if err != nil {
		if mode == "" {
			return 0, false
		}
		fmt.Fprintln(os.Stderr, "gust:", err)
		return 2, true
	}
	if (mode == "" && !config.Rebrew) || len(config.Workers) == 0 || config.Route == "local" {
		return 0, false
	}
	if config.WorkerSlots > 1024 {
		fmt.Fprintln(os.Stderr, "gust: Rebrew needs at most 1024 slots per worker")
		return 2, true
	}
	tmp := os.TempDir()
	if len(tmp) > 65 {
		// A deep project temp directory can exceed the Unix socket path limit.
		tmp = "/tmp"
	}
	dir, err := os.MkdirTemp(tmp, "gust-rebrew-")
	if err != nil {
		return 0, false
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "compiler.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return 0, false
	}
	if err := os.Chmod(socket, 0600); err != nil {
		listener.Close()
		return 0, false
	}
	slots := max(1, config.WorkerSlots)
	workers := rebrewWorkers{config: config, ready: make(chan string, len(config.Workers)*slots), opts: opts}
	workers.project = rebrewProjectDir(buildDir)
	for _, root := range rebrewTempRoots() {
		if real, err := filepath.EvalSymlinks(root); err == nil {
			workers.tempRoots = append(workers.tempRoots, real)
		} else {
			workers.tempRoots = append(workers.tempRoots, root)
		}
	}
	for range slots {
		for _, name := range config.Workers {
			workers.ready <- name
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		var handlers sync.WaitGroup
		defer handlers.Wait()
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			handlers.Go(func() { workers.serve(ctx, conn) })
		}
	}()
	code := runBuild(socket, rebrewcompile.StockEnv(dir, workers.project))
	cancel()
	listener.Close()
	<-done
	return code, true
}

func rebrewProjectDir(buildDir string) string {
	if buildDir == "" {
		buildDir = "."
	}
	start, err := filepath.Abs(buildDir)
	if err != nil {
		return ""
	}
	start, err = filepath.EvalSymlinks(start)
	if err != nil {
		return ""
	}
	for dir := start; ; dir = filepath.Dir(dir) {
		if info, err := os.Stat(filepath.Join(dir, "rebrew-project.toml")); err == nil && info.Mode().IsRegular() {
			return dir
		}
		if filepath.Dir(dir) == dir {
			return start
		}
	}
}

func rebrewTempRoots() []string {
	roots := []string{os.TempDir()}
	if cache, err := os.UserCacheDir(); err == nil {
		roots = append(roots, filepath.Join(cache, "rebrew", "tmp"))
	}
	return roots
}

func (w *rebrewWorkers) serve(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var raw json.RawMessage
	if rebrewcompile.ReadMessage(conn, &raw) != nil {
		return
	}
	var envelope struct{ Protocol string }
	if json.Unmarshal(raw, &envelope) != nil {
		return
	}
	if envelope.Protocol != "" {
		w.serveOffer(ctx, conn, raw)
		return
	}
	var action rebrewcompile.Action
	result := rebrewcompile.Result{Decision: "local"}
	if rebrewcompile.ReadMessage(bytes.NewReader(append(raw, '\n')), &action) == nil && action.Validate() == nil {
		result = w.compile(ctx, action)
	}
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_ = json.NewEncoder(conn).Encode(result)
}

func (w *rebrewWorkers) serveOffer(ctx context.Context, conn net.Conn, raw json.RawMessage) {
	local := rebrewcompile.OfferResult{Version: 1, Decision: "local"}
	result := local
	var offer rebrewcompile.Offer
	var worker string
	var stock bool
	published := make(chan bool, 1)
	if len(raw) < rebrewcompile.MaxOffer &&
		rebrewcompile.ReadFrame(bytes.NewReader(append(raw, '\n')), &offer, rebrewcompile.MaxOffer) == nil &&
		offer.TimeoutMS > 0 && offer.TimeoutMS <= 3_600_000 {
		stock = offer.Protocol == "gust-stock-rebrew"
		if stock {
			offer.Protocol = rebrewcompile.OfferProtocol
		}
		_ = conn.SetReadDeadline(time.Time{})
		ctx, cancel := context.WithTimeout(ctx, time.Duration(offer.TimeoutMS)*time.Millisecond)
		defer cancel()
		go func() {
			var done [1]byte
			n, _ := conn.Read(done[:])
			published <- n == 1 && done[0] == '+'
			cancel()
		}()
		result = w.compileOffer(ctx, offer, local, &worker)
	}
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	writeErr := json.NewEncoder(conn).Encode(result)
	if stock {
		// A validated result can still be rejected during local publication.
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	}
	if result.Decision == "executed" && writeErr == nil && (!stock || <-published) {
		w.trace("rebrew_remote", worker)
	} else if stock || worker != "" {
		w.trace("rebrew_fallback", worker)
	}
}

func (w *rebrewWorkers) compileOffer(ctx context.Context, offer rebrewcompile.Offer, local rebrewcompile.OfferResult, worker *string) rebrewcompile.OfferResult {
	var name string
	select {
	case name = <-w.ready:
		defer func() { w.ready <- name }()
	default:
		return local
	}
	if ctx.Err() != nil {
		return local
	}
	action, err := offer.Prepare(w.project, w.tempRoots)
	if err != nil {
		return local
	}
	*worker = name
	cmd, err := w.config.Exec(ctx, name, rebrewActionWorkerCommand)
	if err != nil {
		return local
	}
	var request bytes.Buffer
	if err := json.NewEncoder(&request).Encode(action); err != nil || request.Len() > rebrewcompile.MaxOfferRequest {
		return local
	}
	cmd.Stdin = &request
	cmd.WaitDelay = 2 * time.Second
	isolateGroup(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return local
	}
	defer w.start(name)()
	// An absent or null exit code cannot certify a successful compilation.
	result := rebrewcompile.OfferResult{ExitCode: -1}
	readErr := readRebrewResult(ctx, stdout, &result, rebrewcompile.MaxOfferResponse)
	if readErr != nil {
		killGroup(cmd)
	}
	if err := cmd.Wait(); err != nil || readErr != nil || result.Validate(action) != nil {
		return local
	}
	return result
}

func (w *rebrewWorkers) compile(ctx context.Context, action rebrewcompile.Action) rebrewcompile.Result {
	local := rebrewcompile.Result{Decision: "local"}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(action.TimeoutMS)*time.Millisecond)
	defer cancel()
	var name string
	select {
	case <-ctx.Done():
		return local
	case name = <-w.ready:
		defer func() { w.ready <- name }()
	}
	cmd, err := w.config.Exec(ctx, name, rebrewWorkerCommand)
	if err != nil {
		w.trace("rebrew_fallback", name)
		return local
	}
	var request bytes.Buffer
	if err := json.NewEncoder(&request).Encode(action); err != nil || request.Len() > rebrewcompile.MaxMessage {
		return local
	}
	cmd.Stdin = &request
	cmd.WaitDelay = 2 * time.Second
	isolateGroup(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		w.trace("rebrew_fallback", name)
		return local
	}
	defer w.start(name)()
	result := rebrewcompile.Result{ExitCode: -1}
	readErr := readRebrewResult(ctx, stdout, &result, rebrewcompile.MaxMessage)
	if readErr != nil {
		cancel()
		killGroup(cmd)
	}
	if err := cmd.Wait(); err != nil || readErr != nil || result.Validate(action) != nil {
		w.trace("rebrew_fallback", name)
		return local
	}
	w.trace("rebrew_remote", name)
	return result
}

// isolateGroup puts the provider in its own process group so a timeout can
// kill descendants that still hold the result pipe.
func isolateGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return killGroup(cmd)
	}
}

func killGroup(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return os.ErrProcessDone
	}
	err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	return err
}

func readRebrewResult(ctx context.Context, stdout io.ReadCloser, result any, limit int64) error {
	// A descendant can retain the write end after the transport exits.
	// Unblock the reader so the caller can Wait and return its worker slot.
	stop := context.AfterFunc(ctx, func() { _ = stdout.Close() })
	defer stop()
	return rebrewcompile.ReadFrame(stdout, result, limit)
}

func (w *rebrewWorkers) start(name string) func() {
	active := w.active.Add(1)
	if w.opts.json {
		reportMu.Lock()
		_ = json.NewEncoder(os.Stderr).Encode(map[string]any{"event": "rebrew_start", "worker": name, "inflight": active})
		reportMu.Unlock()
	}
	return func() { w.active.Add(-1) }
}

func (w *rebrewWorkers) trace(event, name string) {
	reportMu.Lock()
	defer reportMu.Unlock()
	if w.opts.json {
		_ = json.NewEncoder(os.Stderr).Encode(map[string]string{"event": event, "worker": name})
	} else if w.opts.trace {
		fmt.Fprintf(os.Stderr, "gust: %s: %s\n", event, name)
	}
}
