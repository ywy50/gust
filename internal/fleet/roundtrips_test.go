package fleet

import (
	"bytes"
	"context"
	wire "encoding/binary"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"gust/internal/relay"
	"gust/internal/store"
	"gust/internal/worker"
	"gust/internal/zig"
)

// slowPipe delivers every write a fixed time after it was made. Writes never
// wait for each other, so only waiting for an answer costs a round trip.
type slowPipe struct {
	delay   time.Duration
	packets chan packet
	rest    []byte
	done    chan struct{}
}

type packet struct {
	due  time.Time
	data []byte
}

func newSlowPipe(delay time.Duration) *slowPipe {
	return &slowPipe{delay: delay, packets: make(chan packet, 1<<16), done: make(chan struct{})}
}

func (p *slowPipe) Write(data []byte) (int, error) {
	select {
	case <-p.done:
		return 0, io.ErrClosedPipe
	case p.packets <- packet{time.Now().Add(p.delay), bytes.Clone(data)}:
		return len(data), nil
	}
}

func (p *slowPipe) Read(out []byte) (int, error) {
	if len(p.rest) == 0 {
		select {
		case next := <-p.packets:
			time.Sleep(time.Until(next.due))
			p.rest = next.data
		case <-p.done:
			return 0, io.EOF
		}
	}
	n := copy(out, p.rest)
	p.rest = p.rest[n:]
	return n, nil
}

func (p *slowPipe) Close() error {
	select {
	case <-p.done:
	default:
		close(p.done)
	}
	return nil
}

// farWorker is a real client and worker in one process, joined by slow pipes.
// It runs on the fake clock of testing/synctest, which stands still while a
// process or file is busy. Elapsed time therefore counts round trips exactly.
type farWorker struct {
	t        *testing.T
	pool     *Pool
	server   *store.Store
	tool     string // directory of the fixture compiler
	compiler zig.Tool
	dir      string // the client's project
	plan     zig.Plan
	trip     time.Duration
}

func (f *farWorker) connect(delay time.Duration, serve func(in io.Reader, out io.Writer) error) *relay.Client {
	f.t.Helper()
	up, down := newSlowPipe(delay), newSlowPipe(delay)
	f.trip += 2 * delay
	served := make(chan struct{})
	go func() { defer close(served); _ = serve(up, down); down.Close() }()
	f.t.Cleanup(func() {
		up.Close()
		<-served
		time.Sleep(time.Second) // Let the client's reader see the end.
	})
	if _, err := up.Write(relay.Hello()); err != nil {
		f.t.Fatal(err)
	}
	c, err := relay.Connect(down, up)
	if err != nil {
		f.t.Fatal(err)
	}
	return c
}

// measure returns how many sequential round trips one call waited for.
func (f *farWorker) measure(call func()) float64 {
	start := time.Now()
	call()
	return float64(time.Since(start)) / float64(f.trip)
}

func (f *farWorker) write(name, data string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, name), []byte(data), 0600); err != nil {
		f.t.Fatal(err)
	}
	file := store.File{Path: name, Hash: store.Sum([]byte(data)), Size: int64(len(data))}
	for i := range f.plan.Files {
		if f.plan.Files[i].Path == name {
			f.plan.Files[i] = file
			return
		}
	}
	f.plan.Files = append(f.plan.Files, file)
}

// outputs replaces the files that the fixture compiler produces.
func (f *farWorker) outputs(files map[string][]byte) {
	f.t.Helper()
	dir := filepath.Join(f.tool, "outputs")
	if err := os.RemoveAll(dir); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		f.t.Fatal(err)
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *farWorker) compile() worker.Outcome {
	f.t.Helper()
	// The worker plans the action again and rejects a different manifest.
	plan, err := zig.PlanWorker(f.compiler, f.plan.Action, f.dir)
	if err != nil {
		f.t.Fatal(err)
	}
	out, _, err := f.pool.Compile(plan)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, file := range out.Result.Files {
		got, err := store.Describe(f.pool.s.Blob(file.Hash), file.Path)
		if err != nil || got.Hash != file.Hash || got.Size != file.Size {
			f.t.Fatalf("client lacks verified output %s: %v", file.Path, err)
		}
	}
	return out
}

