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
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"gust/internal/cppcompile"
	"gust/internal/fleet"
	"gust/internal/rustcompile"
	"gust/internal/store"
	"gust/internal/traditional"
	"gust/internal/worker"
)

const rustSocket = "GUST_INTERNAL_RUST_SOCKET"
const rustLauncher = "gust-cargo-rustc"

type rustRequest struct {
	Dir, Compiler string
	Args, Env     []string
	Terminal      *cppcompile.Terminal
}

type rustResponse struct {
	Reply *rustcompile.Reply
	Local bool
	// Record asks for the messages of a successful local compilation.
	Record bool
}

func IsRustShim() bool {
	return filepath.Base(os.Args[0]) == rustLauncher
}

func RustShim(args []string) int { return compilerShim(args, rustSocket) }

func compilerShim(args []string, socket string) int {
	if len(args) == 0 {
		return 2
	}
	exe, err := exec.LookPath(args[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 127
	}
	if traditional.CompilerRunsGust(exe) {
		// Inner call asks coordinator itself; holding a slot here would deadlock.
		if err := syscall.Exec(exe, args, os.Environ()); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
		return 126
	}
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, socket+"=")
	})
	dir, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "gust:", err)
		return 126
	}
	reply, record, lease, err := requestRust(os.Getenv(socket), rustRequest{Dir: dir, Compiler: exe, Args: args[1:], Env: env, Terminal: cppcompile.CurrentTerminal()})
	if err != nil {
		fmt.Fprintln(os.Stderr, "gust: compiler coordinator:", err)
		return 126
	}
	if reply != nil {
		_, outErr := os.Stdout.Write(reply.Stdout)
		_, errErr := os.Stderr.Write(reply.Stderr)
		if outErr != nil || errErr != nil {
			return 1
		}
		return 0
	}
	defer lease.Close()
	if record {
		return recordRust(lease, exe, args, env)
	}
	if err := syscall.Exec(exe, args, env); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	return 126
}

// recordRust runs rustc and reports output to coordinator (lease ends on store or exit).
func recordRust(lease *os.File, exe string, args, env []string) int {
	runtime.LockOSThread() // The compiler ends with this thread.
	var reply rustcompile.Reply
	var stdout, stderr bytes.Buffer
	cmd := &exec.Cmd{Path: exe, Args: args, Env: env, Stdin: os.Stdin, SysProcAttr: dieWithParent(),
		Stdout: io.MultiWriter(os.Stdout, &stdout), Stderr: io.MultiWriter(os.Stderr, &stderr)}
	err := cmd.Run()
	var failed *exec.ExitError
	if errors.As(err, &failed) {
		if status, ok := failed.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			// Cargo reports the signal that ended its compiler.
			signal.Reset(status.Signal())
			_ = syscall.Kill(os.Getpid(), status.Signal())
			time.Sleep(time.Second)
		}
		return failed.ExitCode()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 126
	}
	reply.Stdout, reply.Stderr = stdout.Bytes(), stderr.Bytes()
	// Wait for store before exiting (Ninja deletes depfiles immediately after exit).
	if json.NewEncoder(lease).Encode(reply) == nil && syscall.Shutdown(int(lease.Fd()), syscall.SHUT_WR) == nil {
		_, _ = io.Copy(io.Discard, lease)
	}
	return 0
}

func requestRust(addr string, req rustRequest) (*rustcompile.Reply, bool, *os.File, error) {
	conn, err := net.DialTimeout("unix", addr, 2*time.Second)
	if err != nil {
		return nil, false, nil, err
	}
	defer conn.Close()
	_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return nil, false, nil, err
	}
	var reply rustResponse
	if err := json.NewDecoder(io.LimitReader(conn, store.MaxRecord)).Decode(&reply); err != nil {
		return nil, false, nil, err
	}
	if !reply.Local {
		if reply.Reply == nil {
			return nil, false, nil, io.ErrUnexpectedEOF
		}
		return reply.Reply, false, nil, nil
	}
	// Keep local slot held across exec without disturbing Cargo jobserver FDs or exit status.
	lease, err := conn.(*net.UnixConn).File()
	if err != nil {
		return nil, false, nil, err
	}
	_, _, errno := syscall.Syscall(syscall.SYS_FCNTL, lease.Fd(), syscall.F_SETFD, 0)
	if errno != 0 {
		lease.Close()
		return nil, false, nil, errno
	}
	return nil, reply.Record, lease, nil
}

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
			handlers.Go(func() { b.handle(c) })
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

func (b *rustBuild) handle(conn net.Conn) {
	handleCompiler(b.Context, conn, b.compile)
}

