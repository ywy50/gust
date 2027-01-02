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
	"strings"
	"sync"
	"time"

	"gust/internal/fleet"
	"gust/internal/harecompile"
	"gust/internal/store"
	"gust/internal/traditional"
)

type hareBuild struct {
	ctx   context.Context
	opts  options
	cfg   fleet.Config
	cache *store.Store
	paths map[string]string
	local *fleet.LocalSlots
	init  sync.Once
	tools *harecompile.Tools
	err   error
	pool  *fleet.Pool
	links fleet.RustLinks
	ssa   sync.Map
}

func hareShim(args []string) int {
	// Hare uses execveat. Linux hands the interpreter a /dev/fd/N name.
	script, _ := filepath.EvalSymlinks(args[0])
	dir, path, ok := strings.Cut(os.Getenv("PATH"), ":")
	name := filepath.Base(script)
	actualDir, _ := filepath.EvalSymlinks(dir)
	if !ok || (name != "harec" && name != "qbe") || filepath.Join(actualDir, name) != script {
		return 2
	}
	os.Setenv("PATH", path)
	const socket = "GUST_INTERNAL_HARE_SOCKET"
	os.Setenv(socket, filepath.Join(dir, "s"))
	args[0] = name
	return compilerShim(args, socket)
}

// Hare includes each resolved executable's timestamp in its cache key.
// A kernel interpreter line retains both argv and HARE_TD_a::b variables.
func hareLaunchers(dir, exe string) (map[string]string, error) {
	if !filepath.IsAbs(exe) || !filepath.IsAbs(dir) || len(exe) > 230 || strings.ContainsAny(exe, " \r\n\t") || strings.Contains(dir, ":") {
		return nil, errors.New("cannot launch Hare compiler here")
	}
	paths := map[string]string{}
	for _, name := range []string{"harec", "qbe"} {
		path, err := exec.LookPath(name)
		if err != nil || !filepath.IsAbs(path) {
			return nil, errors.New("Hare tool missing or relative")
		}
		info, err := os.Stat(path)
		target := filepath.Join(dir, name)
		if err != nil || os.WriteFile(target, []byte("#!"+exe+" __hare\n"), 0700) != nil || os.Chtimes(target, info.ModTime(), info.ModTime()) != nil {
			return nil, errors.New("cannot stage Hare launchers")
		}
		paths[name] = path
	}
	return paths, nil
}

func hareSupported(args []string) bool {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" || len(args) == 0 || args[0] != "build" {
		return false
	}
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		switch key {
		case "HAREC", "QBE", "HARECFLAGS", "QBEFLAGS", "BUILD_PATH_PREFIX_MAP", "GLIBC_TUNABLES":
			return false
		}
		if strings.HasPrefix(key, "LD_") || strings.HasPrefix(key, "HARE_TD_") {
			return false
		}
	}
	_, err := os.Stat("/etc/ld.so.preload")
	return os.IsNotExist(err)
}

func runHare(ctx context.Context, opts options, args []string) int {
	driver, err := traditional.Lookup("hare")
	if err != nil {
		fmt.Fprintln(os.Stderr, "gust:", err)
		return 127
	}
	cmd := exec.CommandContext(ctx, driver, args...)
	native := func(reason string) int {
		(&build{opts: opts}).report(event{Command: "hare", Event: "pass", Reason: reason})
		return run(cmd)
	}
	if opts.bypass || !hareSupported(args) {
		return native("original Hare driver or explicit tool settings")
	}
	cfg, err := fleet.LoadPool(opts.names, opts.via)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gust:", err)
		return 2
	}
	if opts.local || len(cfg.Workers) == 0 {
		cfg.Route = "local"
	}
	path, err := store.UserDir()
	if err != nil {
		return native(err.Error())
	}
	cache, err := store.Open(path)
	if err != nil {
		return native(err.Error())
	}
	dir, err := os.MkdirTemp("", "gust-hare-")
	if err != nil {
		return native(err.Error())
	}
	defer os.RemoveAll(dir)
	exe, _ := os.Executable()
	paths, err := hareLaunchers(dir, exe)
	if err != nil {
		return native(err.Error())
	}
	listener, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		return native(err.Error())
	}
	buildCtx, cancel := context.WithCancel(ctx)
	b := hareBuild{ctx: buildCtx, opts: opts, cfg: cfg, cache: cache, paths: paths, local: fleet.NewLocalSlots(cfg.Slots())}
	var handlers sync.WaitGroup
	handlers.Go(func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			handlers.Go(func() { handleCompiler(buildCtx, conn, b.compile) })
		}
	})
	cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
	code := run(cmd)
	listener.Close()
	cancel()
	handlers.Wait()
	if b.pool != nil {
		b.pool.Close()
		b.links.Close()
	}
	return code
}

