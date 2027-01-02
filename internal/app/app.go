// Package app coordinates builds, propagating tool exit codes (cache errors never mask failures).
package app

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"gust/internal/fleet"
	"gust/internal/report"
	"gust/internal/store"
	"gust/internal/traditional"
	"gust/internal/upgrade"
	"gust/internal/zig"
)

const help = `gust — give us spare threads

USAGE
  gust [options] zig [arguments...]
  gust [options] make [arguments...]
  gust [options] cmake [arguments...]
  gust [options] ninja [arguments...]
  gust [options] makepkg [arguments...]
  gust [options] autoreconf [arguments...]
  gust [options] ./configure [arguments...]
  gust [options] meson [arguments...]
  gust [options] scons [arguments...]
  gust [options] bitbake [arguments...]
  gust [options] dotnet [arguments...]
  gust [options] msbuild [arguments...]
  gust [options] cargo [arguments...]
  gust [options] go [arguments...]
  gust [options] bazel [arguments...]
  gust [options] buck2 [arguments...]
  gust [options] swift [arguments...]
  gust [options] xcodebuild [arguments...]
  gust [options] turbo [arguments...]
  gust [options] rebrew [arguments...]
  gust [options] hare [arguments...]
  gust [options] c3c [arguments...]
  gust [options] nix [arguments...]
  gust [options] compiler [arguments...]
  gust [options] reprotest [arguments...]
  gust [options] gradle [arguments...]
  gust [options] mvn [arguments...]
  gust [options] sbt [arguments...]
  gust [options] emerge [arguments...]
  gust [options] shell [arguments...]
  gust [options] workers [list | set NAME... | check | disconnect | clear]
  gust cache [stats | prune --max-size SIZE] [--worker NAME] [--json]
  gust cache [verify | clear] [--json]
  gust doctor [--json]
  gust update [--check] [--version TAG] [--from DIR] [--json]
  gust upgrade [--check] [--version TAG] [--from DIR] [--json]
  gust uninstall [--dry-run | --yes] [--json]
  gust completion bash | zsh | fish
  gust schema [COMMAND...]
  gust version [--json]
  gust help [COMMAND]

TOOLS
  zig            Cache Zig artifacts and distribute to enrolled workers
  make           Compile C and C++ on workers or with installed wrappers
  cmake          Configure compiler launchers or build an existing tree
  ninja          Wrap C and C++ drivers found on PATH
  makepkg        Build an Arch Linux package with wrapped compilers
  autoreconf     Generate Autotools files locally
  ./configure    Run local probes before building with gust make
  meson          Wrap named C and C++ drivers during meson compile
  scons          Wrap eligible C and C++ object actions
  bitbake        Let BitBake manage its isolated task environment
  dotnet         Route native compiles from dotnet build or dotnet msbuild
  msbuild        Run installed MSBuild with native compiler workers
  cargo          Use enrolled Rust workers, sccache or the local library cache
  go             Distribute eligible Go package builds with -trimpath
  bazel          Keep Bazel's native cache and execution settings
  buck2          Keep Buck2's native cache and execution platform
  swift          Run the installed Swift driver and SwiftPM locally
  xcodebuild     Run the selected Xcode build locally
  turbo          Cache eligible native compiles inside Turborepo tasks
  nix            Run Nix with its declared inputs and sandbox policy
  rebrew         Run installed Rebrew with its own compiler and isolation
  hare           Cache Hare modules and distribute eligible compiler stages
  c3c            Cache C3 programs and distribute selected objects
  compiler       cc, c++, gcc, g++, clang, clang++, filcc, fil++, rustc,
                 cosmocc, cosmoc++,
                 unknown-unknown-cosmo-cc, unknown-unknown-cosmo-c++,
                 x86_64-unknown-cosmo-cc, x86_64-unknown-cosmo-c++,
                 aarch64-unknown-cosmo-cc or aarch64-unknown-cosmo-c++
  reprotest      Wrap local reprotest builds without altering variations
  gradle         Run Gradle or ./gradlew with its own build cache
  mvn            Run Maven or ./mvnw with the selected extensions
  sbt            Run sbt or ./sbt with its compilation settings
  emerge         Let Portage manage sandboxed compiler caching
  shell          sh, bash, zsh, fish or another installed shell with tool shims

OPTIONS
  -v, --trace          Show each compiler decision on stderr
      --trace=json     Write action and delegation events to stderr
      --workers=NAMES  Use these machines, separated by commas
      --via=HOST       Reach workers through an SSH host
      --local          Skip automatic remote builds
      --no-cache       Run the underlying tool directly
  -h, --help           Show this page

ENVIRONMENT
  GUST_WORKERS      Session names, or off for local compilation
  GUST_VIA          SSH alias of the host that reaches the workers
  GUST_PROVIDER     sortie, ssh or a command with {name} and {script}
  GUST_SORTIE       Sortie executable path on that host
  GUST_ROUTE        Compiler placement: auto, remote or local
  GUST_LOCAL_JOBS   Limit for client compilers while workers are enrolled
  GUST_KEEPALIVE    Idle time for open sessions (default 10m), or off
  GUST_WORKER_SLOTS Streams per worker (0 selects automatically)
  GUST_WORKER_BIN   Linux amd64 Gust executable to upload
  GUST_CONFIG       Worker configuration file
  GUST_CACHE_DIR    Directory for verified compiler outputs
  GUST_ZIG          Zig executable to use
  GUST_ZIG_SHIM     Select auto, go, zig or a trusted executable path
  GUST_TRACE        Set to 1 for traces or json for compiler events
  GUST_CPP_SCAN_JOBS    Maximum simultaneous C and C++ dependency scans
  GUST_LINKER       Native linker: default, auto, mold, lld or wild
  GUST_RUST_LOCAL_JOBS         Maximum simultaneous local Rust compiles
  GUST_RUSTC                   Absolute Rust compiler path for Cargo
  GUST_RUST_SCAN_JOBS          Maximum simultaneous Rust dependency scans
  GUST_RUST_LOCAL_PACKAGES     Cargo package names to keep local
  GUST_RUST_HERMETIC_PACKAGES  Consumers with known self-contained macros
  DISTCC_HOSTS      Trusted distcc hosts for C and C++
  GUST_DISTCC       Set to sortie to use enrolled distcc workers
  GUST_DISTCCD      Absolute distccd path on those workers
  GUST_PORTAGE      Set to ccache to request Portage compiler aliases
  GUST_REBREW       Set to sortie to enable the experimental Rebrew compiler route
  GUST_REBREW_SOCKET Private compiler socket set for compatible Rebrew subprocesses

EXAMPLES
  gust workers set gust-1 gust-2     Remember two trusted workers
  gust workers check                 Verify worker toolchains
  gust zig build                     Build the current project
  gust --trace zig build test        See which tests compiled or hit cache
  gust zig build-obj src/main.zig    Produce an object file
  gust make -j8                      Build eight jobs in parallel
  GUST_DISTCC=sortie gust make       Use enrolled distcc workers
  gust cmake -S . -B build           Configure a CMake build tree
  gust cmake --build build           Build the configured project
  gust ninja -C build                Run Ninja in a build directory
  gust makepkg -s                    Build an Arch Linux package
  gust ./configure CC=gcc            Select GCC for a later gust make
  gust meson compile -C build        Build a configured Meson project
  gust scons -j4                     Build four SCons jobs in parallel
  gust dotnet build                  Build a .NET project or solution
  gust dotnet msbuild build.proj     Run MSBuild through the SDK
  gust msbuild build.proj            Use the standalone MSBuild driver
  gust cargo build --release         Build a release with Cargo
  gust go build -trimpath ./...      Compile Go packages on workers
  gust hare build                    Build with the installed Hare driver
  gust c3c build                     Build a C3 project
  gust bazel build //:app            Build the Bazel app target
  gust buck2 build //:app            Build the Buck2 app target
  gust bash                          Start bash with automatic Gust tool shims
  gust reprotest 'make -j4' 'build/*' Check reproducibility through Gust
  gust ./gradlew build               Use the project's Gradle wrapper
  gust mvn package                   Run Maven's package lifecycle
  gust sbt compile                   Run sbt's compile task
  gust nix build                     Build the selected Nix output
  gust turbo run build               Build a Turborepo workspace
  gust emerge --version              Show the installed Portage version
  gust doctor                        Check this installation
  gust schema                        Describe every command as JSON
  gust cache prune --max-size 10G    Keep the most recent results
  gust cache stats --worker gust-1   Inspect the enrolled worker cache
  gust update --check                Look for a newer release
  gust uninstall --dry-run           Preview removal of the user binary
`

