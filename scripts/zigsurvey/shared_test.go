package main

import (
	"io"
	"maps"
	"strings"
	"testing"

	"gust/scripts/internal/zigcheck"
)

func TestSharedSurvey(t *testing.T) {
	if _, _, err := parse([]string{"--project", "x", "--check-shared"}, io.Discard); err == nil {
		t.Fatal("accepted a private project with the public coverage check")
	}
	o, _, err := parse([]string{"--public", "--check-shared"}, io.Discard)
	if err != nil || !o.checkShared {
		t.Fatal("missing shared coverage check", err)
	}
	p := project{name: "gifsicle", library: "libgifsicle.so.1"}
	const exe = "bin/gifsicle-cli"
	cold := snapshot{exe: {digest: [32]byte{1}, linked: [32]byte{2}}}
	for _, tc := range []struct {
		name string
		edit func(zigcheck.Trace, snapshot)
	}{
		{"correct", nil},
		{"missing producer", func(tr zigcheck.Trace, _ snapshot) { delete(tr.Actions, "gifsicle") }},
		{"recompiled producer", func(tr zigcheck.Trace, _ snapshot) {
			tr.Actions["gifsicle"] = zigcheck.Event{Event: "local", Command: "build-lib"}
		}},
		{"lost consumer", func(tr zigcheck.Trace, _ snapshot) {
			tr.Actions["gifsicle-cli"] = zigcheck.Event{Event: "local", Command: "build-exe"}
		}},
		{"changed cache ID", func(_ zigcheck.Trace, files snapshot) {
			files[exe] = artifact{digest: [32]byte{3}, linked: [32]byte{2}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := maps.Clone(cold)
			tr := zigcheck.Trace{Actions: map[string]zigcheck.Event{
				"gifsicle":     {Event: "hit", Command: "build-lib"},
				"gifsicle-cli": {Event: "hit", Command: "build-exe"},
			}}
			if tc.edit != nil {
				tc.edit(tr, files)
			}
			if err := p.checkShared("clean", tr, cold, files); (err != nil) != (tc.edit != nil) {
				t.Fatalf("unexpected result: %v", err)
			}
		})
	}
	tr := zigcheck.Trace{Actions: map[string]zigcheck.Event{
		"gifsicle":     {Event: "local", Command: "build-lib"},
		"gifsicle-cli": {Event: "local", Command: "build-exe"},
	}}
	if err := p.checkShared("cold", tr, cold, cold); err != nil {
		t.Fatal(err)
	}
	if err := p.checkShared("cold", tr, nil, nil); err == nil {
		t.Fatal("missing runtime path proof")
	}
}

func TestSharedSurveyRejectsPass(t *testing.T) {
	p := project{name: "gifsicle", library: "libgifsicle.so.1", dir: fixture(t, fakeBuild), zig: "zig16"}
	o := options{samples: 1, gust: "gust", checkShared: true}
	err := o.measure(t.Context(), p, t.TempDir(), ranking{}, coverage{counts{}, counts{}}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "expected one shared library") {
		t.Fatalf("missed pinned compiler fallback: %v", err)
	}
}
