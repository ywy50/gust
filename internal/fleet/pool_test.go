package fleet

import (
	"bytes"
	"compress/flate"
	"context"
	wire "encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gust/internal/relay"
	"gust/internal/store"
	"gust/internal/worker"
	"gust/internal/zig"
)

// Re-execute the native test binary as a small protocol peer. The stand-in
// never launches a real worker or consults an SSH login or Sortie session.
func TestWorkerPeer(t *testing.T) {
	if len(os.Args) < 3 || os.Args[len(os.Args)-2] != "--" || os.Getenv("FLEET_TEST_BIN") == "" {
		return
	}
	name := os.Args[len(os.Args)-1]
	if name == "gust-early" {
		// Answer only after receiving a full Hello. A client that waits for
		// GUST-HAVE before sending it cannot complete this test.
		first := make([]byte, len(relay.Hello()))
		if _, err := io.ReadFull(os.Stdin, first); err != nil {
			os.Exit(7)
		}
		if _, err := io.WriteString(os.Stdout, "GUST-HAVE\n"); err != nil {
			os.Exit(9)
		}
		os.Exit(serveFixture(name, io.MultiReader(bytes.NewReader(first), os.Stdin)))
	}
	os.Exit(serveFixture(name, os.Stdin))
}

func serveFixture(name string, in io.Reader) int {
	err := relay.Serve(context.Background(), in, os.Stdout, func(relay.Request) (*relay.Command, error) {
		return relay.Conversation(context.Background(), func(ctx context.Context, in io.Reader, out io.Writer) error {
			if strings.HasPrefix(name, "gust-read-") {
				s, err := store.Open(filepath.Join(os.Getenv("HOME"), "reads", name))
				if err != nil {
					return err
				}
				return worker.Serve(ctx, s, in, out)
			}
			return fixtureWorker(ctx, name, in, out)
		}), nil
	})
	if err != nil {
		return 1
	}
	return 0
}

func fixtureWorker(ctx context.Context, name string, in io.Reader, out io.Writer) error {
	var recvDict []byte
	var dictEnabled bool
	read := func(value any) error {
		var rawHdr uint32
		if err := wire.Read(in, wire.BigEndian, &rawHdr); err != nil {
			return err
		}
		compressed := rawHdr&(1<<31) != 0
		n := rawHdr &^ (1 << 31)
		if n > 1<<20 {
			return errors.New("oversized message")
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(in, buf); err != nil {
			return err
		}
		data := buf
		if compressed {
			fr := flate.NewReaderDict(bytes.NewReader(buf), recvDict)
			var err error
			data, err = io.ReadAll(fr)
			_ = fr.Close()
			if err != nil {
				return err
			}
		}
		if err := json.Unmarshal(data, value); err != nil {
			return err
		}
		if dictEnabled {
			if len(data) > 32<<10 {
				data = data[len(data)-(32<<10):]
			}
			recvDict = bytes.Clone(data)
		}
		return nil
	}
	send := func(v any) error {
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		_, err = out.Write(append(wire.BigEndian.AppendUint32(nil, uint32(len(data))), data...))
		return err
	}
	var hello worker.Hello
	if err := read(&hello); err != nil || hello.Protocol != worker.Protocol {
		return errors.New("invalid hello")
	}
	if name == "gust-wrong" {
		hello.ToolID = store.Sum([]byte("wrong tool"))
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("HOME"), "deny-new")); err == nil {
		return errors.New("fixture denies new conversations")
	}
	ready := worker.Ready{ToolID: hello.ToolID}
	if name == "gust-multi" {
		ready.CPUs = 2
	}
	if err := send(ready); err != nil {
		return err
	}
	dictEnabled = true
	for {
		var action zig.Action
		if err := read(&action); err != nil {
			return nil
		}
		var sent struct {
			Length int64 `json:"l"`
		}
		if err := read(&sent); err != nil {
			return err
		}
		if _, err := io.CopyN(io.Discard, in, sent.Length); err != nil {
			return err
		}
		if name == "gust-stuck" {
			if err := os.WriteFile(os.Getenv("FLEET_TEST_RECEIVED"), nil, 0600); err != nil {
				return err
			}
			<-ctx.Done() // Never answer. The client has to close the stream.
			return nil
		}
		if name == "gust-multi" && slices.Contains(action.Args, "hold") {
			gate, err := net.Dial("unix", os.Getenv("FLEET_TEST_ACTION_SOCKET"))
			if err != nil {
				return err
			}
			_, err = io.ReadFull(gate, make([]byte, 1))
			gate.Close()
			if err != nil {
				return err
			}
		}
		if name == "gust-drop" {
			os.Exit(8) // The whole machine is gone.
		}
		if name == "gust-multi" && slices.Contains(action.Args, "drop") {
			return errors.New("fixture dropped this conversation")
		}
		if err := send(map[string]string{"Error": "fixture rejected this job"}); err != nil {
			return err
		}
	}
}