type options struct {
	trace, json, local, bypass bool
	names, via                 string
}

type build struct {
	ctx                            context.Context
	cancel                         context.CancelFunc
	handlers                       sync.WaitGroup
	opts                           options
	dir                            string
	tool                           zig.Tool
	id                             string
	store                          *store.Store
	pool                           *fleet.Pool
	sources                        zig.Sources
	hits, local, remote, fallbacks atomic.Int64
	began                          time.Time
	jobs, moreJobs                 uint64 // automatic Zig job limits without and with a graph of few programs
}

func getenv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// runTool runs a build tool or compiler. It reports false for any other name.
func runTool(ctx context.Context, opts options, name string, args []string) (int, bool) {
	extra := traditional.BuildFrontend(name)
	if extra || slices.Contains([]string{"cargo", "go", "hare", "c3c", "make", "cmake", "ninja", "makepkg", "nix", "dotnet", "msbuild", "cc", "c++", "gcc", "g++", "clang", "clang++", "filcc", "fil++", "rustc", "zig"}, name) {
		if err := traditional.Enter(name); err != nil {
			fmt.Fprintln(os.Stderr, "gust:", err)
			return 126, true
		}
	}
	if extra {
		reason := traditional.DelegateReason(name, args)
		if name == "meson" && reason == "" && !opts.bypass && !traditional.MesonReady(ctx, args[1:]) {
			reason = "Meson may regenerate build files"
		}
		if reason != "" {
			outerCPP()
			(&build{opts: opts}).report(event{Event: "pass", Command: filepath.Base(name), Reason: reason})
			return traditional.Run(ctx, name, args, traditional.Options{NoCache: true}), true
		}
		return runCPP(ctx, opts, name, args), true
	}
	switch name {
	case "go":
		return runGo(ctx, opts, args), true
	case "hare":
		return runHare(ctx, opts, args), true
	case "c3c":
		return runC3(ctx, opts, args), true
	case "gradle", "./gradlew", "mvn", "./mvnw", "sbt", "./sbt":
		return runJVM(ctx, opts, name, args), true
	case "bazel", "buck2":
		return runExecutionClient(opts, name, args), true
	case "swift", "xcodebuild":
		return runSwift(ctx, opts, name, args), true
	case "emerge":
		return runPortage(ctx, opts, args), true
	case "turbo":
		return runTurbo(ctx, opts, args), true
	case "rebrew":
		return runRebrew(ctx, opts, args), true
	case "nix":
		return runNix(opts, args), true
	case "cargo":
		return runCargo(ctx, opts, args), true
	case "dotnet", "msbuild":
		return runMSBuild(ctx, opts, name, args), true
	case "make", "cmake", "ninja", "makepkg", "cc", "c++", "gcc", "g++", "clang", "clang++", "filcc", "fil++":
		return runCPP(ctx, opts, name, args), true
	case "cosmocc", "cosmoc++", "unknown-unknown-cosmo-cc", "unknown-unknown-cosmo-c++",
		"x86_64-unknown-cosmo-cc", "x86_64-unknown-cosmo-c++",
		"aarch64-unknown-cosmo-cc", "aarch64-unknown-cosmo-c++":
		return runCosmo(ctx, opts, name, args), true
	case "rustc":
		return traditional.Run(ctx, name, args, traditional.Options{Trace: opts.trace, TraceJSON: opts.json, Local: opts.local, NoCache: opts.bypass}), true
	case "zig":
		exe, err := traditional.Lookup(zigName())
		if err != nil {
			fmt.Fprintln(os.Stderr, "gust:", err)
			return 127, true
		}
		return runZig(ctx, opts, exe, args), true
	}
	return 0, false
}

