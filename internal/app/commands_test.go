package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gust/internal/fleet"
	"gust/internal/report"
	"gust/internal/store"
	"gust/internal/traditional"
)

func TestWorkerList(t *testing.T) {
	c := fleet.Config{Workers: []string{"gust-1", "gust-2", "gust-3"}, Provider: "/bin/false {name} {script}"}
	report := workerList(c, map[string]bool{"gust-2": true, "gust-3": false, "unlisted": true})
	want := []workerStatus{{"gust-1", "closed", "false"}, {"gust-2", "in use", "false"}, {"gust-3", "open", "false"}}
	if !slices.Equal(report.Workers, want) {
		t.Fatalf("workers %+v, expected %+v", report.Workers, want)
	}
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	out, err := os.CreateTemp(t.TempDir(), "workers")
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = out
	defer func() { os.Stdout = stdout }()
	code, showErr := show(c, true)
	os.Stdout = stdout
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	if code != 0 || showErr != nil {
		t.Fatal(code, showErr)
	}
	data, err := os.ReadFile(out.Name())
	if err != nil {
		t.Fatal(err)
	}
	var listed workerReport
	wantClosed := []workerStatus{{"gust-1", "closed", "false"}, {"gust-2", "closed", "false"}, {"gust-3", "closed", "false"}}
	if json.Unmarshal(data, &listed) != nil || !slices.Equal(listed.Workers, wantClosed) {
		t.Fatalf("show JSON %s", data)
	}
}

