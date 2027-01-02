package app

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"gust/internal/cppcompile"
	"gust/internal/fleet"
	"gust/internal/store"
	"gust/internal/traditional"
)

const cppLauncher = "gust-cpp-compiler"
const cppSocket = "GUST_INTERNAL_CPP_SOCKET"

func IsCPPShim() bool { return filepath.Base(os.Args[0]) == cppLauncher }

func CPPShim(args []string) int { return compilerShim(args, cppSocket) }

// outerCPP strips and returns an enclosing Gust build's route (no socket = local only).
func outerCPP() (launcher, sock string) {
	launcher, sock = os.Getenv("CCACHE_PREFIX"), os.Getenv(cppSocket)
	if filepath.Base(launcher) != cppLauncher {
		return "", ""
	}
	os.Unsetenv("CCACHE_PREFIX")
	os.Unsetenv(cppSocket)
	if st, err := os.Stat(sock); err != nil || st.Mode().Type() != os.ModeSocket {
		sock = ""
	}
	return launcher, sock
}

type cppBuild struct {
	ctx     context.Context
	config  fleet.Config
	opts    options
	cache   *store.Store
	tools   sync.Map
	links   fleet.RustLinks
	local   *fleet.LocalSlots
	scans   chan struct{}
	warnCPU sync.Once
	planner cppcompile.Planner
}

type cppTool struct {
	*cppcompile.Tool
	pool *fleet.Pool
}

func cppCommand(exe string) string {
	if cppcompile.IsFilC(exe) {
		return "filc"
	}
	if cppcompile.IsClang(exe) {
		return "clang"
	}
	return "gcc"
}

func runCPP(ctx context.Context, opts options, name string, args []string) int {
	var socket, actionSocket string
	if name == "cmake" && !rebrewWorkersDisabled(opts) {
		var buildDir string
		if len(args) > 1 && args[0] == "--build" {
			buildDir = args[1]
		}
		if code, ok := withRebrewWorkers(ctx, opts, buildDir, func(socket string, env []string) int {
			return runCPPBuild(ctx, opts, name, args, socket, socket, env)
		}); ok {
			return code
		}
		socket = os.Getenv(rebrewSocketEnv)
		actionSocket = os.Getenv(rebrewActionSocketEnv)
	}
	return runCPPBuild(ctx, opts, name, args, socket, actionSocket, nil)
}

func runCPPBuild(ctx context.Context, opts options, name string, args []string, rebrewSocket, actionSocket string, env []string) int {
	o := traditional.Options{
		Trace: opts.trace, TraceJSON: opts.json, Local: opts.local, NoCache: opts.bypass,
		RebrewSocket:       rebrewSocket,
		RebrewActionSocket: actionSocket,
		RebrewEnv:          env,
	}
	run := func() int {
		if name == "turbo" {
			return turboCommand(ctx, opts, args, o)
		}
		return traditional.Run(ctx, name, args, o)
	}
	if !opts.bypass && slices.Contains([]string{"make", "cmake", "ninja", "makepkg"}, name) && usesCosmo(args) {
		// Cosmopolitan's compilers have their own cache beside any other route.
		if wrapper, cleanup, err := prepareCosmoWrapper(); err == nil {
			defer cleanup()
			o.CosmoWrapper = wrapper
		}
	}
	if launcher, sock := outerCPP(); launcher != "" {
		// Nested Gust inherits outer workers, local slots, and session.
		if opts.local || opts.bypass || sock == "" {
			return run()
		}
		if opts.names == "" && opts.via == "" {
			o.CPPLauncher, o.CPPSocket = launcher, sock
			return run()
		}
	}
	if opts.bypass || runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		return run()
	}
	filc := usesFilC(name)
	cacheLocal := filc || name == "turbo"
	if opts.local && !cacheLocal {
		return run()
	}
	for _, explicit := range []string{"CCACHE_PREFIX", "CCACHE_PREFIX_CPP", "DISTCC_HOSTS", "GUST_DISTCC"} {
		if os.Getenv(explicit) != "" {
			return run()
		}
	}
	scans, err := strconv.Atoi(getenv("GUST_CPP_SCAN_JOBS", strconv.Itoa(runtime.NumCPU())))
	if err != nil || scans < 1 || scans > 1024 {
		fmt.Fprintln(os.Stderr, "gust: GUST_CPP_SCAN_JOBS must be between 1 and 1024")
		return 2
	}
	var cfg fleet.Config
	if !opts.local {
		cfg, err = fleet.LoadPool(opts.names, opts.via)
		if err != nil {
			fmt.Fprintln(os.Stderr, "gust:", err)
			return 2
		}
	}
	if len(cfg.Workers) == 0 {
		if !cacheLocal {
			return run()
		}
		cfg.Route = "local"
	}
	cpus := runtime.GOMAXPROCS(0)
	var buildJobs int
	if cfg.Route != "local" {
		switch name {
		case "cmake":
			buildJobs = traditional.CMakeWorkerJobs(args, int(cfg.BuildCapacity(math.MaxInt32)), cpus)
		case "make":
			buildJobs = traditional.MakeWorkerJobs(args, int(cfg.BuildCapacity(math.MaxInt32)))
		}
	}
	if jobs, build := traditional.BuildJobs(name, args, cpus); buildJobs == 0 && build && cfg.Route != "remote" && jobs <= cfg.Slots() {
		// The client can run everything this build starts. Workers would get
		// nothing, so keep the usual route with its ccache.
		if !cacheLocal {
			return run()
		}
		cfg.Route = "local"
	}
	cacheDir, err := store.UserDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, "gust:", err)
		return run()
	}
	cache, err := store.Open(cacheDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gust:", err)
		return run()
	}
	dir, err := os.MkdirTemp("", "gust-gcc-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "gust:", err)
		return run()
	}
	defer os.RemoveAll(dir)
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, "gust:", err)
		return run()
	}
	launcher := filepath.Join(dir, cppLauncher)
	if err := os.Symlink(exe, launcher); err != nil {
		fmt.Fprintln(os.Stderr, "gust:", err)
		return run()
	}
	sock := filepath.Join(dir, "s")
	listener, err := net.Listen("unix", sock)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gust:", err)
		return run()
	}
	o.CPPSocket = sock
	if filc && cfg.Route == "local" {
		o.FilCLauncher = launcher
	} else {
		o.CPPLauncher = launcher
	}
	o.BuildJobs = buildJobs
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	b := cppBuild{ctx: ctx, config: cfg, opts: opts, cache: cache,
		local: fleet.NewLocalSlots(cfg.Slots()), scans: make(chan struct{}, scans)}
	done := make(chan struct{})
	var handlers sync.WaitGroup
	go func() {
		defer close(done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			handlers.Go(func() { handleCompiler(ctx, conn, b.compile) })
		}
	}()
	code := run()
	_ = listener.Close()
	<-done
	cancel()
	handlers.Wait()
	b.tools.Range(func(_, value any) bool {
		if t, err := value.(func() (*cppTool, error))(); err == nil {
			t.pool.Close()
		}
		return true
	})
	b.links.Close()
	return code
}