func Main(ctx context.Context, args []string, version, revision string) int {
	if len(args) >= 2 && args[0] == "__go-tool" {
		return compilerShim(args[1:], goSocket)
	}
	if len(args) >= 2 && args[0] == "__hare" {
		return hareShim(args[1:])
	}
	if traditional.IsLinkShim() {
		return traditional.LinkShim(ctx, args)
	}
	if len(args) == 2 && args[0] == "__keep" {
		if fleet.Keep(args[1]) != nil {
			return 1
		}
		return 0
	}
	if len(args) == 1 && args[0] == "__relay" {
		if err := fleet.Relay(ctx, os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "gust:", err)
			return 1
		}
		return 0
	}
	if len(args) == 1 && args[0] == "__worker" {
		return serve(ctx)
	}
	if len(args) >= 1 && args[0] == "__patch" {
		return patchBinary(args[1:])
	}
	// distcc runs Gust as "gust HOST distccd --inetd". A host can have the name of a command.
	if len(args) > 2 && args[1] == "distccd" && args[2] == "--inetd" && os.Getenv("GUST_DISTCC") == "sortie" {
		return serveDistcc(ctx, args)
	}
	if len(args) > 0 && args[0] == "__shell-exec" {
		return shellExec(ctx, args[1:])
	}
	if code, ok := traditional.RustLink(ctx, filepath.Base(os.Args[0]), args); ok {
		return code
	}
	trace, _ := strconv.ParseBool(os.Getenv("GUST_TRACE"))
	opts := options{trace: trace, json: os.Getenv("GUST_TRACE") == "json"}
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		if key, val, ok := strings.Cut(args[0], "="); ok && (key == "--workers" || key == "--via") {
			if val == "" {
				return report.Fail(os.Stderr, wantsJSON(args), report.New("usage", "See gust --help", "%s needs a value", key))
			}
			if key == "--workers" {
				opts.names = val
			} else {
				opts.via = val
			}
			args = args[1:]
			continue
		}
		switch args[0] {
		case "-h", "--help":
			fmt.Print(help)
			return 0
		case "--version":
			fmt.Printf("gust %s (%s)\n", version, revision)
			return 0
		case "--trace=json":
			opts.json = true
		case "-v", "--trace":
			opts.trace = true
		case "--local":
			opts.local = true
		case "--no-cache":
			opts.bypass = true
		default:
			flag, _, _ := strings.Cut(args[0], "=")
			var known []string
			for _, o := range globals {
				known = append(known, o.Name)
			}
			return report.Fail(os.Stderr, wantsJSON(args), report.New("usage", suggest(flag, known, "See gust --help"), "unknown option %q", args[0]))
		}
		args = args[1:]
	}
	if len(args) == 0 || (args[0] == "help" && len(args) == 1) {
		fmt.Print(help)
		return 0
	}
	cleanShellEnv()
	cleanRebrewEnv(opts)
	// A page exists only for Gust's own commands. Tools explain themselves.
	if args[0] == "help" {
		args = []string{args[1], "--help"}
	}
	if code, ok := runTool(ctx, opts, args[0], args[1:]); ok {
		return code
	}
	if args[0] == "reprotest" {
		return runReprotest(ctx, opts, args[1:])
	}
	if isShell(args[0]) {
		return runShell(opts, args[0], args[1:])
	}
	code, err := own(ctx, opts, args, version, revision)
	if err != nil {
		return report.Fail(os.Stderr, wantsJSON(args), err)
	}
	return code
}

