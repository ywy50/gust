package fleet

import (
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"gust/internal/worker"
	"gust/internal/zig"
)

func TestRangeEnrollment(t *testing.T) {
	isolatedConfig(t)
	for _, bad := range []string{
		"", "off", "gust-1", "gust-1..", "gust-3..gust-2", "gust-1..gust-1", "gust-a..gust-b",
		"gust-1..other-2", "-other-1..-other-2", "1..2", "bc-1..bc-2", "gust-1..gust-02", "gust-01..gust-2",
		"gust-1..gust-2..gust-4", "gust-1..gust-3, gust-4", "gust-1..gust-3,", "gust-1..gust-3,gust-4..gust-6",
		"gust-1..gust-3,gust-2", "gust-1..gust-3,gust-3", "gust-01..gust-03,gust-01",
		"gust-1..gust-3,gust-a,gust-a", "gust-1..gust-3,-other", "gust-1..gust-9999999999999999999999999",
		"gust-0..gust-" + strconv.Itoa(math.MaxInt),
	} {
		if c, err := LoadRanges(bad, ""); err == nil {
			t.Errorf("accepted %q as %+v", bad, c)
		}
	}
	if _, err := Load("[gust-1..gust-3]", ""); err == nil {
		t.Fatal("accepted compact syntax as a literal override")
	}
	c, err := LoadRanges("gust-08..gust-10,gust-8,gust-extra", "gateway")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GUST_WORKER_BIN", "/missing-compiler")
	if _, err := Cache(t.Context(), "gust-9", worker.CacheRequest{}); err == nil || !strings.Contains(err.Error(), "not enrolled") {
		t.Fatal("unselected name reached cache transport", err)
	}
	if _, err := Cache(t.Context(), "gust-09", worker.CacheRequest{}); err == nil || !strings.Contains(err.Error(), "missing-compiler") {
		t.Fatal("selected member failed cache membership", err)
	}
	c.LocalJobs = 1
	if c.BuildCapacity(100) != 6 {
		t.Fatal("incorrect job estimate")
	}
	want := []string{"gust-08", "gust-09", "gust-10", "gust-8", "gust-extra"}
	got, err := Load("", "")
	if err != nil || !slices.Equal(got.Workers, want) || got.Via != "gateway" {
		t.Fatalf("expanded %+v, %v", got, err)
	}
	raw, err := LoadPool("", "")
	if err != nil || !slices.Equal(raw.Workers, c.Workers) {
		t.Fatal(raw, err)
	}
	for _, name := range want {
		if _, err := raw.Exec(t.Context(), name, "true"); err != nil {
			t.Fatal(name, err)
		}
	}
	for _, name := range []string{"gust-9", "gust-07", "gust-11", "gust-010", raw.Workers[0]} {
		if _, err := raw.Exec(t.Context(), name, "true"); err == nil {
			t.Fatal("admitted", name)
		}
	}
	t.Setenv("GUST_WORKERS", "gust-1..gust-3")
	if c, err := LoadPool("", ""); err != nil || !slices.Equal(c.Workers, []string{"gust-1..gust-3"}) {
		t.Fatal("override expanded or retained range", c, err)
	}
}

func TestRangeProviders(t *testing.T) {
	isolatedConfig(t)
	for _, provider := range []string{"ssh", "/bin/true {name} {script}"} {
		t.Setenv("GUST_PROVIDER", provider)
		c, err := LoadRanges("9rack-node9..9rack-node11", "")
		if err != nil {
			t.Fatal(err)
		}
		cmd, err := c.Exec(t.Context(), "9rack-node10", "true")
		if err != nil || !slices.Contains(cmd.Args, "9rack-node10") {
			t.Fatal(cmd, err)
		}
		t.Setenv("GUST_WORKER_BIN", "/missing-compiler")
		if err := c.Ready(); err == nil || !strings.Contains(err.Error(), "missing-compiler") {
			t.Fatal("first member not resolved for doctor", err)
		}
		if err := c.Save(); err != nil {
			t.Fatal(err)
		}
		t.Setenv("GUST_PROVIDER", "sortie")
		if _, err := LoadPool("", ""); err == nil {
			t.Fatal("Sortie accepted machine names that it refuses")
		}
	}
}

func TestRangePool(t *testing.T) {
	for _, via := range []bool{false, true} {
		t.Run(strconv.FormatBool(via), func(t *testing.T) {
			base := fakePool(t, "gust-1")
			if via {
				behindGateway(t, base)
			}
			base.config.Workers = []string{"[gust-01..gust-03]", "gust-spare"}
			p := next(t, base)
			for i, err := range p.Check() {
				if err != nil {
					t.Fatalf("check %d: %v", i, err)
				}
			}
			if len(p.hosts) != 4 {
				t.Fatalf("opened %d workers", len(p.hosts))
			}
			for i, name := range []string{"gust-01", "gust-02", "gust-03", "gust-spare"} {
				if p.hosts[i].name != name {
					t.Fatal("wrong worker", i, p.hosts[i].name)
				}
			}
			if via {
				logins(t, "relay")
			}
		})
	}
}

func TestRangeBillion(t *testing.T) {
	isolatedConfig(t)
	c, err := LoadRanges("gust-1..gust-1000000000,gust-spare", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	path, _ := configPath()
	if st, err := os.Stat(path); err != nil || st.Size() > 200 {
		t.Fatal("expanded worker file", err)
	}
	if _, err := Load("", ""); err == nil {
		t.Fatal("attempted bulk expansion")
	}
	c, err = LoadPool("", "")
	if err != nil {
		t.Fatal(err)
	}
	c.Route, c.LocalJobs = "remote", 2
	p := New(t.Context(), c, nil, zig.Tool{}, "")
	defer p.Close()
	if p.workerCount() != 1000000001 || len(c.Workers) != 2 || c.BuildCapacity(math.MaxUint32) != 4 {
		t.Fatal("eager range or unsafe job budget")
	}
	for i, name := range map[int]string{0: "gust-1", 999999999: "gust-1000000000", 1000000000: "gust-spare"} {
		if _, err := p.destination(&host{order: i, name: name}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.destination(&host{order: 123, name: "gust-123"}); err == nil {
		t.Fatal("wrong reservation passed")
	}
	if errs := p.Check(); len(errs) != 1 || errs[0] == nil {
		t.Fatal("unbounded probe")
	}
	for i := range 4 {
		s, err := p.take(nil)
		if err != nil || s.host.name != "gust-"+strconv.Itoa(i+1) {
			t.Fatal("unexpected scheduling", err)
		}
		defer p.release(s, nil, nil, nil)
	}
	if len(p.hosts) != 4 {
		t.Fatal("allocated idle hosts")
	}
}

func BenchmarkRangeSelection(b *testing.B) {
	for _, tc := range []struct {
		name  string
		names []string
	}{
		{"explicit100k", fleetOf(100000)}, {"range100k", []string{"[gust-0..gust-99999]"}}, {"range1b", []string{"[gust-0..gust-999999999]"}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			c := Config{Workers: tc.names, LocalJobs: 1}
			b.ReportAllocs()
			for b.Loop() {
				p := newPool(b.Context(), c, nil, worker.Hello{})
				if _, err := p.destination(&host{order: 99999, name: "gust-99999"}); err != nil {
					b.Fatal(err)
				}
				p.Close()
			}
		})
	}
}
