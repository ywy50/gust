//go:build linux

package linkcheck

import (
	"bytes"
	"context"
	"crypto/sha256"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

var memoryBaseline = flag.String("link-memory-baseline", "", "old Gust binary for the paired concurrent link measurement")

// Sample the two linker processes in this isolated scope. Reading each
// driver's Maxrss separately would conceal whether the peaks overlap.
func linkerRSS(dir string) (count, kib int) {
	data, _ := os.ReadFile(filepath.Join(dir, "cgroup.procs"))
	for _, pid := range strings.Fields(string(data)) {
		status, err := os.ReadFile(filepath.Join("/proc", pid, "status"))
		if err != nil {
			continue
		}
		fields := strings.Fields(string(status))
		if len(fields) < 2 || (fields[1] != "ld.lld" && fields[1] != "lld") {
			continue
		}
		i := slices.Index(fields, "VmRSS:")
		if i >= 0 && i+1 < len(fields) {
			n, _ := strconv.Atoi(fields[i+1])
			count++
			kib += n
		}
	}
	return
}

func executableDigest(t *testing.T, path string) string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, f); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", hash.Sum(nil))
}

type pairResult struct{ elapsed, cpu, concurrent, kib int }

func (s suite) pair(binary, scope, want string) pairResult {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(s.t.Context(), 30*time.Second)
	defer cancel()
	var commands [2]*exec.Cmd
	var output [2]bytes.Buffer
	for i := range commands {
		target := fmt.Sprintf("program%d", i)
		if err := os.Remove(filepath.Join(s.dir, target)); err != nil && !os.IsNotExist(err) {
			s.t.Fatal(err)
		}
		cmd := exec.CommandContext(ctx, binary, "--local", "--trace=json", s.cxx, "payload.c.o", "-Wl,-v", "-o", target)
		cmd.Dir = s.dir
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + s.dir, "TMPDIR=" + s.dir, "GUST_CACHE_DIR=" + filepath.Join(s.dir, "cache"), "GUST_LINKER=lld", "GUST_WORKERS=off", "CCACHE_DISABLE=1", "LC_ALL=C", "GOMAXPROCS=2"}
		cmd.Stdout, cmd.Stderr = &output[i], &output[i]
		commands[i] = cmd
	}
	done := make(chan error, len(commands))
	start := time.Now()
	for _, cmd := range commands {
		go func() { done <- cmd.Run() }()
	}
	ticks := time.NewTicker(2 * time.Millisecond)
	defer ticks.Stop()
	var result pairResult
	for finished := 0; finished < len(commands); {
		select {
		case err := <-done:
			finished++
			if err != nil {
				s.t.Errorf("concurrent link failed: %v", err)
			}
		case <-ticks.C:
			n, kib := linkerRSS(scope)
			result.concurrent = max(result.concurrent, n)
			result.kib = max(result.kib, kib)
		}
	}
	result.elapsed = int(time.Since(start).Microseconds())
	for i, cmd := range commands {
		log := output[i].String()
		if cmd.ProcessState == nil || !cmd.ProcessState.Success() || !strings.Contains(log, `"name":"lld","reason":"selected"`) || !strings.Contains(log, "LLD ") || strings.Contains(log, "retry after") {
			s.t.Fatalf("LLD link not verified: %s", log)
		}
		result.cpu += int((cmd.ProcessState.UserTime() + cmd.ProcessState.SystemTime()).Microseconds())
		path := filepath.Join(s.dir, fmt.Sprintf("program%d", i))
		if executableDigest(s.t, path) != want {
			s.t.Fatal("changed executable")
		}
		s.run("", path)
	}
	return result
}

func TestConcurrentLinkMemory(t *testing.T) {
	if *memoryBaseline == "" {
		t.Skip("requires a baseline and candidate")
	}
	if !filepath.IsAbs(*memoryBaseline) || !filepath.IsAbs(*gust) || *rounds < 1 || *rounds > 12 {
		t.Fatal("use absolute Gust paths and 1–12 rounds")
	}
	groups, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		t.Fatal(err)
	}
	_, group, _ := strings.Cut(string(groups), "0::")
	scope := filepath.Join("/sys/fs/cgroup", strings.TrimSpace(group))
	if filepath.Base(scope) != os.Getenv("GUST_HEADLESS_SCOPE") || !strings.HasPrefix(filepath.Base(scope), "gust-headless-") {
		t.Fatal("requires a dedicated headless cgroup v2 scope")
	}
	limit, err := os.ReadFile(filepath.Join(scope, "memory.max"))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("scope memory.max=%s", strings.TrimSpace(string(limit)))
	for _, cc := range strings.Split(*drivers, ",") {
		cxx := map[string]string{"gcc": "g++", "clang": "clang++"}[cc]
		if cxx == "" {
			t.Fatal("unknown driver", cc)
		}
		s := suite{t, t.TempDir(), cc, cxx}
		s.compile("payload.c", "volatile unsigned char data[32<<20] = {42}; int main(void){return data[0]!=42;}", cc, true)
		var want string
		binaries := [2]string{*memoryBaseline, *gust}
		for _, bin := range binaries {
			s.run("lld", bin, "--local", cxx, "payload.c.o", "-Wl,-v", "-o", "warm")
			digest := executableDigest(t, filepath.Join(s.dir, "warm"))
			if want != "" && digest != want {
				t.Fatal("warmup output changed")
			}
			want = digest
		}
		var samples [2][]pairResult
		for round := range *rounds {
			for j := range binaries {
				i := (round + j) % 2
				samples[i] = append(samples[i], s.pair(binaries[i], scope, want))
			}
		}
		for i, rows := range samples {
			median := func(f func(pairResult) int) int {
				var values []int
				for _, row := range rows {
					values = append(values, f(row))
				}
				slices.Sort(values)
				return (values[(len(values)-1)/2] + values[len(values)/2]) / 2
			}
			t.Logf("driver=%s variant=%s rounds=%d pair_us=%d cpu_us=%d sampled_linkers=%d sampled_rss_KiB=%d", cxx, []string{"baseline", "candidate"}[i], *rounds,
				median(func(r pairResult) int { return r.elapsed }), median(func(r pairResult) int { return r.cpu }), median(func(r pairResult) int { return r.concurrent }), median(func(r pairResult) int { return r.kib }))
		}
	}
}