// pages holds the longer help of commands that have one.
var pages = map[string]string{"workers": workersHelp, "cache": cacheHelp, "doctor": doctorHelp, "completion": completionHelp, "update": upgrade.Help, "upgrade": upgrade.Help, "uninstall": uninstallHelp}

// own dispatches Gust management commands, normalizing errors to kind/hint/exit code.
func own(ctx context.Context, opts options, args []string, version, revision string) (int, error) {
	if slices.Contains(args, "--help") || slices.Contains(args, "-h") {
		page, ok := pages[args[0]]
		if !ok && slices.Contains(top(all), args[0]) {
			page = help
		} else if !ok {
			_, err := parse(args[:1])
			return 0, err
		}
		fmt.Print(page)
		return 0, nil
	}
	p, err := parse(args)
	if err != nil {
		return 0, err
	}
	switch p.first() {
	case "cache":
		return cacheCommand(ctx, opts, p, os.Stdout)
	case "doctor":
		return doctor(ctx, opts, p, version, revision, os.Stdout)
	case "completion":
		completion(strings.TrimPrefix(p.name, "completion "), os.Stdout)
	case "update", "upgrade":
		return 0, upgrade.Run(ctx, args[1:], version, revision)
	case "uninstall":
		return 0, uninstall(ctx, opts, p, os.Stdout, upgrade.Uninstall)
	case "workers":
		return workers(ctx, opts, p)
	case "schema":
		return 0, schema(p, version, os.Stdout)
	case "version":
		return 0, showVersion(p, version, revision, os.Stdout)
	}
	return 0, nil
}

func run(cmd *exec.Cmd) int {
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return runWithStreams(cmd)
}

func runWithStreams(cmd *exec.Cmd) int {
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() {
				return 128 + int(status.Signal())
			}
			return exit.ExitCode()
		}
		fmt.Fprintln(os.Stderr, "gust:", err)
		return 126
	}
	return 0
}

