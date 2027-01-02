// Command distcccheck proves Gust's distcc SSH adapter uses the selected
// Sortie workers for real C/C++ compiles and ccache for the repeat.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"gust/internal/fleet"
	"gust/scripts/internal/objectcheck"
	"gust/scripts/internal/zigcheck"
)

const usage = `USAGE
  scripts/headless.sh go run ./scripts/distcccheck [options]

OPTIONS
  --gust FILE        Gust CLI to check (default bin/gust)
  --live             Use enrolled Sortie workers, up to four
  --libpopt FILE     Bundle libpopt.so.0 for a compatible remote distccd

REQUIREMENTS
  Linux x86-64, Zig 0.17.1, Make, ccache, distcc and distccd.
  The default test uses an isolated local stand-in for Sortie.
  Live mode copies the test server and synthetic inputs to the workers.

EXAMPLES
  make distcccheck                                         Test an offline build
  scripts/headless.sh go run ./scripts/distcccheck --live  Test enrolled workers
`

func (t trial) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = t.dir
	// Keep gateway authentication local. Use private cache and log directories
	// and do not inherit compiler flags, cache settings or distcc host lists.
	for _, name := range []string{"HOME", "SSH_AUTH_SOCK", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "LD_LIBRARY_PATH"} {
		if v, ok := os.LookupEnv(name); ok {
			cmd.Env = append(cmd.Env, name+"="+v)
		}
	}
	cmd.Env = append(cmd.Env,
		"LC_ALL=C", "PATH="+t.dir+"/tools:"+os.Getenv("PATH"),
		"GUST_CONFIG="+t.dir+"/workers.json", "GUST_CACHE_DIR="+t.dir+"/gust-cache",
		"GUST_TEST_ZIG="+t.zig, "GUST_DISTCC=sortie", "GUST_DISTCCD="+t.remote+"/distccd",
		"DISTCC_DIR="+t.dir+"/distcc", "DISTCC_FALLBACK=0", "DISTCC_SKIP_LOCAL_RETRY=1",
		"DISTCC_VERBOSE=1", "DISTCC_LOG="+t.dir+"/distcc.log", "TMPDIR="+t.dir+"/tmp",
		"CCACHE_DIR="+t.dir+"/ccache", "CCACHE_CONFIGPATH="+t.dir+"/ccache.conf",
		"CCACHE_COMPILERTYPE=clang", "ZIG_GLOBAL_CACHE_DIR="+t.dir+"/zig-cache")
	return cmd
}

func code(path, dst string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return objectcheck.AMD64Code(data, "gust_"+strings.TrimSuffix(dst, ".o"))
}

func (t trial) run(ctx context.Context, payload []byte, digest string) (err error) {
	if err = t.setup(ctx, payload, digest); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, t.cleanup()) }()
	for _, name := range []string{"tools", "distcc", "tmp"} {
		if err = os.Mkdir(filepath.Join(t.dir, name), 0700); err != nil {
			return err
		}
	}
	cfg, err := json.Marshal(t.config)
	if err != nil {
		return err
	}
	write := func(name, content string) error {
		return os.WriteFile(filepath.Join(t.dir, name), []byte(content), 0600)
	}
	if err = write("workers.json", string(cfg)); err != nil {
		return err
	}
	if err = write("ccache.conf", ""); err != nil {
		return err
	}
	const flags = "-O2 -g0 -fno-ident -nostdinc -fno-omit-frame-pointer -target x86_64-linux-musl"
	if err = write("Makefile", "all:\n\t@clang "+flags+" -c first.c -o first.o\n\t@clang++ "+flags+" -c second.cpp -o second.o\n"); err != nil {
		return err
	}
	if err = write("value.h", "#define FIXTURE_VALUE 41\n"); err != nil {
		return err
	}
	if err = write("first.c", "#include \"value.h\"\nint gust_first(void) {return FIXTURE_VALUE;}\n"); err != nil {
		return err
	}
	if err = write("second.cpp", "extern \"C\" int gust_second() {return 42;}\n"); err != nil {
		return err
	}
	// ccache may use compiler size and mtime. Install each driver once,
	// leaving the edited header as the only input change on the third run.
	for _, cc := range []string{"clang", "clang++"} {
		if err := os.WriteFile(filepath.Join(t.dir, "tools", cc), []byte(compiler), 0700); err != nil {
			return err
		}
	}
	outputs := map[string][]byte{}
	controlBuild := func(cc, src, dst string) error {
		control := dst + ".control.o"
		args := append([]string{filepath.Join(t.dir, "tools", cc)}, strings.Fields(flags)...)
		args = append(args, "-c", src, "-o", control)
		if out, e := t.command(ctx, args...).CombinedOutput(); e != nil {
			return fmt.Errorf("direct %s: %w: %.512s", cc, e, out)
		}
		data, err := code(filepath.Join(t.dir, control), dst)
		if err == nil {
			outputs[dst] = data
		}
		return err
	}
	if err := controlBuild("clang", "first.c", "first.o"); err != nil {
		return err
	}
	if err := controlBuild("clang++", "second.cpp", "second.o"); err != nil {
		return err
	}
	for round, wantCalls := range []string{"clang\nclang++", "clang\nclang++", "clang\nclang++\nclang"} {
		if round == 2 {
			if err := write("value.h", "#define FIXTURE_VALUE 95\n"); err != nil {
				return err
			}
			previous := outputs["first.o"]
			if err := controlBuild("clang", "first.c", "first.o"); err != nil {
				return err
			}
			if bytes.Equal(previous, outputs["first.o"]) {
				return errors.New("editing the header did not change the control object")
			}
		}
		if round != 0 {
			for dst := range outputs {
				if err = os.Remove(filepath.Join(t.dir, dst)); err != nil {
					return err
				}
			}
		}
		out, e := t.command(ctx, t.gust, "--trace", "make", "-B").CombinedOutput()
		if e != nil || !bytes.Contains(out, []byte("Sortie transport @"+t.host+"/1")) {
			log, _ := os.ReadFile(filepath.Join(t.dir, "distcc.log"))
			return fmt.Errorf("make round %d: %v: %.1000s\n%.1600s", round, e, out, log[max(0, len(log)-1600):])
		}
		for dst, want := range outputs {
			got, e := code(filepath.Join(t.dir, dst), dst)
			if e != nil || !bytes.Equal(want, got) {
				log, _ := os.ReadFile(filepath.Join(t.dir, "distcc.log"))
				var commands []string
				for line := range strings.SplitSeq(string(log), "\n") {
					if _, argv, found := strings.Cut(line, "exec on "); found {
						commands = append(commands, argv)
					}
				}
				workerLog, _ := t.remoteRun(ctx, "cat "+t.remote+"/calls; grep -E \"PATH|command|compiler|exec\" "+t.remote+"/daemon.log | tail -10", nil)
				return fmt.Errorf("%s: code mismatch (%v), got %x, want %x, commands %v, worker log %.1200s", dst, e, got[:min(32, len(got))], want[:min(32, len(want))], commands, workerLog)
			}
		}
		calls, e := t.remoteRun(ctx, "cat "+t.remote+"/calls", nil)
		if e != nil {
			return e
		}
		if calls != wantCalls {
			return fmt.Errorf("round %d: expected calls %q, got %q", round, wantCalls, calls)
		}
	}
	stats, err := t.command(ctx, "ccache", "--print-stats").Output()
	if err != nil {
		return err
	}
	var hits, misses int
	for line := range strings.SplitSeq(string(stats), "\n") {
		var key string
		var n int
		if _, e := fmt.Sscan(line, &key, &n); e != nil {
			continue
		}
		switch key {
		case "direct_cache_hit", "preprocessed_cache_hit":
			hits += n
		case "cache_miss":
			misses += n
		}
	}
	if hits != 3 || misses != 3 {
		return fmt.Errorf("expected three local hits and three misses, got %d and %d", hits, misses)
	}
	return nil
}

