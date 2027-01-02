package relay

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// The test binary plays the commands, so no test depends on a shell.
func TestMain(m *testing.M) {
	switch os.Getenv("RELAY_TEST_COMMAND") {
	case "":
		os.Exit(m.Run())
	case "echo":
		_, _ = io.Copy(os.Stdout, os.Stdin)
	case "lines": // answers each line, and says which process it is
		for in := bufio.NewScanner(os.Stdin); in.Scan(); {
			fmt.Printf("%d %s\n", os.Getpid(), in.Text())
		}
	case "flood":
		for block := bytes.Repeat([]byte("x"), 1<<16); ; {
			if _, err := os.Stdout.Write(block); err != nil {
				break
			}
		}
	case "fail":
		fmt.Fprintln(os.Stderr, "machine is gone")
		os.Exit(3)
	case "deaf": // ignores the end of its input
		time.Sleep(time.Minute)
	}
	os.Exit(0)
}

type link struct {
	*Client
	in      *os.File // relay to client
	out     *os.File // client to relay
	started chan string
	done    chan error
}

func start(t *testing.T) *link {
	t.Helper()
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	fromClient, out, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	in, toClient, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	l := &link{in: in, out: out, started: make(chan string, 20_000), done: make(chan error, 1)}
	go func() {
		l.done <- Serve(context.Background(), fromClient, toClient, func(r Request) (*Command, error) {
			if r.Args[0] == "refused" {
				return nil, errors.New("not an enrolled worker")
			}
			l.started <- r.Name
			cmd := exec.Command(os.Args[0])
			cmd.Env = append(os.Environ(), "RELAY_TEST_COMMAND="+r.Args[0])
			return Process(cmd)
		})
		fromClient.Close()
		toClient.Close()
	}()
	l.greet(t)
	t.Cleanup(func() {
		l.out.Close()
		select {
		case err := <-l.done:
			if err != nil {
				t.Error("relay:", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("the relay did not end with its connection")
		}
		l.in.Close()
	})
	return l
}

func (l *link) greet(t *testing.T) {
	t.Helper()
	if _, err := l.out.Write(Hello()); err != nil {
		t.Fatal(err)
	}
	var err error
	if l.Client, err = Connect(l.in, l.out); err != nil {
		t.Fatal(err)
	}
}

func (l *link) open(t *testing.T, program string) *Stream {
	t.Helper()
	s, _, err := l.Open(t.Context(), Request{Key: program, Name: "gust-1", Args: []string{program}, Idle: 60})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestManyStreamsKeepTheirBytes(t *testing.T) {
	l := start(t)
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Go(func() {
			s, _, err := l.Open(t.Context(), Request{Name: "gust-1", Args: []string{"echo"}, Fresh: true})
			if err != nil {
				t.Error(err)
				return
			}
			defer s.Close()
			random := rand.New(rand.NewPCG(1, uint64(i)))
			sent := make([]byte, 3*window+random.IntN(window))
			for j := range sent {
				sent[j] = byte(random.Uint32())
			}
			go func() {
				for rest := sent; len(rest) > 0; {
					n := min(len(rest), 1+random.IntN(1<<17))
					if _, err := s.Write(rest[:n]); err != nil {
						t.Error(err)
						return
					}
					rest = rest[n:]
				}
			}()
			got := sha256.New()
			if _, err := io.CopyN(got, s, int64(len(sent))); err != nil {
				t.Error(err)
			}
			if want := sha256.Sum256(sent); !bytes.Equal(got.Sum(nil), want[:]) {
				t.Errorf("stream %d changed its bytes", i)
			}
		})
	}
	wg.Wait()
}

func TestUnreadStreamBlocksNobody(t *testing.T) {
	l := start(t)
	flood := l.open(t, "flood")
	defer flood.Close()
	for range 3 {
		s := l.open(t, "echo")
		fmt.Fprint(s, "hello")
		got := make([]byte, 5)
		if _, err := io.ReadFull(s, got); err != nil || string(got) != "hello" {
			t.Fatalf("%q %v", got, err)
		}
		s.Close()
	}
	flood.mu.Lock()
	defer flood.mu.Unlock()
	if flood.held > window {
		t.Fatalf("the client buffered %d bytes for one stream", flood.held)
	}
}

func ask(t *testing.T, s *Stream, text string) (pid string) {
	t.Helper()
	fmt.Fprintln(s, text)
	line, err := bufio.NewReader(s).ReadString('\n')
	pid, answer, _ := strings.Cut(strings.TrimSpace(line), " ")
	if err != nil || answer != text {
		t.Fatalf("answered %q to %q: %v", line, text, err)
	}
	return pid
}

func TestIdleCommandsServeLaterClients(t *testing.T) {
	l := start(t)
	first := l.open(t, "lines")
	pid := ask(t, first, "one")
	if err := first.Keep(); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		names, err := l.Detach(t.Context(), time.Minute)
		if err != nil || !slices.Equal(names, []string{"gust-1"}) {
			t.Fatal(names, err)
		}
		if _, _, err := l.Open(t.Context(), Request{}); err == nil {
			t.Fatal("used a connection after handing it over")
		}
		l.greet(t) // Another process continues on the same pipes.
		s, reused, err := l.Open(t.Context(), Request{Key: "lines", Name: "gust-1", Args: []string{"lines"}, Idle: 60})
		if err != nil || !reused || ask(t, s, fmt.Sprint(i)) != pid {
			t.Fatal("did not reuse the idle command", reused, err)
		}
		if err := s.Keep(); err != nil {
			t.Fatal(err)
		}
	}
	other, reused, err := l.Open(t.Context(), Request{Key: "other", Name: "gust-1", Args: []string{"lines"}})
	if err != nil || reused {
		t.Fatal("reused a command with another key", err)
	}
	other.Close()
	fresh, reused, err := l.Open(t.Context(), Request{Key: "lines", Name: "gust-1", Args: []string{"lines"}, Fresh: true})
	if err != nil || reused || ask(t, fresh, "new") == pid {
		t.Fatal("did not start a fresh command", err)
	}
	fresh.Close()
}

func TestIdleCommandExpires(t *testing.T) {
	l := start(t)
	s, _, err := l.Open(t.Context(), Request{Key: "lines", Name: "gust-1", Args: []string{"lines"}, Idle: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Keep(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1500 * time.Millisecond)
	if names, err := l.Detach(t.Context(), time.Minute); err != nil || len(names) != 0 {
		t.Fatal("kept a command past its time", names, err)
	}
	l.greet(t)
}

func TestIdleOverflowKeepsMaximum(t *testing.T) {
	l := start(t)
	s, _, err := l.Open(t.Context(), Request{Key: "lines", Name: "gust-1", Args: []string{"lines"}, Idle: 9223372037})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Keep(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1500 * time.Millisecond)
	if names, err := l.Detach(t.Context(), time.Minute); err != nil || len(names) != 1 {
		t.Fatal("overflowing idle expired immediately", names, err)
	}
	l.greet(t)
}

// Streams that end in every way just before a handover must not leave a
// frame behind for the next client.
func TestHandoverIsClean(t *testing.T) {
	l := start(t)
	for range 30 {
		var streams []*Stream
		for _, program := range []string{"flood", "echo", "fail", "lines"} {
			streams = append(streams, l.open(t, program))
		}
		for _, s := range streams {
			s.Close()
		}
		if _, err := l.Detach(t.Context(), time.Minute); err != nil {
			t.Fatal(err)
		}
		l.greet(t)
	}
}

func TestErrorsReachTheirStream(t *testing.T) {
	l := start(t)
	if _, _, err := l.Open(t.Context(), Request{Args: []string{"refused"}}); err == nil || !strings.Contains(err.Error(), "not an enrolled worker") {
		t.Fatal("lost the reason", err)
	}
	s := l.open(t, "fail")
	if _, err := io.ReadAll(s); err == nil || !strings.Contains(err.Error(), "machine is gone") {
		t.Fatal("lost the last words of the command", err)
	}
	if _, err := s.Write([]byte("more")); err == nil {
		t.Fatal("wrote to a command that ended")
	}
	ok := l.open(t, "lines")
	ask(t, ok, "still here")
	ok.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := l.Open(ctx, Request{Args: []string{"echo"}}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestLostConnectionEndsEverything(t *testing.T) {
	l := start(t)
	waiting := l.open(t, "echo")
	l.open(t, "deaf")
	kept := l.open(t, "lines")
	if err := kept.Keep(); err != nil {
		t.Fatal(err)
	}
	begin := time.Now()
	l.out.Close()
	if _, err := waiting.Read(make([]byte, 1)); err == nil {
		t.Fatal("a stream survived its connection")
	}
	if err := <-l.done; err != nil {
		t.Fatal(err)
	}
	l.done <- nil // for the cleanup
	if d := time.Since(begin); d > 5*time.Second {
		t.Fatalf("the relay needed %s to end its commands", d)
	}
	if l.Err() == nil {
		t.Fatal("the client did not notice")
	}
}

func TestProcessWaitKillsChildren(t *testing.T) {
	cmd := exec.Command("/bin/sh", "-c", "sleep 60 & echo $!; wait")
	c, err := Process(cmd)
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	if _, err := fmt.Fscanf(c.Out, "%d\n", &pid); err != nil {
		t.Fatal(err)
	}
	_ = c.In.Close()
	_ = c.Wait()
	deadline := time.Now().Add(2 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatal("child survived Wait")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestProcessClosesStdinWhenStdoutPipeFails(t *testing.T) {
	before := openDescriptors(t)
	cmd := exec.Command("/bin/true")
	cmd.Stdout = io.Discard
	if _, err := Process(cmd); err == nil {
		t.Fatal("StdoutPipe succeeded with Stdout already set")
	}
	if after := openDescriptors(t); after > before {
		t.Fatalf("leaked %d descriptors", after-before)
	}
}

func openDescriptors(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

func TestBadPeersAreRefused(t *testing.T) {
	serve := func(frames ...[]byte) error {
		return Serve(context.Background(), bytes.NewReader(slices.Concat(frames...)), io.Discard, func(Request) (*Command, error) {
			return nil, errors.New("unused")
		})
	}
	frame := func(k kind, id uint32, body []byte) []byte {
		var b bytes.Buffer
		_ = newWire(nil, &b).send(k, id, body, nil)
		return b.Bytes()
	}
	for name, err := range map[string]error{
		"no greeting":    serve(frame(open, 1, []byte("{}"))),
		"second hello":   serve(Hello(), Hello()),
		"wrong version":  serve(frame(hello, 0, []byte(`{"Version":99}`))),
		"huge frame":     serve(Hello(), []byte{byte(data), 0, 0, 0, 1, 255, 255, 255, 255}),
		"cut frame":      serve(Hello(), frame(open, 1, []byte("{}"))[:10]),
		"reused stream":  serve(Hello(), frame(open, 1, []byte("{}")), frame(open, 1, []byte("{}"))),
		"broken request": serve(Hello(), frame(open, 1, []byte("{"))),
	} {
		// The first open can already have failed when the second arrives.
		if err == nil && name != "reused stream" {
			t.Errorf("accepted %s", name)
		}
	}
	f := newFlow(newWire(nil, io.Discard), 1)
	if f.push(make([]byte, window)) != nil || f.push([]byte{1}) == nil {
		t.Error("the window is not enforced")
	}
	if f.grant([]byte{0, 0, 0, 1}) == nil || f.grant([]byte{1}) == nil {
		t.Error("accepted invalid credit")
	}
}

func BenchmarkRelay(b *testing.B) {
	for _, streams := range []int{1, 16, 256} {
		b.Run(fmt.Sprintf("streams=%d", streams), func(b *testing.B) {
			a, c := io.Pipe()
			f := make([]*flow, streams)
			w := newWire(nil, c)
			for i := range f {
				f[i] = newFlow(w, uint32(i))
			}
			go func() {
				r := newWire(a, io.Discard)
				for {
					_, id, body, err := r.receive()
					if err != nil {
						return
					}
					_ = f[id].grant([]byte{0, 0, byte(len(body) >> 8), byte(len(body))})
				}
			}()
			block := make([]byte, 128<<10)
			b.SetBytes(int64(len(block)))
			i := 0
			for b.Loop() {
				if _, err := f[i%streams].Write(block); err != nil {
					b.Fatal(err)
				}
				i++
			}
			c.Close()
		})
	}
}

// A thousand commands at the same time, each a real process.
func TestThousandMachinesOnOneConnection(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a thousand processes")
	}
	const machines = 1000
	in, toRelay := io.Pipe()
	fromRelay, out := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- Serve(context.Background(), in, out, func(Request) (*Command, error) { return Process(exec.Command("/bin/cat")) })
		out.Close()
	}()
	go func() { _, _ = toRelay.Write(Hello()) }()
	c, err := Connect(fromRelay, toRelay)
	if err != nil {
		t.Fatal(err)
	}
	var ready, wg sync.WaitGroup
	ready.Add(machines)
	for i := range machines {
		wg.Go(func() {
			s, _, err := c.Open(t.Context(), Request{Name: fmt.Sprintf("gust-%d", i)})
			ready.Done()
			if err != nil {
				t.Error(err)
				return
			}
			defer s.Close()
			ready.Wait() // Every machine is connected before the first answers.
			want := fmt.Sprintf("answer from machine %d", i)
			got := make([]byte, len(want))
			fmt.Fprint(s, want)
			if _, err := io.ReadFull(s, got); err != nil || string(got) != want {
				t.Errorf("machine %d answered %q, %v", i, got, err)
			}
		})
	}
	wg.Wait()
	toRelay.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