func zigBuildArgs(args []string, config fleet.Config, cpus int) []string {
	workers := uint64(len(config.Workers))
	if workers == 0 || config.Route == "local" || zig.LimitsJobs(args[1:]) {
		return args
	}
	jobs := config.BuildCapacity(math.MaxUint32) // Zig parses -j as u32.
	if jobs <= uint64(cpus) {
		return args
	}
	return slices.Insert(slices.Clone(args), 1, "-j"+strconv.FormatUint(jobs, 10))
}

func runZig(ctx context.Context, opts options, exe string, args []string) int {
	native := func() int { return run(exec.CommandContext(ctx, exe, args...)) }
	if len(args) == 0 || opts.bypass || (!zig.IsCompile(args) && args[0] != "build" && args[0] != "run") {
		return native()
	}
	start := time.Now()
	b := &build{opts: opts, began: start}
	ok, reason := true, ""
	if args[0] == "build" {
		ok, reason = zig.BuildSupported(args[1:])
	} else if slices.Contains(args, "--listen=-") {
		ok, reason = false, "an interactive compiler stays with Zig"
	}
	if !ok {
		if reason != "" {
			b.report(event{Event: "pass", Command: args[0], Reason: reason})
		}
		return native()
	}
	b.ctx, b.cancel = context.WithCancel(ctx)
	defer b.cancel()
	defer func() {
		b.report(event{Event: "summary", Hits: b.hits.Load(), Local: b.local.Load(), Remote: b.remote.Load(), Pass: b.fallbacks.Load(), Duration: time.Since(start).Milliseconds()})
	}()
	code, err := b.start(exe, args)
	if err == nil {
		return code
	}
	b.fallback(err)
	if ctx.Err() != nil {
		return 130
	}
	return native()
}

func (b *build) start(exe string, args []string) (int, error) {
	cache, err := store.UserDir()
	if err != nil {
		return 0, err
	}
	b.store, err = store.Open(cache)
	if err != nil {
		return 0, err
	}
	b.dir, err = os.Getwd()
	if err != nil {
		return 0, err
	}
	b.dir, err = filepath.EvalSymlinks(b.dir)
	if err != nil {
		return 0, err
	}
	var config fleet.Config
	if !b.opts.local {
		if config, err = fleet.LoadPool(b.opts.names, b.opts.via); err != nil {
			fmt.Fprintln(os.Stderr, "gust:", err)
			return 2, nil
		}
		if config.Route == "local" {
			config.Workers = nil
		}
	}
	var shim string
	if args[0] == "build" {
		if zig.Incremental(args[1:]) {
			config.Workers = nil // Every step passes, so extra jobs would only crowd the client.
		}
		cpus := runtime.GOMAXPROCS(0)
		if len(config.Workers) > 0 && watchesExit && !zig.LimitsJobs(args[1:]) {
			b.jobs, b.moreJobs = max(uint64(cpus), config.BuildCapacity(math.MaxUint32)), config.ZigJobs(math.MaxUint32)
		}
		args = zigBuildArgs(args, config, cpus)
		shim, err = shimPath(b.store.Dir)
		if err != nil {
			return 0, err
		}
	}
	var runner *exec.Cmd
	b.tool, b.id, runner, err = zig.Preflight(b.ctx, exe, b.store.Dir, shim, args[1:])
	if err != nil {
		return 0, err
	}
	if len(config.Workers) > 0 {
		b.pool = fleet.New(b.ctx, config, b.store, b.tool, b.id)
		b.pool.Unavailable = func(name string, err error) {
			b.report(event{Event: "unavailable", Worker: name, Reason: err.Error()})
		}
		defer b.pool.Close()
	}
	b.sources.Cache = b.store.Dir
	if runner != nil {
		return b.runGraph(runner)
	}
	p, err := b.sources.Plan(b.tool, b.id, b.dir, args, false)
	if err != nil {
		return 0, err
	}
	_, path, err := b.compile(p)
	if err != nil {
		return 0, err
	}
	if p.Run {
		return run(exec.CommandContext(b.ctx, path, p.RunArgs...)), nil
	}
	return 0, nil
}

