package fleet

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func isolatedConfig(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "settings"))
	for _, key := range []string{"GUST_VIA", "GUST_SORTIE", "GUST_CONFIG", "GUST_WORKERS", "GUST_WORKER_BIN", "GUST_WORKER_SLOTS", "GUST_PROVIDER", "GUST_ROUTE", "GUST_LOCAL_JOBS"} {
		t.Setenv(key, "")
	}
	return dir
}

func TestWorkerSlotOverride(t *testing.T) {
	isolatedConfig(t)
	if err := (Config{Workers: []string{"gust-1"}, WorkerSlots: 4}).Save(); err != nil {
		t.Fatal(err)
	}
	if c, err := Load("", ""); err != nil || c.WorkerSlots != 4 {
		t.Fatalf("saved slots = %d, %v", c.WorkerSlots, err)
	}
	t.Setenv("GUST_WORKER_SLOTS", "0")
	if c, err := Load("", ""); err != nil || c.WorkerSlots != 0 {
		t.Fatalf("automatic override = %d, %v", c.WorkerSlots, err)
	}
	for _, bad := range []string{"-1", "auto"} {
		t.Setenv("GUST_WORKER_SLOTS", bad)
		if _, err := Load("", ""); err == nil {
			t.Errorf("accepted GUST_WORKER_SLOTS=%s", bad)
		}
	}
}

