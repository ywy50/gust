package main

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"

	"gust/scripts/internal/zigcheck"
)

func TestRanking(t *testing.T) {
	data := []byte(`{"event":"pass","name":"tool","reason":"-rpath","duration_ms":0}
{"event":"pass","name":"lib","reason":"-rpath","duration_ms":88888}
{"event":"pass","name":"unit 1","reason":"other"}
{"event":"pass","name":"multi","reason":"unknown"}
{"event":"pass","reason":"unknown"}
{"event":"pass","name":"short","reason":"fast"}
{"event":"pass","name":"missing","reason":"unknown"}
{"event":"summary","pass":7}
Build Summary: 8/8 steps succeeded
install success
+- install tool success
|  +- compile exe tool ReleaseSmall native success 122ms MaxRSS:79M
|     +- compile lib lib ReleaseSmall native success 1s MaxRSS:4M
|     +- compile lib lib ReleaseSmall native (reused)
|     +- compile lib lib ReleaseSmall native (+1 more reused dependencies)
|     +- install lib success 5m
|     +- compile exe bad small native success 1m MaxRSS:77M
|     +- compile exe multi small native success 9s
|     +- compile exe multi small native success 8s
|     +- compile test unit 1 small native success 42us MaxRSS:99M
   +- compile obj short Debug native success 3ns
`)
	tr, err := inspect(data)
	if err != nil {
		t.Fatal(err)
	}
	r := ranking{}
	var b bytes.Buffer
	for range 2 {
		if err := r.collect(&b, "example", tr, data); err != nil {
			t.Fatal(err)
		}
	}
	if got := r["-rpath"]; got.measured != 4 || got.low != 2244*time.Millisecond || got.high != 4246*time.Millisecond {
		t.Fatal(got)
	}
	if got := r["other"]; got.low != 84*time.Microsecond || got.high != 86*time.Microsecond {
		t.Fatal(got)
	}
	if got := r["unknown"]; got.measured != 0 || got.calls != 6 {
		t.Fatal(got)
	}
	r.print(&b)
	out := b.String()
	for _, want := range []string{"4/4", "6ns", "example/tool", "example/unit 1", "example/multi (unmeasured)", "example/(unnamed) (unmeasured)", "example/missing (unmeasured)"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %s", want, out)
		}
	}
	if strings.Index(out, "-rpath") >= strings.Index(out, "other") {
		t.Fatal(out)
	}
}

func TestCollisionsAndTimingFailures(t *testing.T) {
	pass := zigcheck.Event{Name: "dup", Reason: ".zig-cache/o/" + strings.Repeat("a", 32) + "/lib.so.1"}
	for _, tr := range []zigcheck.Trace{
		{Passes: []zigcheck.Event{pass, pass}},
		{Passes: []zigcheck.Event{pass}, Actions: map[string]zigcheck.Event{"dup": {}}},
	} {
		r := ranking{}
		if err := r.add("p", tr, []byte("+- compile exe dup small native success 1m")); err != nil {
			t.Fatal(err)
		}
		if got := r[".zig-cache/o/…/lib.so.1"]; got == nil || got.measured != 0 {
			t.Fatalf("ambiguous: %+v", got)
		}
	}
	if err := (ranking{}).add("p", zigcheck.Trace{Passes: []zigcheck.Event{{}}}, nil); err == nil {
		t.Fatal("accepted missing reason")
	}
	if err := (ranking{}).add("p", zigcheck.Trace{Passes: []zigcheck.Event{pass}}, []byte("+- compile exe x small native success 999999999m")); err == nil {
		t.Fatal("accepted impossible timing")
	}
}

func TestInspectRejectsInvalidTraces(t *testing.T) {
	key := strings.Repeat("a", 64)
	for _, bad := range []string{
		"", `{"event":"summary"}`, `{"event":"summary","pass":3}`,
		"{\"event\":\"retry\"}\n{\"event\":\"summary\"}",
		fmt.Sprintf("{\"event\":\"remote\",\"key\":%q,\"name\":\"a\",\"command\":\"test\"}\n{\"event\":\"summary\",\"remote\":1}", key),
		fmt.Sprintf("{\"event\":\"hit\",\"key\":%q,\"name\":\"a\",\"command\":\"test\"}\n{\"event\":\"summary\",\"hits\":1}", key),
	} {
		if _, err := inspect([]byte(bad)); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	tr := zigcheck.Trace{Actions: map[string]zigcheck.Event{"native": {Event: "local", Reason: "not cached"}}}
	var b bytes.Buffer
	r := ranking{}
	if err := r.collect(&b, "p", tr, nil); err != nil {
		t.Fatal(err)
	}
	r.print(&b)
	if !strings.Contains(b.String(), "p/native  not cached") || !strings.Contains(b.String(), "No pass-throughs") {
		t.Fatal(b.String())
	}
}

func TestReasonCounts(t *testing.T) {
	c := coverage{counts{}, counts{}}
	var b bytes.Buffer
	c.client.print(&b, "TITLE")
	if !strings.Contains(b.String(), "0  none") {
		t.Fatal(b.String())
	}
	for _, project := range []string{"one", "two"} {
		c.collect(project, zigcheck.Trace{
			Passes: []zigcheck.Event{{Name: "tool", Reason: `unsupported argument "/a/b"`}, {Reason: `unsupported argument "c/d"`}},
			Actions: map[string]zigcheck.Event{
				"x": {Event: "local", Reason: "not cached: a.h: computed include macro A", ClientOnly: "debug build"},
				"y": {Event: "local", Reason: "not cached: b.h: computed include macro B"},
				"z": {Event: "local", Reason: "not cached: b.h changed around the time of the build"},
				"h": {Event: "hit", ClientOnly: "debug build"},
				"n": {Event: "local"},
			},
		})
	}
	c.uncached.print(&b, "TITLE")
	c.client.print(&b, "TITLE")
	for _, want := range []string{"4  unsupported argument PATH\n", "4  not cached: computed include macro\n", "2  not cached: a file changed around", "2  no reason reported\n", "4  debug build\n", "one/(unnamed)", "two/h"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("missing %q in %s", want, b.String())
		}
	}
}
