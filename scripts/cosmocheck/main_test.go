package main

import "testing"

func TestParseEvents(t *testing.T) {
	stderr := "warning: unused variable\n" +
		`{"event":"hit","key":"abc123","command":"cosmocc","name":"main.c","cached":true}` + "\n" +
		"not json\n" +
		`{"event":"local","key":"def456","command":"cosmoc++","name":"app.cc"}` + "\n"
	evs := parseEvents(stderr)
	if len(evs) != 2 || evs[0] != (traceEvent{Event: "hit", Key: "abc123", Command: "cosmocc", Name: "main.c", Cached: true}) ||
		evs[1] != (traceEvent{Event: "local", Key: "def456", Command: "cosmoc++", Name: "app.cc"}) {
		t.Fatalf("unexpected events: %+v", evs)
	}
}