func fakePool(t *testing.T, names ...string) *Pool {
	t.Helper()
	dir := isolatedConfig(t)
	t.Setenv("PATH", dir)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLEET_TEST_BIN", exe)
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	const cli = `#!/bin/sh
set -eu
test "$#" = 4 && test "$1" = exec && test "$3" = -- || exit 91
echo "$2" >> "$HOME/contacts"
if test -e "$HOME/deny-sortie"; then
    echo "fixture unavailable" >&2
    exit 92
fi
case "$2" in
    gust-slow) exec /bin/sleep 60 ;;
    gust-down) echo "fixture unavailable" >&2; exit 92 ;;
    gust-lost) exec /bin/bash -c 'exec 3<&0; read -t 5 -r ignored <&3 2>/dev/null & exit 93' ;;
esac
if test "$2" = gust-early; then
    exec "$FLEET_TEST_BIN" -test.run='^TestWorkerPeer$' -- "$2"
fi
echo GUST-HAVE
exec "$FLEET_TEST_BIN" -test.run='^TestWorkerPeer$' -- "$2"
`
	if err := os.WriteFile(filepath.Join(dir, "sortie"), []byte(cli), 0700); err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(filepath.Join(dir, "cache"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	p := New(ctx, Config{Workers: names, Sortie: "sortie", Route: "remote"}, s, zig.Tool{Version: "0.17.1"}, store.Sum(nil))
	p.binary = sync.OnceValues(func() (binary, error) { return binary{id: store.Sum(nil)}, nil })
	t.Cleanup(p.Close)
	return p
}

// Compile runs one action on a worker, without the client's local slots.
func (p *Pool) Compile(plan zig.Plan) (worker.Outcome, string, error) {
	return p.compileRemote(plan.Files, func(c *worker.Conn) (worker.Outcome, error) {
		return c.Submit(p.s, plan)
	})
}

func (p *Pool) compileRemote(files []store.File, submit func(*worker.Conn) (worker.Outcome, error)) (worker.Outcome, string, error) {
	inputs := uniqueInputs(files)
	w, err := p.take(inputs)
	name := ""
	if w != nil {
		name = w.host.name
	}
	if err != nil {
		return worker.Outcome{}, name, err
	}
	out, err := p.runRemote(p.spare, w, inputs, submit)
	return out.Outcome, out.Worker, err
}

func contacts(t *testing.T, want ...string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), "contacts"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if !slices.Equal(strings.Fields(string(got)), want) {
		t.Fatalf("contacts %q, expected %v", got, want)
	}
}

func fixturePlan() zig.Plan {
	return zig.Plan{Action: zig.Action{
		ToolID: store.Sum(nil), Version: "0.17.1", Args: []string{"build-obj", "input.zig"},
		Files: []store.File{{Path: "input.zig", Hash: store.Sum(nil)}},
	}}
}

func TestLazyAndClosed(t *testing.T) {
	p := fakePool(t, "gust-1", "gust-2")
	p.binary = func() (binary, error) { t.Fatal("idle pool inspected a binary"); return binary{}, nil }
	p.Close()
	p.Close()
	contacts(t)
}

func TestNoWorkers(t *testing.T) {
	p := fakePool(t)
	if len(p.Check()) != 0 {
		t.Fatal("unexpected worker in empty pool")
	}
	if _, name, err := p.Compile(fixturePlan()); err == nil || name != "" {
		t.Fatalf("empty pool selected %q, %v", name, err)
	}
	contacts(t)
}

func TestCheckOrder(t *testing.T) {
	p := fakePool(t, "gust-down", "gust-2", "gust-wrong")
	for range 2 {
		got := p.Check()
		if len(got) != 3 || got[0] == nil || !strings.Contains(got[0].Error(), "fixture unavailable") ||
			got[1] != nil || got[2] == nil || !strings.Contains(got[2].Error(), "toolchain differs") {
			t.Fatalf("unexpected statuses: %v", got)
		}
	}
}

func TestHandshakeStartsBeforeBootstrapReply(t *testing.T) {
	p := fakePool(t, "gust-early")
	if err := p.Check()[0]; err != nil {
		t.Fatalf("worker could not read the initial handshake: %v", err)
	}
	_, _, err := p.Compile(fixturePlan())
	if !errors.Is(err, worker.ErrAction) {
		t.Fatalf("lost action frame after pipelined handshake: %v", err)
	}
	contacts(t, "gust-early")
}

func TestRetireOnlyFailedTransports(t *testing.T) {
	p := fakePool(t, "gust-drop", "gust-ok")
	_, name, err := p.Compile(fixturePlan())
	if name != "gust-drop" || err == nil || errors.Is(err, worker.ErrAction) {
		t.Fatalf("unexpected transport result %q %v", name, err)
	}
	contacts(t, "gust-drop")
	for range 4 {
		_, name, err = p.Compile(fixturePlan())
		if name != "gust-ok" || !errors.Is(err, worker.ErrAction) {
			t.Fatalf("expected healthy connection after failed job, got %q %v", name, err)
		}
	}
	contacts(t, "gust-drop", "gust-ok")
}

func TestEveryWorkerFailed(t *testing.T) {
	p := fakePool(t, "gust-down", "gust-drop")
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			_, name, err := p.Compile(fixturePlan())
			if err == nil || errors.Is(err, context.DeadlineExceeded) || name == "" {
				t.Errorf("worker retries failed to stop cleanly: %q %v", name, err)
			}
		})
	}
	wg.Wait()
	data, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), "contacts"))
	if err != nil {
		t.Fatal(err)
	}
	opened := strings.Fields(string(data))
	slices.Sort(opened)
	if !slices.Equal(opened, []string{"gust-down", "gust-drop"}) {
		t.Fatalf("failed workers repeatedly contacted: %q", opened)
	}
}

