package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"gust/internal/fleet"
	"gust/internal/gocompile"
	"gust/internal/repro"
	"gust/internal/store"
	"gust/internal/traditional"
)

const goSocket = "GUST_INTERNAL_GO_SOCKET"

func goFlags(flags []string) bool {
	trim := false
	for _, arg := range flags {
		arg = strings.Trim(arg, "'\"")
		if !strings.HasPrefix(arg, "-") {
			continue
		}
		flag, value, _ := strings.Cut(strings.TrimPrefix(arg, "-"), "=")
		switch flag {
		case "trimpath", "-trimpath":
			trim = value == "" || value == "true"
		case "x", "-x", "n", "-n", "C", "-C":
			return false
		}
		for _, option := range []string{"-toolexec", "-gcflags", "-asmflags", "-overlay", "-compiler"} {
			if strings.Contains(arg, option) {
				return false
			}
		}
	}
	return trim
}

func runGo(ctx context.Context, opts options, args []string) int {
	driver, err := traditional.Lookup("go")
	if err != nil {
		fmt.Fprintln(os.Stderr, "gust:", err)
		return 127
	}
	client := &build{opts: opts}
	plain := func(reason string) int {
		client.report(event{Event: "local", Command: "go", Reason: reason})
		return run(exec.CommandContext(ctx, driver, args...))
	}
	if len(args) == 0 || args[0] != "build" || opts.local || opts.bypass || runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		return plain("local Go driver")
	}
	cfg, err := fleet.LoadPool(opts.names, opts.via)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gust:", err)
		return 2
	}
	if len(cfg.Workers) == 0 || cfg.Route == "local" {
		return plain("no active Go workers")
	}
	// Go includes compiler debugging settings in its action ID. Some request
	// extra local files or change code generation after flag parsing.
	for _, key := range []string{"GOCOMPILEDEBUG", "GOCLOBBERDEADHASH", "GOSSAFUNC", "GOSSADIR", "GSHS_LOGFILE", "DEBUG_TRACE_INLHEUR", "GODEBUG"} {
		if os.Getenv(key) != "" {
			return plain("preserving " + key)
		}
	}
	var settings gocompile.Settings
	data, err := exec.CommandContext(ctx, driver, "env", "-json", "GOFLAGS", "GOVERSION", "GOTOOLDIR", "GOOS", "GOARCH", "GOAMD64", "GOEXPERIMENT").Output()
	if err != nil || json.Unmarshal(data, &settings) != nil || !goFlags(append(strings.Fields(settings.GOFLAGS), args[1:]...)) {
		return plain("Go requires an existing -trimpath and default tool flags")
	}
	settings.Epoch, _, err = repro.LookupSourceDateEpoch()
	if err != nil || os.Getenv("BUILD_PATH_PREFIX_MAP") != "" {
		return plain("preserving local reproducibility settings")
	}
	cacheDir, err := store.UserDir()
	if err != nil {
		return plain(err.Error())
	}
	cache, err := store.Open(cacheDir)
	if err != nil {
		return plain(err.Error())
	}
	exe, err := os.Executable()
	if err != nil || strings.Contains(exe, "'") {
		return plain("Go cannot quote launcher")
	}
	dir, err := os.MkdirTemp("", "gust-go-")
	if err != nil {
		return plain(err.Error())
	}
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		return plain(err.Error())
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	b := goBuild{ctx: ctx, client: client, settings: settings, store: cache, slots: fleet.NewLocalSlots(cfg.Slots())}
	var links fleet.RustLinks
	b.start = sync.OnceValues(func() (*gocompile.Tools, error) {
		tools, err := gocompile.Inspect(settings.GOTOOLDIR)
		if err == nil {
			b.pool = fleet.NewGo(ctx, cfg, cache, tools, b.slots, &links)
		}
		return tools, err
	})
	var handlers sync.WaitGroup
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			handlers.Go(func() { handleCompiler(ctx, conn, b.compile) })
		}
	}()
	command := slices.Insert(slices.Clone(args), 1, "-toolexec='"+exe+"' __go-tool")
	cmd := exec.CommandContext(ctx, driver, command...)
	cmd.Env = append(os.Environ(), goSocket+"="+sock)
	code := run(cmd)
	ln.Close()
	<-done
	cancel()
	handlers.Wait()
	if b.pool != nil {
		b.pool.Close()
	}
	links.Close()
	return code
}

type goBuild struct {
	ctx      context.Context
	client   *build
	settings gocompile.Settings
	store    *store.Store
	slots    *fleet.LocalSlots
	start    func() (*gocompile.Tools, error)
	pool     interface {
		DoGo(*gocompile.Tools, *gocompile.Plan, func(context.Context) (store.Result, error), func(string, error)) (fleet.Done, error)
		Close()
	}
}

func (b *goBuild) compile(req rustRequest, execute func(context.Context) (store.Result, error), _ func(context.Context) (*compilerReply, error)) *compilerReply {
	start := time.Now()
	tool := filepath.Base(req.Compiler)
	e := event{Command: "go " + tool}
	reason := "local Go tool"
	local := func(ctx context.Context) (store.Result, error) {
		if reason, now := localReason(ctx, reason); now {
			e.Event, e.Reason = "local", reason
			b.client.report(e)
		}
		return execute(ctx)
	}
	fallback := func(err error) *compilerReply {
		reason = err.Error()
		_, _ = b.slots.Run(b.ctx, local)
		return nil
	}
	if slices.Contains(req.Args, "-V=full") {
		_, _ = execute(b.ctx)
		return nil
	}
	if (tool != "compile" && tool != "asm") || slices.Contains(req.Args, "-std") {
		_, _ = local(b.ctx)
		return nil
	}
	tools, err := b.start()
	if err != nil {
		return fallback(err)
	}
	plan := func() (*gocompile.Plan, error) { return b.settings.Plan(req.Compiler, tools.Bundle.Key(), req.Args) }
	p, err := plan()
	if err != nil {
		return fallback(err)
	}
	e.Name, e.Package = p.Action.Trim, p.Action.Package
	reason = "Go action scheduled locally"
	done, err := b.pool.DoGo(tools, p, local, func(worker string, err error) { reason = fmt.Sprintf("worker %s: %v", worker, err) })
	if done.Worker == "" && done.Repeated {
		e.Event, e.Reason = "local", repeatReason(done, reason)
		b.client.report(e)
	}
	if err != nil || done.Worker == "" {
		return nil
	}
	e.Key = p.Action.Key()
	again, err := plan()
	if err != nil || again.Action.Key() != e.Key || !tools.Unchanged() {
		return fallback(errors.New("Go inputs changed during compilation"))
	}
	for i, f := range done.Result.Files {
		if err := b.store.Install(f, []string{p.Output, p.Header}[i]); err != nil {
			return fallback(err)
		}
	}
	e.Event, e.Worker, e.Cached = "remote", done.Worker, done.Cached
	e.Sent, e.Received, e.WireSent, e.WireReceived = done.Sent, done.Received, done.WireSent, done.WireReceived
	e.Duration, e.RemoteMetrics = time.Since(start).Milliseconds(), nativeMetrics(done.Outcome)
	b.client.report(e)
	return &compilerReply{}
}
