//go:build linux && amd64

package app

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// newStateProject adds simulated workers. Each one has its own home. A file
// named after a worker with the suffix .down makes it unreachable.
func newStateProject(t *testing.T, workers string) (*zigProject, string) {
	t.Helper()
	p, gust := newKeepProject(t)
	sortie := filepath.Join(p.root, "sortie")
	script := "#!/bin/sh\nhere=$(dirname \"$0\")\n[ ! -e \"$here/$2.down\" ] || exit 1\nmkdir -p \"$here/$2\"\nexec env -i PATH=/bin:/usr/bin HOME=\"$here/$2\" PATH=\"$(dirname " + p.zig + "):/bin:/usr/bin\" sh -c \"$4\"\n"
	if err := os.WriteFile(sortie, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	run, err := os.MkdirTemp("", "zws-") // Socket paths are short.
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(run) })
	p.env = append(p.env, "XDG_RUNTIME_DIR="+run, "GUST_KEEPALIVE=10m", "GUST_ZIG_KEEP=on", "GUST_ROUTE=remote",
		"GUST_WORKERS="+workers, "GUST_SORTIE="+sortie, "GUST_WORKER_BIN="+gust)
	t.Cleanup(func() {
		if out, err := exec.Command("env", append(slices.Clone(p.env), gust, "workers", "disconnect")...).CombinedOutput(); err != nil {
			t.Errorf("%v: %s", err, out)
		}
	})
	return p, gust
}

var stateRead = regexp.MustCompile(`read (\d+) bytes$`)