// An SSH server refuses some of many simultaneous logins. All workers have to
// connect anyway, however many there are.
func TestRefusedLoginsTryAgain(t *testing.T) {
	var names []string
	for i := range 64 {
		names = append(names, fmt.Sprintf("gust-%d", i))
	}
	p := fakePool(t, names...)
	p.config.Via = "gateway"
	home := os.Getenv("HOME")
	// Refuse the first two logins for every worker, as OpenSSH does.
	const ssh = `#!/bin/sh
for last; do :; done
name=${last#sortie exec }
name=${name%% *}
echo login >> "$HOME/$name.logins"
if test "$(/usr/bin/wc -l < "$HOME/$name.logins")" -le 2; then
    echo 'kex_exchange_identification: read: Connection reset by peer' >&2
    exit 255
fi
exec /bin/sh -c "$last"
`
	if err := os.WriteFile(filepath.Join(home, "ssh"), []byte(ssh), 0700); err != nil {
		t.Fatal(err)
	}
	for i, err := range p.Check() {
		if err != nil {
			t.Fatal(names[i], err)
		}
	}
}

func TestOtherLoginErrorsAreFinal(t *testing.T) {
	p := fakePool(t, "gust-1")
	p.config.Via = "gateway"
	home := os.Getenv("HOME")
	const ssh = "#!/bin/sh\necho login >> \"$HOME/logins\"\necho 'gateway: Permission denied (publickey).' >&2\nexit 255\n"
	if err := os.WriteFile(filepath.Join(home, "ssh"), []byte(ssh), 0700); err != nil {
		t.Fatal(err)
	}
	if err := p.Check()[0]; err == nil || !strings.Contains(err.Error(), "Permission denied") {
		t.Fatal("lost the reason", err)
	}
	if data, err := os.ReadFile(filepath.Join(home, "logins")); err != nil || string(data) != "login\n" {
		t.Fatalf("repeated a login that cannot succeed: %q %v", data, err)
	}
}