func noise(seed uint64, n int) []byte {
	data := make([]byte, n)
	r := rand.NewChaCha8([32]byte{byte(seed), byte(seed >> 8)})
	_, _ = r.Read(data)
	return data
}

func fixtureReply(version string, inputs ...string) []byte {
	var data []byte
	for _, part := range []struct {
		tag  uint32
		body []byte
	}{{0, []byte(version)}, {6, []byte(strings.Join(inputs, "\x00"))}, {2, make([]byte, 17)}, {1, make([]byte, 8)}} {
		data = wire.LittleEndian.AppendUint32(data, part.tag)
		data = wire.LittleEndian.AppendUint32(data, uint32(len(part.body)))
		data = append(data, part.body...)
	}
	return data
}

// fixtureCompiler installs a small script as the worker's verified Zig.
func fixtureCompiler(t *testing.T, s *store.Store) (string, zig.Tool, string) {
	t.Helper()
	const version = "0.17.1"
	t.Setenv("PATH", "/usr/bin:/bin")
	for _, name := range []string{"ZIG_LIBC", "CPATH", "C_INCLUDE_PATH", "CPLUS_INCLUDE_PATH", "LIBRARY_PATH", "HOMEBREW_PREFIX", "NIX_CFLAGS_COMPILE", "NIX_CFLAGS_LINK", "NIX_LDFLAGS", "ZIG_LOCAL_CACHE_DIR"} {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(s.Dir, "tools", version)
	if err := os.MkdirAll(filepath.Join(dir, "lib"), 0700); err != nil {
		t.Fatal(err)
	}
	const script = `#!/bin/sh
set -eu
if test "$1" = version; then echo 0.17.1; exit 0; fi
while test "$1" != --cache-dir; do shift; done
out="$2/o/00000000000000000000000000000000"
mkdir -p "$out"
cat >/dev/null
cp "${0%/*}"/outputs/* "$out/"
cat "${0%/*}/reply"
`
	exe := filepath.Join(dir, "zig")
	if err := os.WriteFile(exe, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "reply"), fixtureReply(version, "\x05main.zig"), 0600); err != nil {
		t.Fatal(err)
	}
	tool := zig.Tool{Exe: exe, Lib: filepath.Join(dir, "lib"), Version: version}
	id, err := tool.Fingerprint(s.Dir)
	if err != nil {
		t.Fatal(err)
	}
	return dir, tool, id
}

// far runs one test directly and through a gateway relay.
func far(t *testing.T, test func(t *testing.T, f *farWorker)) {
	for _, route := range []string{"direct", "gateway"} {
		t.Run(route, func(t *testing.T) {
			isolatedConfig(t)
			client, err := store.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			server, err := store.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			dir, tool, id := fixtureCompiler(t, server)
			project := t.TempDir()
			synctest.Test(t, func(t *testing.T) {
				f := &farWorker{t: t, server: server, tool: dir, compiler: tool, dir: project}
				f.plan = zig.Plan{Dir: project, Cache: filepath.Join(project, ".zig-cache"), Action: zig.Action{
					ToolID: id, Version: tool.Version, Args: []string{"build-obj", "-target", "x86_64-linux-musl", "-mcpu", "baseline", "main.zig"},
				}}
				f.write("main.zig", "source")
				f.outputs(map[string][]byte{"unit.o": []byte("object")})

				serve := func(in io.Reader, out io.Writer) error {
					return relay.Serve(context.Background(), in, out, func(relay.Request) (*relay.Command, error) {
						return relay.Conversation(context.Background(), func(ctx context.Context, in io.Reader, out io.Writer) error {
							return worker.Serve(ctx, server, in, out)
						}), nil
					})
				}
				c := Config{Workers: []string{"gust-1"}, Sortie: "sortie", Route: "remote"}
				if route == "gateway" {
					c.Via = "gateway"
				}
				f.pool = New(t.Context(), c, client, tool, id)
				f.pool.binary = func() (binary, error) { return binary{id: store.Sum(nil)}, nil }
				if route == "direct" {
					// The worker is already reached, as after the first job slot.
					f.pool.mu.Lock()
					h := f.pool.host()
					f.pool.file(h)
					f.pool.mu.Unlock()
					h.machine.client = f.connect(117*time.Millisecond, serve)
					h.machine.t = &transport{in: nopCloser{}, out: nopCloser{}, cancel: func() {}}
				} else {
					hop := 17 * time.Millisecond
					f.trip += 2 * hop
					f.pool.gateway.client = f.connect(100*time.Millisecond, func(in io.Reader, out io.Writer) error {
						return relay.Serve(context.Background(), in, out, func(relay.Request) (*relay.Command, error) {
							up, down := newSlowPipe(hop), newSlowPipe(hop)
							stop := func() { up.Close(); down.Close() }
							served := make(chan struct{})
							go func() {
								defer close(served)
								_, _ = io.WriteString(down, "GUST-HAVE\n")
								_ = serve(up, down)
								down.Close()
							}()
							return &relay.Command{In: up, Out: down, Kill: stop, Wait: func() string { <-served; return "" }}, nil
						})
					})
				}
				t.Cleanup(f.pool.Close)
				test(t, f)
			})
		})
	}
}

