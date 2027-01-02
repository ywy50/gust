package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gust/internal/fleet"
	"gust/internal/rustcompile"
	"gust/internal/store"
	"gust/internal/traditional"
	"gust/internal/worker"
)

const rustSocket = "GUST_INTERNAL_RUST_SOCKET"
const rustLauncher = "gust-cargo-rustc"

func IsRustShim() bool {
	return filepath.Base(os.Args[0]) == rustLauncher
}

func RustShim(args []string) int { return compilerShim(args, rustSocket) }

type rustBuild struct {
	context.Context
	cfg           fleet.Config
	store         *store.Store
	opts          options
	tools         sync.Map
	workerLinks   fleet.RustLinks
	localSlots    *fleet.LocalSlots
	scanSlots     chan struct{}
	localPackages []string
	parentEnv     map[string]string
	cpuWarning    sync.Once
	workspace     func() string
	incremental   func(profileDir string) bool
}

type rustPool struct {
	tool rustcompile.Tool
	pool *fleet.Pool
}

func runCargo(ctx context.Context, opts options, args []string) int {
	// Subprocess of "gust cargo run" may invoke gust; outer wrapper belongs to another workspace.
	if name := filepath.Base(os.Getenv("RUSTC_WRAPPER")); name == rustLauncher || name == "gust-rustc" || name == traditional.RustLinkWrapper {
		os.Unsetenv("RUSTC_WRAPPER")
		os.Unsetenv(rustSocket)
		os.Unsetenv(traditional.RustLinkDir)
	}
	o := traditional.Options{Trace: opts.trace, TraceJSON: opts.json, Local: opts.local, NoCache: opts.bypass}
	if opts.json {
		o.IncrementalDisabled = func(reason string) {
			(&build{opts: opts}).report(event{Event: "wrapper", Command: "cargo", Name: "sccache", IncrementalDisabled: true, Reason: reason})
		}
	}
	native := func() int { return traditional.Run(ctx, "cargo", args, o) }
	cfg, err := fleet.LoadPool(opts.names, opts.via)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gust:", err)
		return 2
	}
	if rustc := getenv("GUST_RUSTC", cfg.Rustc); rustc != "" && traditional.CargoAllowsRustc(args) {
		if err := fleet.ValidateRustc(rustc); err != nil {
			fmt.Fprintln(os.Stderr, "gust:", err)
			return 2
		}
		o.CargoRustc = rustc
	}
	if opts.local || opts.bypass || !traditional.CargoAllowsWrapper(args) {
		return native()
	}
	localJobs := cfg.Slots()
	if setting := os.Getenv("GUST_RUST_LOCAL_JOBS"); setting != "" {
		localJobs, err = strconv.Atoi(setting)
		if err != nil || localJobs < 1 || localJobs > fleet.MaxLocalJobs {
			fmt.Fprintln(os.Stderr, "gust: GUST_RUST_LOCAL_JOBS must be between 1 and", fleet.MaxLocalJobs)
			return 2
		}
	}
	if len(cfg.Workers) == 0 || (cfg.Route == "" || cfg.Route == "auto") && traditional.CargoJobs(args, runtime.GOMAXPROCS(0)) <= localJobs {
		if !traditional.CargoLocalCache(o) {
			return native()
		}
		cfg.Workers, cfg.Route = nil, "local"
	}
	// A narrower default would hold back a build with many small crates.
	scanJobs, err := strconv.Atoi(getenv("GUST_RUST_SCAN_JOBS", strconv.Itoa(localJobs)))
	if err != nil || scanJobs < 1 || scanJobs > fleet.MaxLocalJobs {
		fmt.Fprintln(os.Stderr, "gust: GUST_RUST_SCAN_JOBS must be between 1 and", fleet.MaxLocalJobs)
		return 2
	}
	cache, err := store.UserDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, "gust:", err)
		return 2
	}
	s, err := store.Open(cache)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gust:", err)
		return 2
	}
	dir, err := os.MkdirTemp("", "gust-rust-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "gust:", err)
		return 2
	}
	defer os.RemoveAll(dir)
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, "gust:", err)
		return 2
	}
	o.CargoWrapper = filepath.Join(dir, rustLauncher)
	if err := os.Symlink(exe, o.CargoWrapper); err != nil {
		fmt.Fprintln(os.Stderr, "gust:", err)
		return 2
	}
	o.CargoSocket = filepath.Join(dir, "s")
	ln, err := net.Listen("unix", o.CargoSocket)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gust:", err)
		return 2
	}
	buildCtx, cancel := context.WithCancel(ctx)
	b := rustBuild{Context: buildCtx, cfg: cfg, store: s, opts: opts, localSlots: fleet.NewLocalSlots(localJobs),
		scanSlots: make(chan struct{}, scanJobs), parentEnv: rustcompile.Environment(os.Environ()),
		incremental:   traditional.CargoIncremental(args),
		workspace:     sync.OnceValue(func() string { return locateCargoWorkspace(buildCtx, args) }),
		localPackages: strings.FieldsFunc(os.Getenv("GUST_RUST_LOCAL_PACKAGES"), func(c rune) bool { return c == ',' || c == ' ' })}
	if o.CargoRustc != "" {
		b.parentEnv["RUSTC"] = o.CargoRustc
	}
	done := make(chan struct{})
	var handlers sync.WaitGroup
	go func() {
		defer close(done)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			handlers.Go(func() { handleCompiler(b.Context, c, b.compile) })
		}
	}()
	code := native()
	_ = ln.Close()
	<-done
	cancel()
	handlers.Wait()
	b.tools.Range(func(_, value any) bool {
		if p, err := value.(func() (*rustPool, error))(); err == nil {
			p.pool.Close()
		}
		return true
	})
	b.workerLinks.Close()
	return code
}