// configureProbe detects tiny sequential configure checks (latency-bound, keep local).
func configureProbe(p cppcompile.Invocation) bool {
	if strings.HasPrefix(strings.TrimPrefix(filepath.Base(p.Source), "tmp."), "conftest") || p.Object == "/dev/null" {
		return true
	}
	for _, dir := range []string{"/CMakeFiles/CMakeScratch/", "/CMakeFiles/CMakeTmp/", "/meson-private/"} {
		if strings.Contains(p.Source, dir) || strings.Contains(p.Object, dir) {
			return true
		}
	}
	return false
}

func (b *cppBuild) tool(exe, language string) (*cppTool, error) {
	if language != "c++" {
		language = "c"
	}
	load, _ := b.tools.LoadOrStore(exe+"\x00"+language, sync.OnceValues(func() (*cppTool, error) {
		t, err := cppcompile.Inspect(b.ctx, exe, language)
		if err != nil {
			return nil, err
		}
		pool := fleet.NewCPP(b.ctx, b.config, b.cache, t.Bundle, b.local, &b.links)
		pool.Unavailable = func(name string, err error) {
			(&build{opts: b.opts}).report(event{Event: "unavailable", Command: cppCommand(exe), Worker: name, Reason: err.Error()})
		}
		return &cppTool{Tool: t, pool: pool}, nil
	}))
	return load.(func() (*cppTool, error))()
}

func (b *cppBuild) compile(req rustRequest, executeLocal func(context.Context) (store.Result, error), record func(context.Context) (*compilerReply, error)) *compilerReply {
	start := time.Now()
	var p cppcompile.Invocation
	var scan, scanWait int64
	report := func(e event) {
		e.Command, e.Scan, e.ScanWait = cppCommand(req.Compiler), scan, scanWait
		if p.Source != "" {
			e.Name = filepath.Base(p.Source)
		}
		(&build{opts: b.opts}).report(e)
	}
	local := func(err error) *compilerReply {
		report(event{Event: "local", Reason: err.Error()})
		_, _ = b.local.Run(b.ctx, executeLocal)
		return nil
	}
	args, err := cppcompile.Expand(req.Dir, req.Args)
	if err != nil {
		return local(err)
	}
	if p, err = cppcompile.Parse(req.Dir, args); err != nil {
		return local(err)
	}
	if configureProbe(p) {
		return local(errors.New("configure compiler probe"))
	}
	env, err := cppcompile.Environment(req.Env)
	if err != nil {
		return local(err)
	}
	if cppcompile.IsClang(req.Compiler) || cppcompile.IsFilC(req.Compiler) {
		if err := p.ConfigureClang(req.Env, req.Args); err != nil {
			return local(err)
		}
	} else if err := cppcompile.SystemAssembler(req.Env); err != nil {
		return local(err)
	}
	t, err := b.tool(req.Compiler, p.Language)
	if err != nil {
		return local(err)
	}
	select {
	case b.scans <- struct{}{}:
	case <-b.ctx.Done():
		return nil
	}
	scanWait = time.Since(start).Milliseconds()
	scanStart := time.Now()
	action, unchanged, err := b.planner.Plan(b.ctx, t.Tool, req.Dir, args, env, p)
	<-b.scans
	scan = time.Since(scanStart).Milliseconds()
	if err != nil {
		return local(err)
	}
	run := func(ctx context.Context) (*compilerReply, error) {
		if req.Terminal != nil {
			// Recording needs a pipe, which would change the messages.
			_, err := executeLocal(ctx)
			return nil, err
		}
		return record(ctx)
	}
	reply, err := b.produce(t, p, action, unchanged, start, report, run)
	if err == nil && reply != nil && len(reply.Stderr) != 0 && req.Terminal != nil {
		// Silent compiles share one cache entry; only diagnostic output keys terminal width/color.
		reply, err = b.produce(t, p, action.OnTerminal(*req.Terminal), unchanged, time.Now(), report, run)
	}
	if err != nil {
		return local(err)
	}
	return reply
}

