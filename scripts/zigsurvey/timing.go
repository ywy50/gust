package main

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"gust/scripts/internal/zigcheck"
)

// Zig truncates timings to an integer in the largest fitting unit. Reused
// dependency lines never contain a duration. Do not infer elapsed time from
// Gust's pass event: the compiler has yet to run when that event is emitted.
var compileTime = regexp.MustCompile(`(?m)^[ |]*\+- compile (?:exe|lib|obj|test) (.+?) (?:Debug|ReleaseSmall|ReleaseFast|ReleaseSafe|debug|small|fast|safe) [^\n]+? success ([0-9]+)(ns|us|ms|s|m)(?: MaxRSS:[^\n]*)?$`)
var cacheHash = regexp.MustCompile(`\.zig-cache/o/[0-9a-f]{32}/`)

type interval struct{ low, high time.Duration }
type row struct {
	calls, measured int
	interval
	targets map[string]bool
}
type ranking map[string]*row

func (r ranking) add(project string, tr zigcheck.Trace, stderr []byte) error {
	if len(tr.Passes) == 0 {
		return nil
	}
	counts := map[string]int{}
	timing := map[string]interval{}
	for _, m := range compileTime.FindAllSubmatch(stderr, -1) {
		name := string(m[1])
		unit, _ := time.ParseDuration("1" + string(m[3]))
		v, err := time.ParseDuration(string(m[2]) + string(m[3]))
		if err != nil || v > 24*time.Hour {
			return fmt.Errorf("invalid Zig step duration for %q", name)
		}
		counts[name]++
		timing[name] = interval{v, v + unit}
	}
	passes := map[string]int{}
	for _, p := range tr.Passes {
		passes[p.Name]++
	}
	for _, p := range tr.Passes {
		if p.Reason == "" {
			return errors.New("pass without reason")
		}
		reason := cacheHash.ReplaceAllString(p.Reason, ".zig-cache/o/…/")
		a := r[reason]
		if a == nil {
			a = &row{targets: map[string]bool{}}
			r[reason] = a
		}
		a.calls++
		target := cmp.Or(p.Name, "(unnamed)")
		_, compiled := tr.Actions[p.Name]
		if p.Name != "" && counts[p.Name] == 1 && passes[p.Name] == 1 && !compiled {
			a.measured++
			a.low += timing[p.Name].low
			a.high += timing[p.Name].high
		} else {
			target += " (unmeasured)"
		}
		a.targets[project+"/"+target] = true
	}
	return nil
}

func (r ranking) print(w io.Writer) {
	fmt.Fprintln(w, "\nCLEAN REBUILD PASSES   Summed Zig step durations across samples, upper bound excluded")
	if len(r) == 0 {
		fmt.Fprintln(w, "  No pass-throughs")
		return
	}
	reasons := slices.Sorted(maps.Keys(r))
	slices.SortStableFunc(reasons, func(a, b string) int { return cmp.Compare(r[b].low, r[a].low) })
	fmt.Fprintf(w, "%10s  %10s  %12s  %s\n", "AT LEAST", "BELOW", "TIMED/TOTAL", "REASON")
	for _, reason := range reasons {
		a := r[reason]
		lo, hi := "-", "-"
		if a.measured > 0 {
			lo, hi = a.low.String(), a.high.String()
		}
		fmt.Fprintf(w, "%10s  %10s  %12s  %s\n", lo, hi, fmt.Sprintf("%d/%d", a.measured, a.calls), reason)
		for _, target := range slices.Sorted(maps.Keys(a.targets)) {
			fmt.Fprintf(w, "  %s\n", target)
		}
	}
}

func inspect(stderr []byte) (zigcheck.Trace, error) {
	tr, err := zigcheck.Parse(stderr)
	if err != nil {
		return tr, err
	}
	if len(tr.Retries) > 0 || tr.Summary.Remote > 0 {
		return tr, errors.New("unexpected worker activity")
	}
	if len(tr.Passes)+len(tr.Actions) == 0 {
		return tr, errors.New("no compiler actions in build")
	}
	for _, a := range tr.Actions {
		if a.Cached != (a.Event == "hit") || a.Worker != "" {
			return tr, fmt.Errorf("invalid local action %s", a.Name)
		}
	}
	return tr, nil
}

func (r ranking) collect(w io.Writer, name string, tr zigcheck.Trace, stderr []byte) error {
	for _, n := range slices.Sorted(maps.Keys(tr.Actions)) {
		a := tr.Actions[n]
		if a.Event == "local" {
			fmt.Fprintf(w, "  Recompiled  %s/%s  %s\n", name, n, cmp.Or(strings.TrimSpace(a.Reason), "no reason reported"))
		}
	}
	return r.add(name, tr, stderr)
}