func locateCargoWorkspace(ctx context.Context, args []string) string {
	var locate []string
	if len(args) != 0 && strings.HasPrefix(args[0], "+") {
		locate = append(locate, args[0])
	}
	locate = append(locate, "locate-project", "--workspace", "--message-format", "plain")
	for i, arg := range args {
		if arg == "--" {
			break
		}
		if arg == "--manifest-path" && i+1 < len(args) {
			locate = append(locate, arg, args[i+1])
		} else if strings.HasPrefix(arg, "--manifest-path=") {
			locate = append(locate, arg)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	data, err := exec.CommandContext(ctx, "cargo", locate...).Output()
	manifest := strings.TrimSuffix(string(data), "\n")
	if err != nil || !filepath.IsAbs(manifest) || filepath.Base(manifest) != "Cargo.toml" {
		return ""
	}
	if actual, err := filepath.EvalSymlinks(manifest); err != nil || actual != manifest {
		return ""
	}
	return filepath.Dir(manifest)
}

func (b *rustBuild) acquire() bool {
	select {
	case b.scanSlots <- struct{}{}:
		return true
	case <-b.Done():
		return false
	}
}

func (b *rustBuild) report(e event) {
	e.Command = "rustc"
	(&build{opts: b.opts}).report(e)
}

func rustLocalReason(cfg fleet.Config) string {
	switch cfg.Route {
	case "local":
		if len(cfg.Workers) == 0 {
			return "local Rust cache miss"
		}
		return "GUST_ROUTE=local"
	case "auto", "":
		return "automatic route selected the client"
	default:
		return "remote worker unavailable"
	}
}

// remember stores what the client compiled, for the next clean build.
func (b *rustBuild) remember(a rustcompile.Action, tool rustcompile.Tool, reply rustcompile.Reply) {
	result, err := a.Collect(b.store, reply)
	if err == nil {
		err = errors.Join(a.VerifyInputs(tool), tool.VerifyRuntime())
	}
	if err == nil {
		err = b.store.Save(a.Key(), result)
	}
	if err != nil {
		b.report(event{Event: "cache", Reason: "could not record Rust result: " + err.Error()})
		return
	}
	b.share(a, result)
}

// share stores a verified result for checkouts in other folders as well.
func (b *rustBuild) share(a rustcompile.Action, result store.Result) {
	shared, ok := a.Shared(b.workspace())
	if !ok {
		return
	}
	result, err := shared.Pack(b.store, result)
	if err == nil {
		err = b.store.Save(shared.Key, result)
	}
	if err != nil {
		b.report(event{Event: "cache", Reason: "could not share Rust result with other folders: " + err.Error()})
	}
}

func nativeMetrics(out worker.Outcome) *RemoteMetrics {
	return &RemoteMetrics{
		ToolSetup: out.ToolSetup.Milliseconds(), ToolSent: out.ToolSent, Connect: out.Connect.Milliseconds(),
		ToolWireSent: out.ToolWireSent,
		Send:         out.Send.Milliseconds(), Receive: out.Receive.Milliseconds(), Schedule: out.Schedule.Milliseconds(),
		Queue: out.Queue.Milliseconds(), Compile: out.Compile.Milliseconds(), Stage: out.Stage.Milliseconds(),
		SpareSent: out.SpareSent, SpareReceived: out.SpareReceived,
	}
}

func (b *rustBuild) compile(req rustRequest, executeLocal func(context.Context) (store.Result, error), record func(context.Context) (*compilerReply, error)) *compilerReply {
	start := time.Now()
	env := rustcompile.Environment(req.Env)
	pkg := env["CARGO_PKG_NAME"]
	p, err := rustcompile.Parse(req.Args)
	if err != nil {
		if err.Error() != "compiler query" {
			b.report(event{Event: "local", Name: p.Name, Package: pkg, Reason: err.Error()})
		}
		_, _ = b.localSlots.Run(b.Context, executeLocal)
		return nil
	}
	var scan, scanWait, probe int64
	local := func(err error) *compilerReply {
		b.report(event{Event: "local", Name: p.Name, Package: pkg, Reason: err.Error(), Scan: scan, ScanWait: scanWait, Probe: probe})
		_, _ = b.localSlots.Run(b.Context, executeLocal)
		return nil
	}
	if env[traditional.RustLinkDir] != "" {
		return local(fmt.Errorf("opt-in Rust link on client"))
	}
	if slices.Contains(b.localPackages, pkg) {
		return local(fmt.Errorf("package selected by GUST_RUST_LOCAL_PACKAGES"))
	}
	if p.Incremental() && b.incremental(p.ProfileDir()) {
		return local(fmt.Errorf("explicit incremental setting"))
	}
	if len(b.cfg.Workers) == 0 && (p.Incremental() || !p.LocalCacheable()) {
		return local(errors.New("incremental compilation, macro or link needs local rustc"))
	}
	value, _ := b.tools.LoadOrStore(req.Compiler, sync.OnceValues(func() (*rustPool, error) {
		tool, err := rustcompile.Inspect(b.Context, req.Compiler)
		if err != nil {
			return nil, err
		}
		pool := fleet.NewRust(b.Context, b.cfg, b.store, tool, b.localSlots, &b.workerLinks)
		pool.Unavailable = func(name string, err error) {
			b.report(event{Event: "unavailable", Worker: name, Reason: err.Error()})
		}
		return &rustPool{tool: tool, pool: pool}, nil
	}))
	tools, err := value.(func() (*rustPool, error))()
	if err != nil {
		return local(err)
	}
	state := p.Incremental() && p.HasState(tools.tool)
	if state && p.Built() {
		return local(errors.New("local incremental state"))
	}
	waitStart := time.Now()
	if !b.acquire() {
		return nil
	}
	scanStart := time.Now()
	scanWait = scanStart.Sub(waitStart).Milliseconds()
	a, err := rustcompile.Plan(b.Context, tools.tool, req.Dir, p, req.Env, b.parentEnv, b.workspace())
	scan = time.Since(scanStart).Milliseconds()
	probe = a.ProbeTime.Milliseconds()
	<-b.scanSlots
	if err != nil {
		return local(err)
	}
	key := a.Key()
	var note string
	// complete switches to the action with all contents after a macro read name.
	complete := func(name, when string) error {
		if !b.acquire() {
			return b.Err()
		}
		defer func() { <-b.scanSlots }()
		full, err := a.WithContents()
		if err != nil {
			return fmt.Errorf("a macro read %s: %w", name, err)
		}
		a, key = full, full.Key()
		note = "a macro read " + name + when + ", so every package file was sent"
		return nil
	}
	restore := func(result store.Result) (rustcompile.Reply, error) {
		reply, err := a.CheckResult(result)
		if err != nil {
			return reply, err
		}
		if err := a.VerifyInputs(tools.tool); err != nil {
			return reply, err
		}
		if err := tools.tool.VerifyRuntime(); err != nil {
			return reply, err
		}
		return reply, b.store.Stage(result.Files, p.OutDir)
	}
	replay := func(key string, result store.Result, err error) *compilerReply {
		var reply rustcompile.Reply
		if err == nil {
			reply, err = restore(result)
		}
		if err != nil {
			b.report(event{Event: "cache", Key: key, Name: p.Name, Package: pkg, Reason: "could not restore Rust result: " + err.Error()})
			return nil
		}
		b.report(event{Event: "hit", Key: key, Name: p.Name, Package: pkg, Cached: true, Duration: time.Since(start).Milliseconds(),
			Scan: scan, ScanWait: scanWait, Probe: probe})
		return &compilerReply{Stdout: reply.Stdout, Stderr: reply.Stderr}
	}
	lookup := func() *compilerReply {
		if result, ok := b.store.Lookup(key); ok {
			return replay(key, result, nil)
		}
		return nil
	}
	if reply := lookup(); reply != nil {
		return reply
	}
	if name, same, ok := a.KnownRead(b.store); ok {
		// After an edit the macro might do without a file that cannot be sent.
		if err := complete(name, " before"); err != nil && same {
			return local(err)
		} else if err == nil {
			if reply := lookup(); reply != nil {
				return reply
			}
		}
	}
	if shared, ok := a.Shared(b.workspace()); ok {
		if result, ok := b.store.Lookup(shared.Key); ok {
			result, err := shared.Unpack(b.store, result)
			if reply := replay(shared.Key, result, err); reply != nil {
				return reply
			}
		}
	}
	reason := rustLocalReason(b.cfg)
	var recorded *compilerReply
	var read atomic.Pointer[rustcompile.ReadError]
	compileLocal := func(ctx context.Context) (store.Result, error) {
		if err := read.Load(); err != nil && len(a.Unsent) != 0 {
			return store.Result{}, err // a worker tries again with all contents
		}
		b.report(event{Event: "local", Name: p.Name, Package: pkg, Reason: reason, Scan: scan, ScanWait: scanWait, Probe: probe})
		// Only a compilation that starts without state gives the action's output.
		if state || !a.Local() {
			return executeLocal(ctx)
		}
		var err error
		recorded, err = record(ctx)
		return store.Result{}, err
	}
	failed := func(host string, err error) {
		var macro *rustcompile.ReadError
		if errors.As(err, &macro) {
			read.Store(macro)
			return
		}
		if errors.Is(err, rustcompile.ErrCPU) {
			b.cpuWarning.Do(func() {
				b.report(event{Event: "warning", Reason: "a worker CPU lacks an instruction used by the Rust compiler or linker. Select a generic Rust compiler with gust workers set --rustc=/absolute/path/to/rustc NAME... or GUST_RUSTC, and use compatible native linker tools"})
			})
			reason = "worker CPU instruction mismatch"
			return
		}
		reason = fmt.Sprintf("worker %s: %v", host, err)
	}
	done, err := tools.pool.DoRust(a, compileLocal, failed)
	if macro := read.Swap(nil); macro != nil && errors.Is(err, rustcompile.ErrRead) {
		if err := a.RememberRead(b.store, macro.Name); err != nil {
			b.report(event{Event: "cache", Reason: "could not record what a macro reads: " + err.Error()})
		}
		if err := complete(macro.Name, ""); err != nil {
			return local(err)
		}
		if reply := lookup(); reply != nil {
			return reply
		}
		done, err = tools.pool.DoRust(a, compileLocal, failed)
	}
	if done.Worker == "" {
		if err == nil && recorded != nil {
			b.remember(a, tools.tool, rustcompile.Reply{Stdout: recorded.Stdout, Stderr: recorded.Stderr})
		}
		return nil
	}
	if err != nil {
		return local(err)
	}
	out, host := done.Outcome, done.Worker
	reply, err := restore(out.Result)
	if err != nil {
		return local(err)
	}
	if err := b.store.Save(key, out.Result); err != nil {
		b.report(event{Event: "cache", Reason: "could not record Rust result: " + err.Error()})
	}
	b.share(a, out.Result)
	b.report(event{Event: "remote", Reason: note, Name: p.Name, Package: pkg, Key: key, Worker: host, Cached: out.Cached,
		Sent: out.Sent, Received: out.Received, WireSent: out.WireSent, WireReceived: out.WireReceived, Duration: time.Since(start).Milliseconds(), Scan: scan, ScanWait: scanWait,
		Probe: probe, RemoteMetrics: nativeMetrics(out)})
	return &compilerReply{Stdout: reply.Stdout, Stderr: reply.Stderr}
}
