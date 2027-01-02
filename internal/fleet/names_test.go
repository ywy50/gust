package fleet

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A stand-in for Sortie records its arguments, so these checks never touch a real session.
func TestSortieSessionNames(t *testing.T) {
	dir := isolatedConfig(t)
	sortie, record := filepath.Join(dir, "sortie"), filepath.Join(dir, "arguments")
	if err := os.WriteFile(sortie, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" >> \"$RECORD\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RECORD", record)
	t.Setenv("GUST_SORTIE", sortie)
	t.Setenv("GUST_PROVIDER", "sortie")
	reach := func(c Config) []string {
		t.Helper()
		if err := os.RemoveAll(record); err != nil {
			t.Fatal(err)
		}
		for _, name := range c.Workers {
			cmd, err := c.Exec(t.Context(), name, "true")
			if err != nil {
				t.Fatal(err)
			}
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s: %v %s", name, err, out)
			}
		}
		data, err := os.ReadFile(record)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Fields(string(data))
	}
	calls := func(names ...string) (want []string) {
		for _, name := range names {
			want = append(want, "exec", name, "--", "true")
		}
		return want
	}

	names := []string{"team-gust-1", "gust-1", "a", "Render_2.x-", "b" + strings.Repeat("c", 62)}
	t.Setenv("GUST_WORKERS", strings.Join(names, ","))
	c, err := Load("", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := reach(c); !slices.Equal(got, calls(names...)) {
		t.Errorf("Sortie received %q", got)
	}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GUST_WORKERS", "")
	if c, err = Load("", ""); err != nil || !slices.Equal(c.Workers, names) {
		t.Errorf("saved names became %q, %v", c.Workers, err)
	}
	if _, err := c.Exec(t.Context(), "team-gust-2", "true"); err == nil {
		t.Error("reached a session that nobody listed")
	}

	if c, err = LoadRanges("team-gust-09..team-gust-11", ""); err != nil {
		t.Fatal(err)
	}
	if c, err = c.Explicit(); err != nil {
		t.Fatal(err)
	}
	if got := reach(c); !slices.Equal(got, calls("team-gust-09", "team-gust-10", "team-gust-11")) {
		t.Errorf("Sortie received %q", got)
	}

	for _, name := range []string{"", "-a", "--help", "a b", " a", "a\n", "a;b", "$(id)", "`id`", "a'b", "a&b", "a|b", "a>b", "a*", "a/b",
		"user@host", "host:22", "é", "_a", ".a", "1a", "0103-120000", "bc-1", "[a-1..a-2", "b" + strings.Repeat("c", 63)} {
		for _, via := range []string{"", "gateway"} {
			c := Config{Workers: []string{name}, Via: via}
			if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "worker") {
				t.Errorf("accepted %q: %v", name, err)
			}
			if _, err := c.Exec(t.Context(), name, "true"); err == nil {
				t.Errorf("made a command for %q", name)
			}
		}
	}
}
