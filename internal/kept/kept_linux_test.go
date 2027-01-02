package kept

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"gust/internal/store"
)

// The test binary stands in for Zig and for the keeper.
func TestMain(m *testing.M) {
	switch os.Getenv("KEPT_TEST") {
	case "zig":
		fakeZig(os.Args[1])
	case "keeper":
		if err := Keep(os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func fakeZig(mode string) {
	send := func(tag uint32, body string) {
		head := binary.LittleEndian.AppendUint32(nil, tag)
		_, _ = os.Stdout.Write(append(binary.LittleEndian.AppendUint32(head, uint32(len(body))), body...))
	}
	send(0, "0.17.1")
	for updates := 1; ; updates++ {
		if _, err := io.ReadFull(os.Stdin, make([]byte, 8)); err != nil {
			os.Exit(1)
		}
		switch {
		case mode == "crash" && updates == 2:
			fmt.Fprintln(os.Stderr, "panic: fake")
			os.Exit(1)
		case mode == "hang" && updates == 2:
			select {}
		case mode == "long":
			_, _ = os.Stdout.Write([]byte{6, 0, 0, 0, 255, 255, 255, 255})
		case mode == "lock":
			f, _ := os.Create("locked")
			_ = syscall.Flock(int(f.Fd()), syscall.LOCK_SH)
			defer f.Close()
		}
		send(2, fmt.Sprint("update ", updates))
		send(1, strings.Repeat("\x00", 8))
	}
}

func keeping(t *testing.T) string {
	t.Helper()
	cache := t.TempDir()
	Command = os.Args[0]
	t.Setenv("KEPT_TEST", "keeper")
	env = os.Environ()
	t.Cleanup(func() {
		if _, err := Stop(cache); err != nil {
			t.Error(err)
		}
		env = []string{}
	})
	return cache
}

func request(t *testing.T, mode, key string, inputs ...Input) Request {
	return Request{
		Key: store.Sum([]byte(key)), Dir: t.TempDir(), Args: []string{os.Args[0], mode, "--name", key},
		Env: []string{"KEPT_TEST=zig"}, Inputs: inputs, Idle: time.Minute, Since: time.Now(),
	}
}

func ask(t *testing.T, cache string, r Request) *Lease {
	t.Helper()
	l, err := Ask(t.Context(), cache, r)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

func TestUpdatesReuseOneCompiler(t *testing.T) {
	cache := keeping(t)
	zig := Input{Path: "a.zig", Hash: "1", Zig: true, Stamp: store.Stamp{Size: 1}}
	edited := Input{Path: "a.zig", Hash: "2", Zig: true, Stamp: store.Stamp{Size: 1, Modified: 1}}
	hidden := Input{Path: "a.zig", Hash: "3", Zig: true, Stamp: edited.Stamp}
	data := Input{Path: "b.txt", Hash: "1"}
	changed := Input{Path: "b.txt", Hash: "2", Stamp: store.Stamp{Modified: 1}}
	var pid int
	for i, step := range []struct {
		inputs []Input
		reason string
	}{
		{[]Input{zig}, "no compiler was running"},
		{[]Input{edited}, ""},
		{[]Input{edited}, ""},
		{[]Input{hidden}, "a.zig changed but kept its size and time"},
		{[]Input{hidden, data}, "the set of input files changed"},
		{[]Input{zig, data}, ""},
		{[]Input{zig, changed}, "b.txt changed"},
	} {
		r := request(t, "", "app", step.inputs...)
		l := ask(t, cache, r)
		if l.Started != (step.reason != "") || l.Reason != step.reason || l.Started == (l.PID == pid) {
			t.Errorf("step %d: %+v", i, l.Update)
		}
		if !strings.Contains(string(l.Reply), "0.17.1") || !strings.Contains(string(l.Reply), fmt.Sprint("update ", l.Updates)) {
			t.Errorf("step %d: incomplete conversation %q", i, l.Reply)
		}
		if old := pid; l.Started && old != 0 && alive(old) {
			t.Errorf("step %d: the old compiler still runs", i)
		}
		pid = l.PID
		l.Accept()
		l.Close()
	}
	// Without Accept the compiler cannot be trusted.
	l := ask(t, cache, request(t, "", "app", zig, changed))
	l.Close()
	for alive(pid) {
		time.Sleep(time.Millisecond)
	}
	if l := ask(t, cache, request(t, "", "app", zig, changed)); !l.Started {
		t.Error("reused a compiler whose result was discarded")
	}
}

func TestOneBuildPerCompilerAndFourCompilers(t *testing.T) {
	cache := keeping(t)
	start := time.Now()
	held := ask(t, cache, request(t, "", "0"))
	if _, err := Ask(t.Context(), cache, request(t, "", "0")); !errors.Is(err, ErrBusy) {
		t.Errorf("second build: %v", err)
	}
	for i := 1; i < maxCompilers; i++ {
		ask(t, cache, request(t, "", fmt.Sprint(i))).Accept()
	}
	r := request(t, "", "new")
	r.Since = start
	if _, err := Ask(t.Context(), cache, r); err == nil {
		t.Error("evicted a compiler that this build had used")
	}
	ask(t, cache, request(t, "", "new")).Accept()
	list, err := List(cache)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, c := range list {
		names = append(names, c.Name)
	}
	if slices.Sort(names); !slices.Equal(names, []string{"0", "2", "3", "new"}) {
		t.Errorf("kept %q", names)
	}
	held.Accept()
	if n, err := Stop(cache); n != maxCompilers || err != nil {
		t.Errorf("stopped %d: %v", n, err)
	}
	for _, c := range list {
		if alive(c.PID) {
			t.Errorf("%s still runs", c.Name)
		}
	}
}

func TestBrokenCompilersAreStopped(t *testing.T) {
	cache := keeping(t)
	if _, err := Ask(t.Context(), cache, request(t, "long", "long")); err == nil || !strings.Contains(err.Error(), "too long") {
		t.Errorf("endless answer: %v", err)
	}
	ask(t, cache, request(t, "crash", "crash")).Accept()
	if _, err := Ask(t.Context(), cache, request(t, "crash", "crash")); err == nil || !strings.Contains(err.Error(), "panic: fake") {
		t.Errorf("crash: %v", err)
	}
	ask(t, cache, request(t, "hang", "hang")).Accept()
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(50*time.Millisecond, cancel)
	if _, err := Ask(ctx, cache, request(t, "hang", "hang")); err == nil {
		t.Error("a hanging compiler answered")
	}
	for {
		list, err := List(cache)
		if err != nil {
			t.Fatal(err)
		}
		if len(list) == 0 {
			break
		}
		if slices.ContainsFunc(list, func(c Compiler) bool { return c.Name != "hang" }) {
			t.Fatalf("kept %+v", list)
		}
		time.Sleep(time.Millisecond)
	}
	entries, err := os.ReadDir(filepath.Join(cache, "compilers"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() {
			t.Errorf("left %s", e.Name())
		}
	}
}

func TestIdleCompilersHoldNoLocks(t *testing.T) {
	cache := keeping(t)
	r := request(t, "lock", "lock")
	for range 2 {
		l := ask(t, cache, r)
		f, err := os.Open(filepath.Join(r.Dir, "locked"))
		if err != nil {
			t.Fatal(err)
		}
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); !errors.Is(err, syscall.EWOULDBLOCK) {
			t.Fatalf("the fake compiler holds no lock: %v", err)
		}
		l.Accept()
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			t.Error("an idle compiler blocks others:", err)
		}
		f.Close()
		if !alive(l.PID) {
			t.Error("the compiler was stopped")
		}
	}
}

func TestIdle(t *testing.T) {
	for text, want := range map[string]time.Duration{"": 0, "off": 0, "on": defaultIdle, "90s": 90 * time.Second} {
		t.Setenv("GUST_ZIG_KEEP", text)
		if got, err := Idle(); got != want || err != nil {
			t.Errorf("%q: %v %v", text, got, err)
		}
	}
	for _, text := range []string{"yes", "-1s", "0.5s", "25h"} {
		t.Setenv("GUST_ZIG_KEEP", text)
		if _, err := Idle(); err == nil {
			t.Errorf("accepted %q", text)
		}
	}
}