func bytesRead(t *testing.T, e event) int {
	t.Helper()
	m := stateRead.FindStringSubmatch(e.Reason)
	if m == nil {
		t.Fatalf("no size in %+v", e)
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

func editPart(p *zigProject, text string) {
	p.write("part.zig", strings.Replace(keepPart, "one", text, 1))
}

func outputs(t *testing.T, p *zigProject, worker string) (actions, large int) {
	t.Helper()
	err := filepath.WalkDir(filepath.Join(p.root, worker, ".cache/gust/worker"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if strings.Contains(path, "/worker/actions/") {
			actions++
		}
		if strings.Contains(path, "/worker/blobs/") && info.Size() > 1<<20 {
			large++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return actions, large
}

// reusesState checks placement, reuse and transfer of each edit.
func reusesState(updates *int) func(*testing.T, event) {
	full, machine := 0, map[string]string{}
	return func(t *testing.T, e event) {
		// Only a new compiler may start on any worker.
		anywhere := machine[e.Name] == "" || strings.HasPrefix(e.Reason, "started: no compiler was running")
		if e.Worker == "" || !anywhere && e.Worker != machine[e.Name] {
			t.Errorf("wrong machine, was %s: %+v", machine[e.Name], e)
		}
		machine[e.Name] = e.Worker
		if strings.HasPrefix(e.Reason, "started") {
			full = bytesRead(t, e)
		}
		if strings.HasPrefix(e.Reason, "updated") {
			*updates++
			if read := bytesRead(t, e); read*10 > full {
				t.Errorf("read %d bytes, and %d for the full compile", read, full)
			}
			if e.Received < 1<<20 || e.WireReceived*10 > e.Received || e.Sent > 4<<10 {
				t.Errorf("transfer: %+v", e)
			}
		}
	}
}

func TestWorkerStateFollowsEdits(t *testing.T) {
	p, gust := newStateProject(t, "gust-a")
	updates := 0
	check := reusesState(&updates)
	var running []int
	followEdits(t, p, gust, func(t *testing.T, e event) {
		check(t, e)
		now := processes(t, p.root, "-fincremental")
		if strings.HasPrefix(e.Reason, "updated") && !slices.Equal(now, running) {
			t.Errorf("processes %v became %v", running, now)
		}
		running = now
	})
	if updates < 15 {
		t.Errorf("only %d updates", updates)
	}
	// Two programs without an option and two with one were compiled as usual.
	if actions, large := outputs(t, p, "gust-a"); actions != 4 || large > 4 {
		t.Errorf("%d action records and %d programs in the worker's cache", actions, large)
	}
}

func TestWorkerStateSurvivesFailures(t *testing.T) {
	p, gust := newStateProject(t, "gust-a,gust-b")
	project := filepath.Join(p.root, "project")
	n := 0
	build := func(want string) event {
		t.Helper()
		n++
		editPart(p, fmt.Sprint("edit ", n))
		events, failure := keepBuild(t, p, gust)
		e := events["app"]
		if failure != "" || e.Event != "kept" || !strings.HasPrefix(e.Reason, want) {
			t.Fatalf("want %s: %+v %s", want, events, failure)
		}
		if got := behavior(t, project); !strings.Contains(got, fmt.Sprintf("edit %d ", n)) {
			t.Fatal(got)
		}
		return e
	}
	keepBuild(t, p, gust)
	first := build("started: no compiler was running")
	if e := build("updated"); e.Worker != first.Worker {
		t.Errorf("the edit left %s: %+v", first.Worker, e)
	}

	// The compiler dies.
	for _, pid := range processes(t, p.root, "-fincremental") {
		if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
	}
	if e := build("started: "); e.Worker != first.Worker {
		t.Errorf("left a healthy worker: %+v", e)
	}
	build("updated")

	// The worker is lost together with its compilers.
	for _, name := range []string{"gust-a", "gust-b"} {
		if name == first.Worker {
			if err := os.WriteFile(filepath.Join(p.root, name+".down"), nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, pid := range processes(t, filepath.Join(p.root, first.Worker), "__worker") {
		if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
	}
	keepUntil(t, "its compilers ended", func() bool {
		return len(processes(t, filepath.Join(p.root, first.Worker), "-fincremental")) == 0
	})
	second := build("started: " + first.Worker + " could not take the edit")
	if second.Worker == first.Worker {
		t.Errorf("used a lost worker: %+v", second)
	}
	if e := build("updated"); e.Worker != second.Worker {
		t.Errorf("forgot the new worker: %+v", e)
	}

	// Another build holds the compiler. This one has a session of its own.
	if err := os.Remove(filepath.Join(p.root, first.Worker+".down")); err != nil {
		t.Fatal(err)
	}
	busy := processes(t, p.root, "-fincremental")
	for _, pid := range busy {
		if err := syscall.Kill(pid, syscall.SIGSTOP); err != nil {
			t.Fatal(err)
		}
	}
	editPart(p, "busy")
	waiting := p.command(gust, "--trace=json", "zig", "build")
	var log bytes.Buffer
	waiting.Stdout, waiting.Stderr = &log, &log
	if err := waiting.Start(); err != nil {
		t.Fatal(err)
	}
	keepUntil(t, "a job waits for the stopped compiler", func() bool {
		held, _ := filepath.Glob(filepath.Join(p.root, second.Worker, ".cache/gust/worker/locks/compile-*"))
		for _, path := range held {
			f, err := os.Open(path)
			if err != nil {
				continue
			}
			err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
			f.Close()
			if err != nil {
				return true
			}
		}
		return false
	})
	events, failure := keepBuild(t, p, gust)
	if e := events["app"]; failure != "" || e.Event != "kept" || !strings.HasPrefix(e.Reason, "started") {
		t.Errorf("waited for a busy worker: %+v %s", events, failure)
	}
	for _, pid := range busy {
		_ = syscall.Kill(pid, syscall.SIGCONT)
	}
	if err := waiting.Wait(); err != nil {
		t.Errorf("the waiting build: %v\n%s", err, log.Bytes())
	}
	if got := behavior(t, project); !strings.Contains(got, `"busy`) {
		t.Error(got)
	}
}

func TestWorkerStateDiscardsARace(t *testing.T) {
	p, gust := newStateProject(t, "gust-a")
	keepBuild(t, p, gust)
	editPart(p, "two")
	cmd := p.command(gust, "--trace=json", "zig", "build")
	var log bytes.Buffer
	cmd.Stdout, cmd.Stderr = &log, &log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	keepUntil(t, "both compilers started", func() bool { return len(processes(t, p.root, "-fincremental")) == 2 })
	editPart(p, "three")
	if err := cmd.Wait(); err != nil {
		t.Fatalf("%v\n%s", err, log.Bytes())
	}
	for _, e := range traceEvents(t, log.Bytes()) {
		if e.Event == "kept" {
			t.Errorf("accepted a result for changed sources: %+v", e)
		}
	}
	if got := behavior(t, filepath.Join(p.root, "project")); !strings.Contains(got, `"three`) {
		t.Error(got)
	}
	// The worker compiled what it was sent, so its compiler can go on.
	editPart(p, "four")
	if events, _ := keepBuild(t, p, gust); !strings.HasPrefix(events["app"].Reason, "updated") {
		t.Errorf("%+v", events["app"])
	}
	if got := behavior(t, filepath.Join(p.root, "project")); !strings.Contains(got, `"four`) {
		t.Error(got)
	}
}

func TestWorkerStateIsPrivateAndEnds(t *testing.T) {
	p, gust := newStateProject(t, "gust-a")
	keepBuild(t, p, gust)
	editPart(p, "two")
	keepBuild(t, p, gust)
	count := func() int { return len(processes(t, p.root, "-fincremental")) }
	if count() != 2 {
		t.Fatalf("%d compilers for two steps", count())
	}
	// The same sources in another project.
	other := *p
	other.root = filepath.Join(p.root, "other")
	if err := os.CopyFS(filepath.Join(other.root, "project"), os.DirFS(filepath.Join(p.root, "project"))); err != nil {
		t.Fatal(err)
	}
	editPart(&other, "three")
	if events, _ := keepBuild(t, &other, gust); !strings.HasPrefix(events["app unkept"].Reason, "first build") {
		t.Errorf("another project: %+v", events)
	}
	editPart(&other, "four")
	if events, _ := keepBuild(t, &other, gust); !strings.HasPrefix(events["app"].Reason, "started") || count() != 4 {
		t.Errorf("another project shares a compiler: %+v, %d compilers", events["app"], count())
	}
	// Another client of the same machine, in the first project. The machine's
	// four places are taken, so it compiles as usual.
	client := *p
	run, err := os.MkdirTemp("", "zws-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(run)
	client.env = append(slices.Clone(p.env), "GUST_CACHE_DIR="+filepath.Join(p.root, "gust2"), "XDG_RUNTIME_DIR="+run)
	editPart(p, "five")
	events, _ := keepBuild(t, &client, gust)
	if e := events["app"]; e.Event != "remote" || !strings.Contains(events["app unkept"].Reason, "already kept") || count() != 4 {
		t.Errorf("another client: %+v, %d compilers", events, count())
	}
	if out, err := client.command(gust, "workers", "disconnect").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	p.env = append(p.env, "GUST_CONFIG="+filepath.Join(p.root, "workers.json"))
	if out, err := p.command(gust, "workers", "clear").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	keepUntil(t, "workers clear ended every process", func() bool { return len(processes(t, p.root, "")) == 0 })
	for _, pattern := range []string{"gust-a/.cache/gust/worker/compilers/[0-9]", "gust/remote-programs"} {
		if left, _ := filepath.Glob(filepath.Join(p.root, pattern)); len(left) != 0 {
			t.Errorf("left %q", left)
		}
	}
}

// TestWorkerStateLive repeats the edits on enrolled machines. Name a worker
// file of its own in GUST_TEST_STATE_CONFIG. It keeps its session open only
// for the test.
func TestWorkerStateLive(t *testing.T) {
	config := os.Getenv("GUST_TEST_STATE_CONFIG")
	if config == "" {
		t.Skip("set GUST_TEST_STATE_CONFIG to a worker file")
	}
	p, gust := newKeepProject(t)
	run, err := os.MkdirTemp("", "zws-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(run)
	p.env = slices.DeleteFunc(p.env, func(s string) bool { return strings.HasPrefix(s, "GUST_WORKERS=") || strings.HasPrefix(s, "HOME=") })
	p.env = append(p.env, "HOME="+os.Getenv("HOME"), "SSH_AUTH_SOCK="+os.Getenv("SSH_AUTH_SOCK"), "XDG_RUNTIME_DIR="+run,
		"GUST_CONFIG="+config, "GUST_KEEPALIVE=5m", "GUST_ZIG_KEEP=5m", "GUST_ROUTE=remote", "GUST_WORKER_BIN="+gust)
	defer func() {
		out, err := p.command(gust, "workers", "disconnect").CombinedOutput()
		t.Logf("%s%v", out, err)
	}()
	updates := 0
	check := reusesState(&updates)
	followEdits(t, p, gust, func(t *testing.T, e event) {
		t.Logf("%s on %s: %s, sent %d, received %d of %d bytes", e.Name, e.Worker, e.Reason, e.WireSent, e.WireReceived, e.Received)
		check(t, e)
	})
	if updates < 15 {
		t.Errorf("only %d updates", updates)
	}
}