func TestCacheCommand(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cache")
	t.Setenv("GUST_CACHE_DIR", dir)
	run := func(want int, args ...string) cacheReport {
		t.Helper()
		var out, diag bytes.Buffer
		p, err := parse(append(append([]string{"cache"}, args...), "--json"))
		got := 0
		if err == nil {
			got, err = cacheCommand(t.Context(), options{}, p, &out)
		}
		if err != nil {
			got = report.Fail(&diag, true, err)
		}
		if got != want {
			t.Fatalf("%q returned %d: %s", args, got, diag.String())
		}
		var r cacheReport
		if want != 2 && json.Unmarshal(out.Bytes(), &r) != nil {
			t.Fatalf("invalid JSON %q", out.String())
		}
		return r
	}
	if r := run(0); r.Path != dir || r.Bytes != 0 || r.Removed != nil || r.Damaged != nil || r.DryRun {
		t.Fatalf("%+v", r)
	}
	if r := run(0, "verify"); r.Damaged == nil || *r.Damaged != 0 || r.Removed != nil || r.DryRun {
		t.Errorf("verify on missing cache: %+v", r)
	}
	for _, action := range [][]string{{"clear"}, {"prune", "--max-size", "0"}} {
		for _, dry := range []bool{false, true} {
			args := action
			if dry {
				args = append(args, "--dry-run")
			}
			if r := run(0, args...); r.Removed == nil || *r.Removed != 0 || r.DryRun != dry || r.Damaged != nil {
				t.Errorf("%v on missing cache: %+v", args, r)
			}
		}
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("inspection created a cache")
	}
	s, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	f := store.File{Path: "out", Hash: store.Sum([]byte("output")), Size: 6}
	if err := s.Put(f, strings.NewReader("output")); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(store.Sum([]byte("key")), store.Result{Reply: []byte("r"), Files: []store.File{f}}); err != nil {
		t.Fatal(err)
	}
	usage := func() store.Usage {
		t.Helper()
		u, err := s.Usage()
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	stored := usage()
	if r := run(0, "stats"); r.Usage != stored || stored.Actions != 1 || stored.Blobs != 1 || stored.Bytes == 0 {
		t.Fatalf("stats %+v, store %+v", r, stored)
	}
	if r := run(0, "prune", "--max-size", "1G"); r.Usage != stored || r.Removed == nil || *r.Removed != 0 {
		t.Fatalf("prune under the limit: %+v", r)
	}
	if r := run(0, "clear", "--dry-run"); !r.DryRun || r.Removed == nil || *r.Removed != stored.Bytes || r.Usage != stored || usage() != stored {
		t.Fatalf("dry-run clear changed a populated cache: %+v", r)
	}
	if r := run(0, "clear"); r.DryRun || r.Removed == nil || *r.Removed == 0 || r.Actions != 0 || r.Blobs != 0 {
		t.Fatalf("clear left results: %+v", r)
	}
	if err := s.Put(f, strings.NewReader("output")); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(store.Sum([]byte("key")), store.Result{Reply: []byte("r"), Files: []store.File{f}}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.Blob(f.Hash), []byte("OUTPUT"), 0600); err != nil {
		t.Fatal(err)
	}
	if r := run(1, "verify"); *r.Damaged != 2 || r.Actions != 0 {
		t.Fatalf("%+v", r)
	}
	if r := run(0, "verify"); r.Damaged == nil || *r.Damaged != 0 {
		t.Fatalf("damage remains: %+v", r)
	}
	run(0, "clear")
	if r := run(0, "stats"); r.Actions != 0 || r.Blobs != 0 || r.Bytes != 0 {
		t.Fatalf("cache not empty after clear: %+v", r)
	}
	for _, args := range [][]string{{"prune"}, {"clear", "--max-size", "1"}, {"prune", "--max-size", "-1"}, {"prune", "--max-size", "9999999T"}, {"other"}, {"stats", "extra"}} {
		run(2, args...)
	}
}

func TestSizes(t *testing.T) {
	for text, want := range map[string]int64{"0": 0, "512": 512, "2K": 2048, "3m": 3 << 20, "10G": 10 << 30, "1T": 1 << 40} {
		if got, err := parseSize(text); err != nil || got != want {
			t.Errorf("%s = %d %v", text, got, err)
		}
	}
	for _, text := range []string{"", "G", "1.5G", "1GB", "-1", "4611686018427387905"} {
		if _, err := parseSize(text); err == nil {
			t.Errorf("accepted %q", text)
		}
	}
	if formatSize(0) != "0 B" || formatSize(1023) != "1023 B" || formatSize(1024) != "1.0 KiB" || formatSize(1536) != "1.5 KiB" || formatSize(1_048_575) != "1.0 MiB" || formatSize(1_048_576) != "1.0 MiB" || formatSize(1<<30) != "1.0 GiB" || formatSize(1<<40) != "1.0 TiB" {
		t.Error("unexpected formatting")
	}
}

func TestDoctor(t *testing.T) {
	t.Setenv("GUST_LINKER", "")
	bin := t.TempDir()
	put := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GUST_CACHE_DIR", t.TempDir())
	t.Setenv("GUST_CONFIG", filepath.Join(t.TempDir(), "workers.json"))
	for _, name := range []string{"GUST_ZIG", "GUST_WORKERS", "GUST_VIA", "GUST_SORTIE", "GUST_WORKER_BIN"} {
		t.Setenv(name, "")
	}
	run := func(want int) map[string]finding {
		t.Helper()
		var out, diag bytes.Buffer
		got, err := doctor(t.Context(), options{}, parsed{json: true}, "1.2.3", "abc", &out)
		if err != nil || got != want {
			t.Fatalf("status %d: %s%s", got, out.String(), diag.String())
		}
		var d diagnosis
		if err := json.Unmarshal(out.Bytes(), &d); err != nil || d.Healthy != (want == 0) {
			t.Fatal(out.String(), err)
		}
		found := map[string]finding{}
		for _, c := range d.Checks {
			found[c.Name] = c
			if c.Status == "problem" && c.Fix == "" {
				t.Errorf("no next step for %+v", c)
			}
		}
		return found
	}
	if got := run(0); got["zig"].Status != "info" || got["workers"].Status != "info" || got["ccache"].Status != "info" {
		t.Fatalf("missing optional tools: %+v", got)
	}
	put("zig", "echo 0.17.1")
	t.Setenv("GUST_LINKER", "invalid")
	if got := run(1); got["linker"].Status != "problem" {
		t.Fatalf("invalid linker: %+v", got)
	}
	t.Setenv("GUST_LINKER", "")
	put("ccache", "exit 9")
	if got := run(0); got["zig"].Status != "ok" || got["ccache"].Status != "ok" {
		t.Fatalf("%+v", got)
	}
	put("zig", "echo 0.99.0")
	if got := run(0); got["zig"].Status != "info" || !strings.Contains(got["zig"].Fix, "not cached") {
		t.Fatalf("%+v", got)
	}
	put("zig", "exit 1")
	if got := run(1); got["zig"].Status != "problem" {
		t.Fatalf("%+v", got)
	}
	put("zig", "echo 0.16.0")
	t.Setenv("GUST_WORKERS", "gust-1")
	if got := run(1); got["workers"].Status != "problem" || !strings.Contains(got["workers"].Detail, "sortie provider") {
		t.Fatalf("%+v", got)
	}
	// A diagnosis must never open a session. This stand-in records any use.
	put("sortie", "echo contacted > \""+bin+"/contacted\"")
	t.Setenv("GUST_WORKER_BIN", filepath.Join(bin, "zig"))
	if got := run(1); !strings.HasPrefix(got["workers"].Detail, "gust-1: ") {
		t.Fatalf("accepted an invalid worker executable: %+v", got)
	}
	t.Setenv("GUST_WORKERS", "-other-machine")
	run(1)
	if _, err := os.Stat(filepath.Join(bin, "contacted")); !os.IsNotExist(err) {
		t.Fatal("doctor contacted a worker")
	}
	t.Setenv("GUST_WORKERS", "off")
	blocked := filepath.Join(bin, "file")
	if err := os.WriteFile(blocked, nil, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GUST_CACHE_DIR", blocked)
	if got := run(1); got["cache"].Status != "problem" {
		t.Fatalf("%+v", got)
	}
}

// The table drives parsing, completion and the schema. Compare it with the
// parts that are written by hand.
func TestCommandTable(t *testing.T) {
	listed := strings.SplitN(help, "TOOLS", 2)[0]
	for _, m := range regexp.MustCompile(`(?m)^  gust (?:\[options\] )?((?:\./)?[a-z][a-z0-9+-]*)`).FindAllStringSubmatch(listed, -1) {
		if m[1] != "compiler" && m[1] != "shell" && !slices.Contains(top(all), m[1]) {
			t.Errorf("help lists %s, which is not a command", m[1])
		}
	}
	source, err := os.ReadFile("app.go")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, c := range commands {
		if seen[c.name] || strings.ContainsAny(c.about, `'":\`) || c.about == "" {
			t.Errorf("%s needs a unique name and a plain description", c.name)
		}
		seen[c.name] = true
		if c.name != "help" && !traditional.BuildFrontend(c.name) && !strings.Contains(string(source), `"`+c.first()+`"`) {
			t.Errorf("%s has no handler", c.name)
		}
		if !strings.Contains(help, c.first()) {
			t.Errorf("%s is missing from the help", c.name)
		}
		page := pages[c.first()]
		for _, o := range c.options {
			if page != "" && strings.HasPrefix(o.Name, "--") && !strings.Contains(page, o.Name) {
				t.Errorf("gust help %s does not mention %s", c.first(), o.Name)
			}
		}
		for _, name := range c.errors {
			if !slices.ContainsFunc(report.Kinds, func(k report.Kind) bool { return k.Name == name }) {
				t.Errorf("%s lists unknown error kind %s", c.name, name)
			}
		}
		if !c.tool && c.effects == "" {
			t.Errorf("%s does not say what it changes", c.name)
		}
	}
	for _, o := range globals {
		if !strings.Contains(string(source), `"`+o.Name) {
			t.Errorf("%s is not an option", o.Name)
		}
	}
}

func TestUpgradeDispatch(t *testing.T) {
	args := []string{"--check", "--from", t.TempDir(), "--version", "v1.2.3"}
	_, updateErr := own(t.Context(), options{}, append([]string{"update"}, args...), "dev", "test")
	_, upgradeErr := own(t.Context(), options{}, append([]string{"upgrade"}, args...), "dev", "test")
	if updateErr == nil || upgradeErr == nil || updateErr.Error() != upgradeErr.Error() {
		t.Fatalf("empty release directory returned update: %v, upgrade: %v", updateErr, upgradeErr)
	}
}

func TestParse(t *testing.T) {
	for _, tc := range []struct {
		line, name, args string
		json             bool
	}{
		{"workers", "workers list", "", false},
		{"workers --json", "workers list", "", true},
		{"workers set gust-1 gust-2 --json", "workers set", "gust-1 gust-2", true},
		{"cache", "cache stats", "", false},
		{"cache prune --max-size=1G --dry-run", "cache prune", "", false},
		{"cache prune --max-size 1G", "cache prune", "", false},
		{"schema cache prune", "schema", "cache prune", false},
		{"update --version v1.2.3 --from dir", "update", "", false},
		{"upgrade --check --version v1.2.3 --from dir --json", "upgrade", "", true},
	} {
		p, err := parse(strings.Fields(tc.line))
		if err != nil || p.name != tc.name || strings.Join(p.args, " ") != tc.args || p.json != tc.json {
			t.Errorf("%q = %q %q %t: %v", tc.line, p.name, p.args, p.json, err)
		}
	}
	for line, hint := range map[string]string{
		"wrokers":                   `Did you mean "workers"?`,
		"cahce":                     `Did you mean "cache"?`,
		"workers chekc":             `Did you mean "check"?`,
		"cache prune --max-sise 1G": `Did you mean "--max-size"?`,
		"docter":                    `Did you mean "doctor"?`,
		"deploy":                    "See gust --help",
		"xy":                        "See gust --help",
		"cache launch":              "Choose stats, verify, prune, clear",
		"completion":                "Choose bash, zsh, fish",
		"cache prune":               "See gust help cache",
		"cache prune --max-size":    "See gust help cache",
		"cache stats extra":         "See gust help cache",
		"doctor --json --json":      "See gust help doctor",
		"doctor --json=yes":         "See gust help doctor",
		"workers set":               "See gust help workers",
		"workers clear gust-1":      "See gust help workers",
		"version --jsn":             `Did you mean "--json"?`,
	} {
		_, err := parse(strings.Fields(line))
		var known *report.Error
		if !errors.As(err, &known) || known.Kind != "usage" || known.Hint != hint {
			t.Errorf("%q gave %v, expected hint %q", line, err, hint)
		}
	}
}

func TestErrorsAreOneLineOfJSON(t *testing.T) {
	for _, k := range report.Kinds {
		var out bytes.Buffer
		if code := report.Fail(&out, true, report.New(k.Name, "try again", "first\nsecond\x1b[31m")); code != k.ExitCode {
			t.Errorf("%s exits with %d", k.Name, code)
		}
		var got struct {
			Error struct {
				Kind, Message, Hint string
				Retryable           bool
				ExitCode            int `json:"exit_code"`
			}
		}
		line := out.String()
		if strings.Count(line, "\n") != 1 || strings.Contains(line, "\x1b") || json.Unmarshal(out.Bytes(), &got) != nil ||
			got.Error.Kind != k.Name || got.Error.Message != "first\nsecond\x1b[31m" || got.Error.Retryable != k.Retryable || got.Error.ExitCode != k.ExitCode || got.Error.Hint != "try again" {
			t.Errorf("%q", line)
		}
	}
	var out bytes.Buffer
	if report.Fail(&out, false, os.ErrPermission) != 1 || out.String() != "gust: permission denied\n" {
		t.Errorf("%q", out.String())
	}
	if !wantsJSON([]string{"cahce", "--json"}) || wantsJSON([]string{"cache", "--", "--json"}) {
		t.Error("misread the request for JSON")
	}
}

func TestSchema(t *testing.T) {
	show := func(args ...string) (schemaDocument, error) {
		t.Helper()
		var out bytes.Buffer
		var d schemaDocument
		if err := schema(parsed{args: args}, "1.2.3", &out); err != nil {
			return d, err
		}
		return d, json.Unmarshal(out.Bytes(), &d)
	}
	d, err := show()
	if err != nil || d.SchemaVersion != schemaVersion || d.Name != "gust" || d.Version != "1.2.3" || len(d.Commands) != len(commands) {
		t.Fatal(d.SchemaVersion, d.Name, d.Version, len(d.Commands), err)
	}
	for i, c := range commands {
		if d.Commands[i].Name != c.name {
			t.Fatalf("command %d: %q, want %q", i, d.Commands[i].Name, c.name)
		}
	}
	for _, c := range d.Commands {
		if c.OutputKind == "data" && c.Name != "schema" && len(c.Fields) == 0 {
			t.Errorf("%s does not describe its result", c.Name)
		}
	}
	cache, err := show("cache")
	if err != nil || len(cache.Commands) != 4 {
		t.Fatal(cache.Commands, err)
	}
	for i, name := range []string{"cache stats", "cache verify", "cache prune", "cache clear"} {
		if cache.Commands[i].Name != name {
			t.Fatalf("cache command %d: %q, want %q", i, cache.Commands[i].Name, name)
		}
	}
	prune, err := show("cache", "prune")
	if err != nil || len(prune.Commands) != 1 || prune.Commands[0].Name != "cache prune" {
		t.Fatal(prune.Commands, err)
	}
	wantArgs := []string{"--max-size", "--worker", "--dry-run", "--json"}
	if len(prune.Commands[0].Args) != len(wantArgs) {
		t.Fatal(prune.Commands[0].Args)
	}
	for i, name := range wantArgs {
		if prune.Commands[0].Args[i].Name != name {
			t.Fatalf("prune arg %d: %q, want %q", i, prune.Commands[0].Args[i].Name, name)
		}
	}
	if _, err := show("cache", "prnue"); err == nil {
		t.Fatal("accepted an unknown command")
	}

	// Compare the described fields with a real result.
	var out bytes.Buffer
	p, err := parse([]string{"version", "--json"})
	if err != nil || showVersion(p, "1.2.3", "abc", &out) != nil {
		t.Fatal(err)
	}
	var real map[string]any
	if err := json.Unmarshal(out.Bytes(), &real); err != nil {
		t.Fatal(err)
	}
	for _, f := range describe(reflect.TypeFor[versionReport]()) {
		if _, ok := real[f.Name]; !ok && !f.Optional {
			t.Errorf("version does not print %s", f.Name)
		}
		delete(real, f.Name)
	}
	if len(real) != 0 {
		t.Errorf("undescribed fields %v", real)
	}
}

func TestCompletion(t *testing.T) {
	script := func(shell string) string {
		t.Helper()
		var out bytes.Buffer
		completion(shell, &out)
		path := filepath.Join(t.TempDir(), "gust."+shell)
		if err := os.WriteFile(path, out.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	for _, shell := range []string{"bash", "zsh", "fish"} {
		path := script(shell)
		exe, err := exec.LookPath(shell)
		if err != nil {
			t.Logf("%s is not installed, syntax not checked", shell)
			continue
		}
		if out, err := exec.Command(exe, "-n", path).CombinedOutput(); err != nil {
			t.Errorf("%s: %s", shell, out)
		}
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not installed")
	}
	for _, tc := range []struct{ line, want string }{
		{"gust wor", "workers"},
		{"gust --loc", "--local"},
		{"gust --trace zi", "zig"},
		{"gust cache pr", "prune"},
		{"gust --local workers ch", "check"},
		{"gust cache --dr", "--dry-run"},
		{"gust cache --wo", "--worker"},
		{"gust sch", "schema"},
		{"gust completion f", "fish"},
	} {
		words := strings.Fields(tc.line)
		cmd := exec.Command(bash, "--norc", "-c", `source "$1"; shift; COMP_WORDS=("$@"); COMP_CWORD=$(( $# - 1 )); _gust; echo "${COMPREPLY[*]}"`, "test", script("bash"))
		cmd.Args = append(cmd.Args, words...)
		out, err := cmd.CombinedOutput()
		if err != nil || strings.TrimSpace(string(out)) != tc.want {
			t.Errorf("%q completed to %q: %v", tc.line, out, err)
		}
	}
	if fish, err := exec.LookPath("fish"); err == nil {
		out, err := exec.Command(fish, "--no-config", "-c", `source $argv[1]; complete -C "gust cache pr"; complete -C "gust work"`, script("fish")).CombinedOutput()
		if err != nil || !strings.Contains(string(out), "prune") || !strings.Contains(string(out), "workers") {
			t.Errorf("fish: %q %v", out, err)
		}
	}
}