func check(ctx context.Context, live bool, gust, popt string) error {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" || os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "" {
		return errors.New("run headlessly on Linux x86-64")
	}
	tools := map[string]string{}
	for _, tool := range []string{"zig", "make", "ccache", "distcc", "distccd", gust} {
		abs, e := exec.LookPath(tool)
		if e != nil {
			return e
		}
		tools[tool], e = filepath.Abs(abs)
		if e != nil {
			return e
		}
	}
	ver, err := exec.CommandContext(ctx, tools["zig"], "version").Output()
	if err != nil || strings.TrimSpace(string(ver)) != "0.17.1" {
		return errors.New("need Zig 0.17.1")
	}
	zig, err := filepath.EvalSymlinks(tools["zig"])
	if err != nil {
		return err
	}
	compilerData, err := os.ReadFile(zig)
	if err != nil {
		return err
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(compilerData))
	payload, err := bundle(tools["distccd"], popt)
	if err != nil {
		return err
	}
	root, err := os.MkdirTemp("/tmp", "gust-distcc-check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)
	cfg := fleet.Config{Workers: []string{"gust-local"}, Sortie: filepath.Join(root, "sortie")}
	if live {
		cfg, err = zigcheck.Enrolled()
		if err != nil {
			return err
		}
		if len(cfg.Workers) == 0 || len(cfg.Workers) > 4 {
			return errors.New("expected one to four explicitly enrolled gust- sessions")
		}
	} else if err = os.WriteFile(cfg.Sortie, []byte(fakeSortie), 0700); err != nil {
		return err
	}
	errs := make([]error, len(cfg.Workers))
	var wg sync.WaitGroup
	for i, name := range cfg.Workers {
		wg.Go(func() {
			c := cfg
			c.Workers = []string{name}
			t := trial{config: c, host: name, live: live, dir: filepath.Join(root, name), remote: "/tmp/gust-distcc-" + rand.Text(), gust: tools[gust], zig: zig}
			if e := os.Mkdir(t.dir, 0700); e != nil {
				errs[i] = e
				return
			}
			if e := t.run(ctx, payload, digest); e != nil {
				errs[i] = fmt.Errorf("%s: %w", name, e)
			}
		})
	}
	wg.Wait()
	for i, name := range cfg.Workers {
		if errs[i] == nil {
			fmt.Printf("%-20s  PASS  C/C++ via distcc, ccache replay, one header invalidation, matching code\n", name)
		}
	}
	return errors.Join(errs...)
}

func main() {
	live := flag.Bool("live", false, "use enrolled sessions")
	gust := flag.String("gust", "bin/gust", "Gust CLI")
	popt := flag.String("libpopt", "", "optional libpopt.so.0")
	flag.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	flag.Parse()
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if err := check(ctx, *live, *gust, *popt); err != nil {
		fmt.Fprintln(os.Stderr, "distcccheck:", err)
		os.Exit(1)
	}
}