func TestStoppedBeforeDispatch(t *testing.T) {
	p := fakePool(t, "gust-unused")
	p.binary = func() (binary, error) { t.Fatal("canceled build prepared a worker binary"); return binary{}, nil }
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	p.ctx = ctx
	for range 10 {
		_, _, err := p.Compile(fixturePlan())
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
	contacts(t)
}

func TestExitedTransportWithInheritedStdout(t *testing.T) {
	// A gateway can exit while a subprocess still has its stdout open.
	// The child reads until stdin closes, with a five-second safety bound.
	p := fakePool(t, "gust-lost")
	done := make(chan error, 1)
	go func() { _, _, err := p.Compile(fixturePlan()); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("connection survived a dead gateway")
		}
	case <-time.After(3 * time.Second):
		t.Error("gateway exit did not interrupt the blocked handshake")
		<-done
	}
}

func TestParallelStreamsAndRetirement(t *testing.T) {
	p := fakePool(t, "gust-multi")
	p.config.WorkerSlots = 2
	first, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	done := make(chan error, 1)
	go func() {
		_, _, err := p.compileRemote(nil, func(c *worker.Conn) (worker.Outcome, error) {
			close(first)
			<-release
			return c.Submit(p.s, fixturePlan())
		})
		done <- err
	}()
	select {
	case <-first:
	case <-p.ctx.Done():
		t.Fatal("first stream never started")
	}
	contacts(t, "gust-multi")
	plan := fixturePlan()
	plan.Args = append(plan.Args, "drop")
	if _, name, err := p.Compile(plan); name != "gust-multi" || err == nil || errors.Is(err, worker.ErrAction) {
		t.Fatalf("second stream did not fail independently: %s %v", name, err)
	}
	contacts(t, "gust-multi")
	release <- struct{}{}
	if err := <-done; !errors.Is(err, worker.ErrAction) {
		t.Fatalf("first stream did not survive: %v", err)
	}
	if _, _, err := p.Compile(fixturePlan()); !errors.Is(err, worker.ErrAction) {
		t.Fatalf("first stream was not reused: %v", err)
	}
	if _, _, err := p.Compile(plan); err == nil || errors.Is(err, worker.ErrAction) {
		t.Fatalf("lost worker was not reported: %v", err)
	}
	for range 3 {
		if _, name, err := p.Compile(fixturePlan()); name != "gust-multi" || err == nil || errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("exhausted pool did not immediately allow local retry: %q %v", name, err)
		}
	}
	contacts(t, "gust-multi")
}

func TestPlacementPrefersIdleThenKnownBytes(t *testing.T) {
	p := fakePool(t, "gust-multi", "gust-other")
	large := store.File{Hash: store.Sum([]byte("large")), Size: 20}
	small := store.File{Hash: store.Sum([]byte("small")), Size: 2}
	done := make(chan error, 1)
	active, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	go func() {
		_, name, err := p.compileRemote([]store.File{large}, func(_ *worker.Conn) (worker.Outcome, error) {
			close(active)
			<-release
			return worker.Outcome{}, nil
		})
		if err == nil && name != "gust-multi" {
			err = errors.New("expected first configured worker")
		}
		done <- err
	}()
	select {
	case <-active:
	case <-p.ctx.Done():
		t.Fatal("first worker never started")
	}
	success := func(*worker.Conn) (worker.Outcome, error) { return worker.Outcome{}, nil }
	if _, name, err := p.compileRemote([]store.File{small}, success); err != nil || name != "gust-other" {
		t.Fatalf("did not spread to unused worker: %s %v", name, err)
	}
	release <- struct{}{}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	cached := func(*worker.Conn) (worker.Outcome, error) { return worker.Outcome{Cached: true}, nil }
	if _, name, err := p.compileRemote([]store.File{small, small, large}, cached); err != nil || name != "gust-multi" {
		t.Fatalf("did not choose worker with more known bytes: %s %v", name, err)
	}
	if _, name, err := p.compileRemote([]store.File{small}, success); err != nil || name != "gust-other" {
		t.Fatalf("did not choose worker with the known input: %s %v", name, err)
	}
	contacts(t, "gust-multi", "gust-other")
}