func (b *build) compile(p zig.Plan) ([]byte, string, error) {
	start := time.Now()
	key, recorded := p.Key(), true
	if p.Foreign != nil {
		request := key
		if key, recorded = p.Recall(b.store); !recorded {
			key = request
		} else {
			b.store.Touch(request)
		}
	}
	if hit, ok := b.store.Lookup(key); ok && recorded {
		if p.CLibrary != "" {
			if err := p.VerifySources(b.dir); err != nil {
				return nil, "", err
			}
		}
		found := time.Now()
		reply, path, err := b.restore(p, hit, true, true)
		if err == nil {
			b.store.Touch(key)
			b.record(start, "hit", key, p, fleet.Done{}, time.Since(found), "")
			return reply, path, nil
		}
		b.trace("discard   %.12s   %v", key, err)
	}
	var facts []zig.Fact
	var doubt error
	var observed bool
	isolate := p.IsolateC()
	local := func(ctx context.Context) (store.Result, error) {
		ctx = zig.CountCPU(ctx, &p.CPU)
		job := p
		if isolate {
			private, err := os.MkdirTemp(filepath.Join(b.store.Dir, "tmp"), "c-object-")
			if err != nil {
				return store.Result{}, err
			}
			defer os.RemoveAll(private)
			job.Cache = private
		}
		if job.Foreign != nil {
			var result store.Result
			var err error
			result, facts, doubt, err = job.CompileForeign(ctx, b.tool, b.store)
			observed = err == nil
			return result, err
		}
		return job.Compile(ctx, b.tool, b.dir, job.Cache, b.store)
	}
	retry := func(host string, err error) {
		b.report(event{Event: "retry", Key: key, Name: p.Name, Command: p.Args[0], Worker: host, Reason: err.Error()})
	}
	var done fleet.Done
	var err error
	switch {
	case b.pool == nil:
		compiling := time.Now()
		done.Result, err = local(b.ctx)
		done.Compile = time.Since(compiling)
	case p.Local():
		done, err = b.pool.Local(local)
	default:
		done, err = b.pool.DoZig(key, p, local, retry)
	}
	for {
		if err != nil {
			return nil, "", err
		}
		compiled := time.Now()
		// Recheck inputs before staging/saving; concurrent edits fall back to plain Zig.
		if err := p.VerifySources(b.dir); err != nil {
			return nil, "", err
		}
		remote := done.Worker != ""
		reply, path, err := b.restore(p, done.Result, remote || isolate, done.Cached)
		if err != nil {
			if !remote {
				return nil, "", err
			}
			retry(done.Worker, err)
			if done, err = b.pool.Local(local); err != nil {
				return nil, "", err
			}
			continue
		}
		kind, reason := "local", ""
		switch {
		case p.Foreign == nil:
			err = b.store.Save(key, done.Result)
		case doubt != nil:
			reason = "not cached: " + doubt.Error()
		case !observed:
			// Remote and discovered results skip the local Observe pass.
			// Empty notes would match every later Recall.
			reason = "not cached: foreign inputs were not observed"
		default:
			err = p.Remember(b.store, facts, done.Result)
		}
		if err != nil {
			b.trace("cache write failed: %v", err)
		}
		if remote {
			kind = "remote"
			b.pool.RememberResult(key, done)
		}
		if done.Lost != nil {
			b.handlers.Go(func() { b.overtaken(key, p, <-done.Lost) })
		}
		if done.Overtook != "" {
			reason = "finished before " + done.Overtook
		}
		b.record(start, kind, key, p, done, time.Since(compiled), reason)
		return reply, path, nil
	}
}

func (b *build) restore(p zig.Plan, result store.Result, stage, cached bool) ([]byte, string, error) {
	report, err := p.ParseResult(result)
	if err != nil {
		return nil, "", err
	}
	if err := store.Validate(result.Files); err != nil {
		return nil, "", err
	}
	dir := filepath.Join(p.Cache, "o", report.Digest)
	if stage && p.Script {
		if err := report.HasGenerated(b.tool); err != nil {
			return nil, "", err
		}
	}
	if stage || p.Translation() {
		if err := b.store.Restore(result.Files, dir, filepath.Join(p.Cache, "gust", report.Digest+".json")); err != nil {
			return nil, "", err
		}
		if cached {
			result.Reply = report.Cached(result.Reply)
		}
		// Zig expects the compiler to create the script output directory.
		if p.Script {
			if err := os.MkdirAll(filepath.Join(p.Cache, "tmp"), 0755); err != nil {
				return nil, "", err
			}
		}
	}
	if p.Listen {
		return result.Reply, "", nil
	}
	primary, err := p.Publish(b.store, result.Files)
	if err != nil {
		return nil, "", err
	}
	return nil, filepath.Join(dir, primary), nil
}