type nopCloser struct{}

func (nopCloser) Read([]byte) (int, error)    { return 0, io.EOF }
func (nopCloser) Write(p []byte) (int, error) { return len(p), nil }
func (nopCloser) Close() error                { return nil }

func TestWorkerRoundTrips(t *testing.T) {
	far(t, func(t *testing.T, f *farWorker) {
		want := func(name string, trips float64, call func()) {
			t.Helper()
			if got := f.measure(call); got != trips {
				t.Errorf("%s: %.2f round trips, expected %.0f", name, got, trips)
			} else {
				t.Logf("%s: %.0f", name, got)
			}
		}
		job := func() { f.compile() }
		if f.pool.config.Via != "" {
			// Opening the worker's own relay is paid once per session.
			h := &host{name: "gust-1"}
			want("session", 1, func() {
				if _, err := f.pool.open(t.Context(), h, &h.machine); err != nil {
					t.Fatal(err)
				}
			})
			f.pool.mu.Lock()
			real := f.pool.host()
			f.pool.file(real)
			f.pool.mu.Unlock()
			real.machine.client, real.machine.t = h.machine.client, h.machine.t
		}
		want("first job on a new stream", 2, func() {
			if out := f.compile(); out.Connect != f.trip {
				t.Errorf("connecting took %v, expected %v", out.Connect, f.trip)
			}
		})
		f.write("main.zig", "edited")
		f.outputs(map[string][]byte{"unit.o": []byte("object 2")})
		want("later job with new input and output", 1, job)
		f.plan.Args = append(f.plan.Args, "-Odebug")
		f.outputs(map[string][]byte{"unit.o": []byte("object 3")})
		want("worker has the inputs", 1, job)
		for _, file := range f.compile().Result.Files {
			if err := os.Remove(f.pool.s.Blob(file.Hash)); err != nil {
				t.Fatal(err)
			}
		}
		want("worker cache hit", 1, func() {
			if out := f.compile(); !out.Cached {
				t.Error("expected a hit")
			}
		})
		f.write("main.zig", "again")
		f.outputs(map[string][]byte{"unit.o": noise(1, 100<<10), "unit.h": noise(2, 60<<10), "unit.pdb": noise(3, 40<<10)})
		want("several outputs", 1, job)

		// A project larger than the speculative limit, with one edited file.
		for i := range 40 {
			f.write(fmt.Sprintf("part%d.bin", i), string(noise(uint64(10+i), 10<<10)))
		}
		var source strings.Builder
		for i := range 40 {
			fmt.Fprintf(&source, "const part%d = @embedFile(\"part%d.bin\");\n", i, i)
		}
		f.write("main.zig", source.String())
		f.outputs(map[string][]byte{"unit.o": []byte("object 4")})
		want("more new input than the limit", 2, job)
		f.write("part7.bin", "an edit")
		f.outputs(map[string][]byte{"unit.o": []byte("object 5")})
		want("one edit in a large project", 1, job)
		f.write("part8.bin", "another edit")
		f.outputs(map[string][]byte{"unit.o": noise(4, 5<<20)})
		// One to ask, one to fetch, and five in which the 1 MiB stream window is full.
		want("5 MiB output", 7, job)
		changed := noise(4, 5<<20)
		copy(changed[2<<20:], "edited")
		f.write("part9.bin", "one more edit")
		f.outputs(map[string][]byte{"unit.o": changed})
		want("small change in a 5 MiB output", 1, job)
	})
}