func TestFailedOpenKeepsExistingStreamWithoutOpeningAgain(t *testing.T) {
	p := fakePool(t, "gust-multi")
	entered, release := make(chan struct{}), make(chan struct{})
	released := sync.OnceFunc(func() { close(release) })
	defer released()
	done := make(chan error, 1)
	go func() {
		_, _, err := p.compileRemote(nil, func(c *worker.Conn) (worker.Outcome, error) {
			close(entered)
			<-release
			return c.Submit(p.s, fixturePlan())
		})
		done <- err
	}()
	select {
	case <-entered:
	case <-p.ctx.Done():
		t.Fatal("first stream never connected")
	}
	if err := os.WriteFile(filepath.Join(os.Getenv("HOME"), "deny-new"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.Compile(fixturePlan()); err == nil || errors.Is(err, worker.ErrAction) {
		t.Fatalf("expected second connection to fail: %v", err)
	}
	released()
	if err := <-done; !errors.Is(err, worker.ErrAction) {
		t.Fatalf("first stream did not survive: %v", err)
	}
	if _, _, err := p.Compile(fixturePlan()); !errors.Is(err, worker.ErrAction) {
		t.Fatalf("healthy stream was not reused: %v", err)
	}
	plan := fixturePlan()
	plan.Args = append(plan.Args, "drop")
	if _, _, err := p.Compile(plan); err == nil || errors.Is(err, worker.ErrAction) {
		t.Fatalf("expected final stream to fail: %v", err)
	}
	if _, _, err := p.Compile(fixturePlan()); err == nil {
		t.Fatal("expected the exhausted host to request local fallback")
	}
	contacts(t, "gust-multi")
}

func TestRetryOnAnotherConnectedWorker(t *testing.T) {
	p := fakePool(t, "gust-drop", "gust-ok")
	for _, err := range p.Check() {
		if err != nil {
			t.Fatal(err)
		}
	}
	attempts := 0
	out, name, err := p.compileRemote(nil, func(c *worker.Conn) (worker.Outcome, error) {
		attempts++
		if attempts == 1 {
			return c.Submit(p.s, fixturePlan())
		}
		return worker.Outcome{Cached: true}, nil
	})
	if err != nil || !out.Cached || name != "gust-ok" || attempts != 2 {
		t.Fatalf("unexpected retry: %q, %+v, %v, %d attempts", name, out, err, attempts)
	}
}

func TestCachedOutputsGuidePlacement(t *testing.T) {
	p := fakePool(t, "gust-first", "gust-cached")
	in := store.File{Hash: store.Sum([]byte("input")), Size: 5}
	out := store.File{Hash: store.Sum([]byte("output")), Size: 6}
	unused := func(*worker.Conn) (worker.Outcome, error) { return worker.Outcome{Cached: true}, nil }
	if _, _, err := p.compileRemote(nil, unused); err != nil {
		t.Fatal(err)
	}
	// Force the peer to take the cached job while the other stream is busy.
	_, _, err := p.compileRemote(nil, func(*worker.Conn) (worker.Outcome, error) {
		_, name, err := p.compileRemote([]store.File{in}, func(*worker.Conn) (worker.Outcome, error) {
			return worker.Outcome{Cached: true, Result: store.Result{Files: []store.File{out}}}, nil
		})
		if name != "gust-cached" || err != nil {
			t.Errorf("expected a cached result from the other worker: %q %v", name, err)
		}
		return worker.Outcome{Cached: true}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, name, err := p.compileRemote([]store.File{out}, unused); name != "gust-cached" || err != nil {
		t.Fatalf("cached output did not guide placement: %q %v", name, err)
	}
	if _, name, err := p.compileRemote([]store.File{in}, unused); name != "gust-first" || err != nil {
		t.Fatalf("cached result incorrectly implied that its inputs exist: %q %v", name, err)
	}
}
