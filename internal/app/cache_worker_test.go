package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"gust/internal/fleet"
	"gust/internal/report"
	"gust/internal/store"
)

func TestCacheWorkerOptions(t *testing.T) {
	t.Setenv("GUST_CONFIG", filepath.Join(t.TempDir(), "workers.json"))
	t.Setenv("GUST_WORKERS", "gust-unknown")
	for _, tc := range []struct {
		args string
		opts options
		kind string
	}{
		{"stats --worker=", options{}, "usage"},
		{"stats --worker gust-a", options{local: true}, "usage"},
		{"stats --worker gust-a", options{bypass: true}, "usage"},
		{"stats --worker gust-a", options{via: "gateway"}, "usage"},
		{"prune --max-size 0", options{names: "gust-a"}, "usage"},
		{"prune --max-size 0 --worker gust-unknown", options{}, "config"},
		{"prune --worker gust-a", options{}, "usage"},
		{"clear --worker gust-a", options{}, "usage"},
		{"verify --worker gust-a", options{}, "usage"},
		{"stats --worker gust-a --worker gust-b", options{}, "usage"},
		{"prune --worker gust-a --max-size -1", options{}, "usage"},
	} {
		args := append([]string{"cache"}, strings.Fields(tc.args)...)
		_, err := own(t.Context(), tc.opts, args, "dev", "unused")
		var e *report.Error
		if !errors.As(err, &e) || e.Kind != tc.kind {
			t.Errorf("%q: %v", tc.args, err)
		}
	}
}

func TestWorkerCacheCLI(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("worker requires linux amd64")
	}
	exe := gustBinary(t)
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	write := func(name, data string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(data), 0700); err != nil {
			t.Fatal(err)
		}
		return p
	}
	// Run the uploaded executable with an isolated home. No network or Zig.
	provider := write("sortie", `#!/bin/sh
set -eu
test "$#" = 4 && test "$1" = exec && test "$2" = gust-a && test "$3" = --
echo "$2" >> "$TEMP_WORKER/contacts"
exec env -i PATH=/bin:/usr/bin HOME="$TEMP_WORKER/$2" sh -c "$4"
`)
	write("ssh", `#!/bin/sh
set -eu
for last; do :; done
echo via >> "$TEMP_WORKER/contacts"
exec sh -c "$last"
`)
	t.Setenv("PATH", dir+":/bin:/usr/bin")
	t.Setenv("TEMP_WORKER", dir)
	t.Setenv("GUST_CONFIG", filepath.Join(dir, "workers.json"))
	t.Setenv("GUST_CACHE_DIR", filepath.Join(dir, "local"))
	t.Setenv("GUST_WORKER_BIN", exe)
	for _, key := range []string{"GUST_PROVIDER", "GUST_VIA", "GUST_WORKERS", "GUST_SORTIE", "GUST_ZIG"} {
		t.Setenv(key, "must-not-use")
	}
	c := fleet.Config{Workers: []string{"gust-a", "gust-b"}, Via: "saved", Sortie: provider}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	seed := func(root string) *store.Store {
		s, err := store.Open(root)
		if err != nil {
			t.Fatal(err)
		}
		f := store.File{Hash: store.Sum([]byte("abc")), Size: 3, Path: "out"}
		if err := s.Put(f, strings.NewReader("abc")); err != nil {
			t.Fatal(err)
		}
		if err := s.Save(store.Sum([]byte("key")), store.Result{Files: []store.File{f}}); err != nil {
			t.Fatal(err)
		}
		past := time.Now().Add(-2 * store.Grace)
		if err := os.Chtimes(s.Blob(f.Hash), past, past); err != nil {
			t.Fatal(err)
		}
		return s
	}
	remote := seed(filepath.Join(dir, "gust-a/.cache/gust/worker"))
	other := seed(filepath.Join(dir, "gust-b/.cache/gust/worker"))
	client := seed(os.Getenv("GUST_CACHE_DIR"))
	before, err := remote.Usage()
	if err != nil {
		t.Fatal(err)
	}
	run := func(line string) cacheReport {
		t.Helper()
		p, err := parse(strings.Fields("cache " + line + " --worker gust-a --json"))
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		code, err := cacheCommand(ctx, options{}, p, &buf)
		if code != 0 || err != nil {
			t.Fatalf("%s: %d %v", line, code, err)
		}
		var r cacheReport
		if err := json.Unmarshal(buf.Bytes(), &r); err != nil || r.Worker != "gust-a" || r.Path != "~/.cache/gust/worker" {
			t.Fatalf("%s: %s %v", line, buf.String(), err)
		}
		return r
	}
	if r := run("stats"); r.Usage != before || r.Removed != nil {
		t.Fatal(r)
	}
	if r := run("prune --max-size 0 --dry-run"); !r.DryRun || r.Removed == nil || *r.Removed != before.Bytes || r.Usage != before {
		t.Fatal(r)
	}
	if u, err := remote.Usage(); err != nil || u != before {
		t.Fatal(u, err)
	}
	if r := run("prune --max-size 0"); r.DryRun || r.Removed == nil || *r.Removed != before.Bytes || r.Usage != (store.Usage{}) {
		t.Fatal(r)
	}
	p, err := parse([]string{"cache", "stats", "--worker", "gust-a"})
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if code, err := cacheCommand(ctx, options{}, p, &output); err != nil || code != 0 || !strings.Contains(output.String(), "Worker    gust-a") || !strings.Contains(output.String(), "Size      0 B") {
		t.Fatal(output.String(), err)
	}
	for _, s := range []*store.Store{other, client} {
		if u, err := s.Usage(); err != nil || u != before {
			t.Fatal(u, err)
		}
	}
	cmd := exec.CommandContext(ctx, exe, "cache", "stats", "--worker", "gust-a", "--json")
	if result, err := cmd.CombinedOutput(); err != nil || !bytes.Contains(result, []byte(`"worker":"gust-a"`)) {
		t.Fatalf("CLI: %s %v", result, err)
	}
	contacts, err := os.ReadFile(filepath.Join(dir, "contacts"))
	if err != nil || string(contacts) != strings.Repeat("via\ngust-a\n", 5) {
		t.Fatalf("%s %v", contacts, err)
	}
	fail := func(kind string) {
		t.Helper()
		output.Reset()
		_, err := cacheCommand(ctx, options{}, p, &output)
		var known *report.Error
		if !errors.As(err, &known) || known.Kind != kind || output.Len() != 0 {
			t.Fatalf("want %s, got %v and %s", kind, err, output.String())
		}
	}
	if err := os.Chmod(remote.Dir, 0777); err != nil {
		t.Fatal(err)
	}
	output.Reset()
	if _, err := cacheCommand(ctx, options{}, p, &output); err != nil {
		t.Fatalf("repair world-writable worker cache: %v", err)
	}
	if info, err := os.Lstat(remote.Dir); err != nil || info.Mode().Perm() != 0700 {
		t.Fatalf("worker cache mode after repair: %v %v", info, err)
	}
	// Simulate a provider that starts a relay instead of a worker. The
	// cache stream must fail before sending any maintenance command.
	write("sortie", "#!/bin/sh\necho GUST-HAVE\nexec \"$GUST_WORKER_BIN\" __relay\n")
	fail("network")
	write("sortie", "#!/bin/sh\nexit 1\n")
	fail("network")
	t.Setenv("GUST_WORKER_BIN", filepath.Join(dir, "missing"))
	fail("config")
	write("workers.json", "{")
	fail("config")
}