// remember stores what the client compiled, for the next clean build.
func (b *cppBuild) remember(p cppcompile.Invocation, key string, unchanged func() error, reply compilerReply) error {
	result, err := p.Collect(b.cache, cppcompile.Reply{Stdout: reply.Stdout, Stderr: reply.Stderr})
	if err == nil {
		err = unchanged()
	}
	if err == nil {
		err = b.cache.Save(key, result)
	}
	return err
}

// produce restores or compiles one action (nil reply + nil err = ran original command locally).
func (b *cppBuild) produce(t *cppTool, p cppcompile.Invocation, a cppcompile.Action, unchanged func() error, start time.Time,
	report func(event), run func(context.Context) (*compilerReply, error)) (*compilerReply, error) {
	key := a.Key()
	restore := func(result store.Result) (*compilerReply, error) {
		messages, err := p.CheckResult(result)
		if err != nil {
			return nil, err
		}
		if err := unchanged(); err != nil {
			return nil, err
		}
		for _, f := range result.Files {
			if err := b.cache.Install(f, "/"+f.Path); err != nil {
				return nil, err
			}
		}
		return &compilerReply{Stdout: messages.Stdout, Stderr: messages.Stderr}, nil
	}
	if result, ok := b.cache.Lookup(key); ok {
		if reply, err := restore(result); err == nil {
			report(event{Event: "hit", Key: key, Cached: true, Duration: time.Since(start).Milliseconds()})
			return reply, nil
		} else {
			report(event{Event: "cache", Key: key, Reason: "could not restore GCC result: " + err.Error()})
		}
	}
	reason := "native C worker unavailable"
	switch b.config.Route {
	case "local":
		reason = "GUST_ROUTE=local"
		if len(b.config.Workers) == 0 {
			reason = "local compiler cache"
		}
	case "auto", "":
		reason = "automatic route selected the client"
	}
	var recorded *compilerReply
	done, err := t.pool.DoCPP(t.Bundle, p, a, func(ctx context.Context) (store.Result, error) {
		if reason, now := localReason(ctx, reason); now {
			report(event{Event: "local", Reason: reason})
		}
		var err error
		recorded, err = run(ctx)
		return store.Result{}, err
	}, func(host string, err error) {
		if errors.Is(err, cppcompile.ErrCPU) {
			b.warnCPU.Do(func() {
				report(event{Event: "warning", Reason: "a worker CPU lacks an instruction used by the C compiler. Use a generic GCC build compatible with the workers"})
			})
			reason = "worker CPU instruction mismatch"
		} else {
			reason = fmt.Sprintf("worker %s: %v", host, err)
		}
	})
	if done.Worker == "" && done.Repeated {
		report(event{Event: "local", Reason: repeatReason(done, reason)})
	}
	if done.Worker == "" {
		if err == nil && recorded != nil {
			if err := b.remember(p, key, unchanged, *recorded); err != nil {
				report(event{Event: "cache", Reason: "could not record GCC result: " + err.Error()})
			}
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	reply, err := restore(done.Result)
	if err != nil {
		return nil, err
	}
	if err := b.cache.Save(key, done.Result); err != nil {
		report(event{Event: "cache", Reason: "could not record GCC result: " + err.Error()})
	}
	var inputs, outputs int64
	for _, file := range a.Files {
		inputs += file.Size
	}
	for _, file := range done.Result.Files {
		outputs += file.Size
	}
	report(event{Event: "remote", Key: key, Worker: done.Worker, Cached: done.Cached,
		InputBytes: inputs, OutputBytes: outputs,
		Sent: done.Sent, Received: done.Received, WireSent: done.WireSent, WireReceived: done.WireReceived, Duration: time.Since(start).Milliseconds(),
		RemoteMetrics: nativeMetrics(done.Outcome)})
	return reply, nil
}
