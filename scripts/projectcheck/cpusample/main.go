// Command cpusample measures numbered Zig compilers from an isolated pilot.
// Only counters, program numbers and copy checks for supplied keys leave the machine.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

type identity struct {
	pid   int
	start uint64
}
type task struct {
	part  int
	ticks uint64
}
type reading struct {
	Ticks, ExtraTicks, Peak, Full, Scans, ElapsedMS int
	Seen                                            []int
}

func program(args []string, size int) (int, bool) {
	if len(args) < 5 || args[1] != "build-exe" || !slices.Contains(args, "--listen=-") {
		return 0, false
	}
	i := slices.Index(args, "--name")
	if i < 0 || i+1 >= len(args) {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimPrefix(args[i+1], "part"))
	return n, err == nil && n >= 0 && n < size && args[i+1] == "part"+strconv.Itoa(n)
}

func counters(data []byte) (uint64, uint64, bool) {
	i := bytes.LastIndexByte(data, ')')
	if i < 0 {
		return 0, 0, false
	}
	f := strings.Fields(string(data[i+1:]))
	if len(f) < 20 {
		return 0, 0, false
	}
	u, a := strconv.ParseUint(f[11], 10, 64)
	s, b := strconv.ParseUint(f[12], 10, 64)
	start, c := strconv.ParseUint(f[19], 10, 64)
	return start, u + s, a == nil && b == nil && c == nil
}

type observer struct {
	size, cpus int
	seen       map[int]bool
	bytes      int64
	prev       map[identity]task
}

func (o *observer) scan() map[identity]task {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		panic(err)
	}
	out := make(map[identity]task)
	for _, d := range entries {
		pid, err := strconv.Atoi(d.Name())
		if err != nil {
			continue
		}
		base := "/proc/" + d.Name()
		exe, err := os.Readlink(base + "/exe")
		if err != nil || filepath.Base(exe) != "zig" {
			continue
		}
		if st, err := os.Stat(base + "/exe"); err != nil || st.Size() != o.bytes {
			continue
		}
		raw, err := os.ReadFile(base + "/cmdline")
		if err != nil {
			continue
		}
		n, ok := program(strings.Split(string(raw), "\x00"), o.size)
		if !ok {
			continue
		}
		raw, err = os.ReadFile(base + "/stat")
		if err != nil {
			continue
		}
		start, cpu, ok := counters(raw)
		if ok {
			out[identity{pid, start}] = task{n, cpu}
		}
	}
	return out
}

func (o *observer) step(r *reading, bounded bool) {
	cur := o.scan()
	o.add(r, cur, bounded)
}

func (o *observer) add(r *reading, cur map[identity]task, bounded bool) {
	r.Scans++
	r.Peak = max(r.Peak, len(cur))
	if len(cur) >= o.cpus {
		r.Full++
	}
	for id, v := range cur {
		if !o.seen[v.part] {
			r.Seen = append(r.Seen, v.part)
			o.seen[v.part] = true
		}
		if p, ok := o.prev[id]; ok && p.part == v.part && v.ticks >= p.ticks {
			if bounded {
				r.Ticks += int(v.ticks - p.ticks)
			} else {
				r.ExtraTicks += int(v.ticks - p.ticks)
			}
		}
	}
	o.prev = cur
}

func (o *observer) window(ms int, r reading) reading {
	start := time.Now()
	o.step(&r, false)
	for {
		if remaining := time.Duration(ms)*time.Millisecond - time.Since(start); remaining > 0 {
			time.Sleep(min(20*time.Millisecond, remaining))
			o.step(&r, true)
		} else {
			break
		}
	}
	slices.Sort(r.Seen)
	r.ElapsedMS = int(time.Since(start).Milliseconds())
	return r
}

func main() {
	if len(os.Args) != 4 {
		panic("expected program count, CPU count and compiler size")
	}
	size, err := strconv.Atoi(os.Args[1])
	cpus, err2 := strconv.Atoi(os.Args[2])
	if err != nil || err2 != nil || size <= 0 || cpus <= 0 {
		panic("invalid sample parameters")
	}
	length, err := strconv.ParseInt(os.Args[3], 10, 64)
	if err != nil || length <= 0 {
		panic("invalid compiler size")
	}
	o := observer{size: size, cpus: cpus, seen: map[int]bool{}, bytes: length}
	stat, err := os.ReadFile("/proc/self/stat")
	if _, _, ok := counters(stat); err != nil || !ok {
		panic("process accounting unavailable")
	}
	fmt.Println("ready")
	input := bufio.NewScanner(os.Stdin)
	enc := json.NewEncoder(os.Stdout)
	requests := make(chan string)
	go func() {
		defer close(requests)
		for input.Scan() {
			requests <- input.Text()
		}
	}()
	var extra reading
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			if o.prev != nil {
				o.step(&extra, false)
			}
		case req, ok := <-requests:
			if !ok || req == "stop" {
				return
			}
			if line, ok := strings.CutPrefix(req, "copies "); ok {
				home, err := os.UserHomeDir()
				if err != nil {
					return
				}
				state, err := checkCopies(filepath.Join(home, ".cache", "gust", "worker"), line)
				if err != nil || enc.Encode(state) != nil {
					return
				}
				continue
			}
			ms, err := strconv.Atoi(req)
			if err != nil || ms < 0 || ms > 1000 {
				panic("invalid window")
			}
			if ms == 0 {
				clear(o.seen)
				o.prev = nil
				extra = reading{}
			}
			if err := enc.Encode(o.window(ms, extra)); err != nil {
				panic(err)
			}
			extra = reading{}
			if ms == 0 {
				o.prev = nil
			}
		}
	}
}