func TestConfigEnrollment(t *testing.T) {
	dir := isolatedConfig(t)
	t.Chdir(dir)
	path, err := configPath()
	if err != nil || !filepath.IsAbs(path) || !strings.HasSuffix(path, "/gust/workers.json") {
		t.Fatalf("config path %q: %v", path, err)
	}
	// A checkout-local file alone must never opt a build into upload.
	if err := os.WriteFile("workers.json", []byte(`{"workers":["gust-local"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := Load("", ""); err != nil || len(got.Workers) != 0 {
		t.Fatalf("unconfigured build selected workers: %+v, %v", got, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("load created state: %v", err)
	}
	t.Setenv("GUST_KEEPALIVE", "off")
	t.Setenv("GUST_CONFIG", filepath.Join("private", "pool.json"))
	saved := Config{Workers: []string{"gust-a", "gust-b"}, Via: "gateway", Sortie: "go/bin/sortie"}
	if err := saved.Save(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat("private/pool.json")
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("saved file mode: %v", info.Mode())
	}
	if err := (Config{Workers: []string{"not-enrolled"}}).Save(); err == nil {
		t.Fatal("invalid session was saved")
	}
	if got, err := Load("", ""); err != nil || !reflect.DeepEqual(got, saved) {
		t.Fatalf("saved config: %+v, %v", got, err)
	}
	if err := os.Chmod("private/pool.json", 0666); err != nil {
		t.Fatal(err)
	}
	if _, err := Load("", ""); err == nil {
		t.Fatal("loaded a world-writable worker config")
	}
	if err := os.Chmod("private/pool.json", 0600); err != nil {
		t.Fatal(err)
	}
	// A replacement fleet does not inherit an unrelated saved gateway.
	if got, err := Load("gust-only", ""); err != nil || !reflect.DeepEqual(got, Config{Workers: []string{"gust-only"}}) {
		t.Fatalf("unsaved worker override: %+v, %v", got, err)
	}
	t.Setenv("GUST_VIA", "env-host")
	t.Setenv("GUST_SORTIE", "env-bin")
	assertConfig := func(names, via string, want Config) {
		t.Helper()
		got, err := Load(names, via)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("Load(%q,%q) = %+v, %v, want %+v", names, via, got, err, want)
		}
	}
	assertConfig("", "", Config{Workers: saved.Workers, Via: "env-host", Sortie: "env-bin"})
	t.Setenv("GUST_WORKERS", "gust-c,gust-d gust-e")
	assertConfig("", "", Config{Workers: []string{"gust-c", "gust-d", "gust-e"}, Via: "env-host", Sortie: "env-bin"})
	assertConfig("gust-cli", "cli-host", Config{Workers: []string{"gust-cli"}, Via: "cli-host", Sortie: "env-bin"})
	assertConfig("off", "", Config{Workers: nil, Via: "env-host", Sortie: "env-bin"})
	t.Setenv("GUST_WORKERS", "")
	if err := os.WriteFile("private/pool.json", []byte(`{"workers":[`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load("", ""); err == nil {
		t.Fatal("corrupt configuration silently accepted")
	}
	t.Setenv("GUST_WORKERS", "off")
	assertConfig("", "", Config{Workers: nil, Via: "env-host", Sortie: "env-bin"})
}

func TestRejectUnsafeRoute(t *testing.T) {
	isolatedConfig(t)
	valid := "gust-1"
	bad := []Config{
		{Workers: []string{valid, valid}},
		{Workers: []string{valid, "not-gust"}},
	}
	for _, name := range []string{"", "gust", "gust-", "gust-.", "gust-../host", "gust-1\n", "gust-a;true", "gust-$(hostname)", "gust-" + strings.Repeat("x", 59)} {
		bad = append(bad, Config{Workers: []string{name}})
	}
	for _, host := range []string{"-oProxyCommand=x", "guest@", "user@@host", "a@-host", "one two", "a;true", "server\n"} {
		bad = append(bad, Config{Workers: []string{valid}, Via: host})
	}
	for _, bin := range []string{"-f", "sortie --other", "bin;true", "a'quoted", "$(command)", "a\nx"} {
		bad = append(bad, Config{Workers: []string{valid}, Via: "gateway", Sortie: bin})
	}
	for _, cfg := range bad {
		if err := cfg.Validate(); err == nil {
			t.Errorf("accepted %+v", cfg)
		}
		if cmd, err := cfg.Exec(t.Context(), cfg.Workers[0], "true"); cmd != nil || err == nil {
			t.Errorf("command created for invalid route %+v", cfg)
		}
	}
}

func TestExecOnlyEnrolledSessions(t *testing.T) {
	// Inspect argv without running any external command.
	dir := isolatedConfig(t)
	t.Setenv("PATH", dir)
	for _, name := range []string{"ssh", "sortie"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nexit 97\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	const name = "gust-node_9.2"
	cfg := Config{Workers: []string{name}}
	const script = "echo one\necho two"
	cmd, err := cfg.Exec(t.Context(), name, script)
	if err != nil || !slices.Equal(cmd.Args, []string{"sortie", "exec", name, "--", script}) {
		t.Fatalf("local command: %v, %v", cmd, err)
	}
	t.Setenv("PATH", t.TempDir())
	if fallback, err := cfg.Exec(t.Context(), name, script); err != nil || fallback.Path != filepath.Join(dir, "go", "bin", "sortie") {
		t.Fatalf("unexpected binary fallback: %v, %v", fallback, err)
	}
	t.Setenv("PATH", dir)
	cfg.Via = "user@build-host"
	cfg.Sortie = "go/bin/sortie"
	cmd, err = cfg.Exec(t.Context(), name, script)
	if err != nil {
		t.Fatal(err)
	}
	if cmd.Args[0] != "ssh" || !slices.Contains(cmd.Args, "-T") || !slices.Contains(cmd.Args, "BatchMode=yes") ||
		!slices.Equal(cmd.Args[len(cmd.Args)-3:], []string{"--", cfg.Via, "go/bin/sortie exec " + name + " -- '" + script + "'"}) {
		t.Fatalf("unexpected gateway command %q", cmd.Args)
	}
	if cmd, err := cfg.Exec(t.Context(), name, "a'quote"); err != nil || !strings.HasSuffix(cmd.Args[len(cmd.Args)-1], ` 'a'\''quote'`) {
		t.Fatalf("an apostrophe could end the argument: %q %v", cmd.Args, err)
	}
	for _, via := range []string{"", "gateway"} {
		cfg.Via = via
		for _, other := range []string{"gust-unlisted", "other-project", "-a", ""} {
			if cmd, err := cfg.Exec(t.Context(), other, script); cmd != nil || err == nil {
				t.Errorf("created a command for %q", other)
			}
		}
	}
}
