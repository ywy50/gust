package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func pages(t *testing.T) (string, options) {
	t.Helper()
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	var o options
	if err := load(repo, &o); err != nil {
		t.Fatal(err)
	}
	return repo, o
}

func swap(t *testing.T, text, from, to string) string {
	t.Helper()
	if !strings.Contains(text, from) {
		t.Fatalf("the page no longer contains %q", from)
	}
	return strings.Replace(text, from, to, 1)
}

func TestCommands(t *testing.T) {
	got := commands("# A\nRun `gust a` or `gust b`.\n```sh\none\ntwo\n```\n```mermaid\nno\n```\n## B\n`gust a`\n```bash\nthree\n```\n```sh\nfour\n```\n")
	want := []command{{"gust a", "gust a", false}, {"gust b", "gust b", false}, {"A/1", "one\ntwo", true}, {"B/1", "three", true}, {"B/2", "four", true}}
	if !slices.Equal(got, want) {
		t.Fatalf("%+v", got)
	}
}

func TestSchemaCheck(t *testing.T) {
	s, err := parseSchema([]byte(`{"global_args":[{"name":"--trace"}],"commands":[{"name":"zig","output_kind":"opaque"},
		{"name":"cache stats","output_kind":"data","args":[{"name":"--json"}]},{"name":"doctor","output_kind":"data"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"gust zig build --anything", "gust --trace=json zig build", "gust cache", "gust cache --json", "gust cache stats --json",
		"A='x y' gust doctor", "gust --trace …", "rm -rf out\ngust doctor"} {
		if err := s.check(text); err != nil {
			t.Errorf("%s: %v", text, err)
		}
	}
	for _, text := range []string{"gust zgi build", "gust --trcae zig build", "gust cache stat", "gust cache stats --jsn", "gust doctor\ngust dcotor", "B=1 gust dcotor"} {
		if s.check(text) == nil {
			t.Errorf("accepted %s", text)
		}
	}
}

// The real curl and the real installer run against the release double. A
// script takes the place of the program.
func TestBrokenInstallCommand(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("the walkthrough needs Linux x86-64")
	}
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("needs curl")
	}
	repo, o := pages(t)
	assets := t.TempDir()
	program := []byte("#!/bin/sh\necho 'gust 1.2.3 (0123456789ab)'\n")
	if err := os.WriteFile(filepath.Join(assets, "gust_1.2.3_linux_amd64"), program, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(assets, "checksums.txt"), fmt.Appendf(nil, "%x  gust_1.2.3_linux_amd64\n", sha256.Sum256(program)), 0600); err != nil {
		t.Fatal(err)
	}
	o.assets, o.zig = assets, "true"
	// The unbroken page gets past the installation and stops at the stand-in,
	// which has no command table.
	if err := run(t.Context(), repo, o); err == nil || !strings.Contains(err.Error(), "invalid character") {
		t.Fatalf("unexpected result for the unchanged README: %v", err)
	}
	page := o.readme
	for from, to := range map[string]string{
		"main/scripts/release-install.sh": "main/scripts/install-release.sh",
		"raw.githubusercontent.com":       "raw.example.invalid",
		".local/bin:$PATH":                ".local/bni:$PATH",
	} {
		o.readme = swap(t, page, from, to)
		err := run(t.Context(), repo, o)
		if err == nil || !strings.Contains(err.Error(), "Quick start/1: exit status") {
			t.Errorf("%s: %v", to, err)
		}
	}
}

// Needs a release directory and Zig 0.17.1. make walkthrough supplies both.
func TestBrokenPages(t *testing.T) {
	assets := os.Getenv("GUST_TEST_RELEASE")
	if assets == "" {
		t.Skip("set GUST_TEST_RELEASE, or run make walkthrough")
	}
	for _, tc := range []struct{ name, from, to, want string }{
		{"build", "\ngust zig build\n", "\ngust zig biuld\n", "Quick start/2"},
		{"cache", "\ngust --trace zig build\n", "\ngust --no-cache zig build\n", "Quick start/3"},
		{"unknown command", "`gust doctor`", "`gust dcotor`", "dcotor"},
		{"unlisted tool", "`gust ninja`", "`gust nnija`", "nnija"},
		{"lost command", "\ngust uninstall --yes\n```", "\n```", "Update or uninstall/3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, o := pages(t)
			o.assets, o.zig = assets, "zig"
			o.readme = swap(t, o.readme, tc.from, tc.to)
			if err := run(t.Context(), repo, o); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("expected a failure at %s, got %v", tc.want, err)
			}
		})
	}
}

func TestCLISpecGapsAreExplained(t *testing.T) {
	data, err := os.ReadFile("../../docs/research/cli-standards.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, gap := range gaps {
		if !strings.Contains(string(data), "\n| "+gap+" |") {
			t.Errorf("docs/research/cli-standards.md does not explain %q", gap)
		}
	}
}

// The job after publishing may read the repository and nothing else.
func TestPublishedWalkthroughCannotWrite(t *testing.T) {
	data, err := os.ReadFile("../../.github/workflows/release.yml")
	if err != nil {
		t.Fatal(err)
	}
	before, job, ok := strings.Cut(string(data), "\n  walkthrough:\n    needs: publish\n")
	if !ok || strings.Contains(job, "permissions:") || strings.Contains(job, "secrets.") || !strings.Contains(job, "--published") ||
		!strings.Contains(before, "\npermissions:\n  contents: read\n\n") || strings.Count(before, ": write") != 1 {
		t.Fatal("the published walkthrough must run after publish with read access only")
	}
}