func (b *hareBuild) compile(req rustRequest, execute func(context.Context) (store.Result, error), record func(context.Context) (*compilerReply, error)) *compilerReply {
	start := time.Now()
	stage := filepath.Base(req.Compiler)
	e := event{Command: stage}
	report := func(kind, reason string) {
		e.Event, e.Reason, e.Duration = kind, reason, time.Since(start).Milliseconds()
		(&build{opts: b.opts}).report(e)
	}
	local := func(reason string) *compilerReply {
		report("local", reason)
		_, _ = b.local.Run(b.ctx, execute)
		return nil
	}
	if b.paths[stage] != req.Compiler {
		return local("compiler selection changed")
	}
	b.init.Do(func() {
		b.tools, b.err = harecompile.Inspect(b.ctx, b.paths)
		if b.err == nil {
			b.pool = fleet.NewHare(b.ctx, b.cfg, b.cache, b.tools, b.local, &b.links)
		}
	})
	if b.err != nil {
		return local(b.err.Error())
	}
	// Only forward SSA from a known module invocation. In particular,
	// harec without -M can embed checkout paths in runtime strings.
	var expectedSSA string
	if stage == "qbe" && len(req.Args) > 0 {
		hash, ok := b.ssa.Load(req.Args[len(req.Args)-1])
		if !ok {
			return local("unverified Hare SSA producer")
		}
		expectedSSA = hash.(string)
	}
	p, err := harecompile.Prepare(b.cache, b.tools.Key(), stage, req.Args, req.Env, expectedSSA)
	if err != nil {
		return local(err.Error())
	}
	e.Key, e.Name = p.Key(), p.Namespace
	rememberSSA := func() {
		if stage == "harec" {
			b.ssa.Store(p.SSA.Path, p.SSA.Hash)
		}
	}
	if err := b.tools.Verify(); err != nil {
		return local(err.Error())
	}
	if r, ok := b.cache.Lookup(e.Key); ok {
		if err := p.Install(b.cache, r); err == nil {
			rememberSSA()
			e.Cached = true
			report("hit", "")
			return &compilerReply{}
		}
		report("cache", "could not restore Hare result: "+err.Error())
	}
	reason := "client selected"
	done, err := b.pool.DoHare(b.tools, p, func(ctx context.Context) (store.Result, error) {
		if reason, now := localReason(ctx, reason); now {
			report("local", reason)
		}
		reply, err := record(ctx)
		if err == nil && reply != nil && len(reply.Stdout)+len(reply.Stderr) == 0 {
			r, err := p.Record(b.cache)
			if err = errors.Join(err, p.Verify(), b.tools.Verify()); err == nil {
				rememberSSA()
				err = b.cache.Save(e.Key, r)
			}
			if err != nil {
				report("cache", err.Error())
			}
		}
		return store.Result{}, err
	}, func(host string, err error) { reason = fmt.Sprintf("worker %s: %v", host, err) })
	if done.Worker == "" && done.Repeated {
		report("local", repeatReason(done, reason))
	}
	if done.Worker == "" {
		return nil
	}
	if err == nil {
		err = b.tools.Verify()
	}
	if err == nil {
		err = p.Install(b.cache, done.Result)
	}
	if err != nil {
		return local(err.Error())
	}
	rememberSSA()
	if err := b.cache.Save(e.Key, done.Result); err != nil {
		report("cache", err.Error())
	}
	e.Worker, e.Cached = done.Worker, done.Cached
	e.Sent, e.Received = done.Sent, done.Received
	e.WireSent, e.WireReceived = done.WireSent, done.WireReceived
	e.RemoteMetrics = nativeMetrics(done.Outcome)
	report("remote", "")
	return &compilerReply{}
}
