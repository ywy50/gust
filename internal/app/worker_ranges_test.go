package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gust/internal/fleet"
)

func TestWorkerRangesCLI(t *testing.T) {
	f := newShellFixture(t)
	file := filepath.Join(f.root, "workers.json")
	f.env = append(f.env, "GUST_CONFIG="+file, "XDG_RUNTIME_DIR="+f.root, "GUST_KEEPALIVE=off")
	show := func(action string, args ...string) []workerStatus {
		t.Helper()
		out, diag := f.run(0, append([]string{"workers", action, "--json"}, args...)...)
		var r workerReport
		if json.Unmarshal([]byte(out), &r) != nil || diag != "" {
			t.Fatalf("invalid response %q, %q", out, diag)
		}
		return r.Workers
	}
	const interval = "gust-01..gust-04"
	if got := show("set", interval); len(got) != 1 || got[0].Name != interval {
		t.Fatal("changed literal name", got)
	}
	got := show("set", "--ranges", interval, "gust-extra")
	if len(got) != 5 || got[0].Name != "gust-01" || got[3].Name != "gust-04" || got[4].Name != "gust-extra" || !slices.Equal(got, show("list")) {
		t.Fatal("range/list mismatch", got)
	}
	before, err := os.ReadFile(file)
	if err != nil || !bytes.Contains(before, []byte("["+interval+"]")) {
		t.Fatal("selection did not remain compact", err)
	}
	for _, bad := range []string{"gust-03", "1-outside", "gust-9..gust-10"} {
		_, diag := f.run(2, "workers", "set", "--ranges", interval, bad, "--json")
		after, err := os.ReadFile(file)
		if err != nil || !bytes.Equal(before, after) || !json.Valid([]byte(diag)) {
			t.Fatal("invalid selection changed enrollment", bad, diag, err)
		}
	}
	large := show("set", "--ranges", "gust-1..gust-1000000000")
	if len(large) != 1 || large[0].Status != "range" || !slices.Equal(large, show("list")) {
		t.Fatal("missing compact summary", large)
	}
	if _, diag := f.run(2, "workers", "check"); !strings.Contains(diag, "--workers") {
		t.Fatal(diag)
	}
}

func TestWorkerRangesManagement(t *testing.T) {
	t.Setenv("GUST_CONFIG", filepath.Join(t.TempDir(), "workers.json"))
	for _, key := range []string{"GUST_WORKERS", "GUST_VIA", "GUST_SORTIE", "GUST_PROVIDER"} {
		t.Setenv(key, "")
	}
	t.Setenv("GUST_PROVIDER", "ssh")
	p, err := parse([]string{"workers", "set", "--ranges", "node-9..node-11", "--json"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := workers(t.Context(), options{}, p); err != nil {
		t.Fatal(err)
	}
	p, err = parse([]string{"workers", "list", "--json"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := workers(t.Context(), options{}, p); err != nil {
		t.Fatal(err)
	}
	c, err := fleet.LoadPool("", "")
	if err != nil || c.Provider != "ssh" || len(c.Workers) != 1 {
		t.Fatal(c, err)
	}
	c.Workers = []string{"[node-1..node-5000]"}
	if r := workerList(c, nil); r.Workers[0].Status != "range" {
		t.Fatal(r)
	}
	t.Setenv("GUST_CACHE_DIR", t.TempDir())
	if err := os.WriteFile(os.Getenv("GUST_CONFIG"), []byte(`{"workers":["[node-1..other-3]"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	b := build{ctx: t.Context()}
	if code, err := b.start("unused", []string{"build"}); code != 2 || err != nil {
		t.Fatal("invalid saved range reached the compiler", code, err)
	}
}