func handleCompiler(ctx context.Context, conn net.Conn, compile func(rustRequest, func(context.Context) (store.Result, error), func(context.Context) (*rustcompile.Reply, error)) *rustcompile.Reply) {
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	var req rustRequest
	if err := json.NewDecoder(io.LimitReader(conn, store.MaxRecord)).Decode(&req); err != nil {
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	encoder := json.NewEncoder(conn)
	local := func(context.Context) (store.Result, error) {
		if err := encoder.Encode(rustResponse{Local: true}); err != nil {
			return store.Result{}, err
		}
		_, err := io.Copy(io.Discard, conn)
		return store.Result{}, err
	}
	record := func(context.Context) (*rustcompile.Reply, error) {
		if err := encoder.Encode(rustResponse{Local: true, Record: true}); err != nil {
			return nil, err
		}
		var reply rustcompile.Reply
		if err := json.NewDecoder(io.LimitReader(conn, store.MaxRecord)).Decode(&reply); err != nil {
			return nil, nil // It failed, and Cargo already has its messages.
		}
		_, err := io.Copy(io.Discard, conn)
		return &reply, err
	}
	reply := compile(req, local, record)
	if reply != nil {
		_ = encoder.Encode(rustResponse{Reply: reply})
	}
}

func (b *rustBuild) acquire(slots chan struct{}) bool {
	select {
	case slots <- struct{}{}:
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
	}
}

func nativeMetrics(out worker.Outcome) *rustRemoteMetrics {
	return &rustRemoteMetrics{
		ToolSetup: out.ToolSetup.Milliseconds(), ToolSent: out.ToolSent, Connect: out.Connect.Milliseconds(),
		ToolWireSent: out.ToolWireSent,
		Send:         out.Send.Milliseconds(), Receive: out.Receive.Milliseconds(), Schedule: out.Schedule.Milliseconds(),
		Queue: out.Queue.Milliseconds(), Compile: out.Compile.Milliseconds(), Stage: out.Stage.Milliseconds(),
	}
}

func (b *rustBuild) compile(req rustRequest, executeLocal func(context.Context) (store.Result, error), record func(context.Context) (*rustcompile.Reply, error)) *rustcompile.Reply {
	start := time.Now()
	env := rustcompile.Environment(req.Env)
	pkg := env["CARGO_PKG_NAME"]
	args, removed := rustcompile.ForRemote(req.Args)
	p, err := rustcompile.Parse(args)
	if err != nil {
		if err.Error() != "compiler query" {
			b.report(event{Event: "local", Name: p.Name, Package: pkg, Reason: err.Error()})
		}
		_, _ = b.localSlots.Run(b.Context, executeLocal)
		return nil
	}
	var scan, scanWait, probe int64
	local := func(err error) *rustcompile.Reply {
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
	if removed && b.parentEnv["CARGO_INCREMENTAL"] == "1" {
		return local(fmt.Errorf("explicit CARGO_INCREMENTAL=1"))
	}
	if len(b.cfg.Workers) == 0 && (removed || !p.LocalCacheable()) {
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
	waitStart := time.Now()
	if !b.acquire(b.scanSlots) {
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
	if result, ok := b.store.Lookup(key); ok {
		if reply, err := restore(result); err == nil {
			b.report(event{Event: "hit", Key: key, Name: p.Name, Package: pkg, Cached: true, Duration: time.Since(start).Milliseconds(),
				Scan: scan, ScanWait: scanWait, Probe: probe, IncrementalDisabled: removed})
			return &reply
		}
	}
	reason := rustLocalReason(b.cfg)
	var recorded *rustcompile.Reply
	done, err := tools.pool.DoRust(a, func(ctx context.Context) (store.Result, error) {
		b.report(event{Event: "local", Name: p.Name, Package: pkg, Reason: reason, Scan: scan, ScanWait: scanWait, Probe: probe})
		// An incremental compilation has other arguments than the action.
		if removed || !a.Local() {
			return executeLocal(ctx)
		}
		var err error
		recorded, err = record(ctx)
		return store.Result{}, err
	}, func(host string, err error) {
		if errors.Is(err, rustcompile.ErrCPU) {
			b.cpuWarning.Do(func() {
				b.report(event{Event: "warning", Reason: "a worker CPU lacks an instruction used by the Rust compiler or linker. Select a generic Rust compiler with gust workers set --rustc=/absolute/path/to/rustc NAME... or GUST_RUSTC, and use compatible native linker tools"})
			})
			reason = "worker CPU instruction mismatch"
			return
		}
		reason = fmt.Sprintf("worker %s: %v", host, err)
	})
	if done.Worker == "" {
		if err == nil && recorded != nil {
			b.remember(a, tools.tool, *recorded)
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
	b.report(event{Event: "remote", Name: p.Name, Package: pkg, Key: key, Worker: host, Cached: out.Cached,
		Sent: out.Sent, Received: out.Received, WireSent: out.WireSent, WireReceived: out.WireReceived, Duration: time.Since(start).Milliseconds(), Scan: scan, ScanWait: scanWait,
		Probe: probe, IncrementalDisabled: removed, rustRemoteMetrics: nativeMetrics(out)})
	return &reply
}
