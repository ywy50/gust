package upgrade

import (
	"bytes"
	"debug/buildinfo"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gust/internal/report"
	"gust/internal/store"
)

func TestVersionOrder(t *testing.T) {
	for _, tag := range []string{"", "1.0.0", "v01.1.1", "v1.0", "v1.0.0.0", "v1.+1.2", "v2.0.0-rc1", "v1.2.3/extra", "v1.0.18446744073709551616"} {
		if _, ok := version(tag); ok {
			t.Errorf("unexpected stable version %q", tag)
		}
	}
	for _, test := range []struct{ current, target, want string }{
		{"0.9.12", "v0.10.1", "available"}, {"v1.2.3", "v1.2.3", "current"}, {"v2.0.0", "v1.99.99", "ahead"}, {"dev", "v1.2.3", "development"},
	} {
		if got := decision(test.current, test.target, false); got != test.want {
			t.Errorf("%s to %s = %s", test.current, test.target, got)
		}
		if got := decision(test.current, test.target, true); got != "development" {
			t.Errorf("unexpected status for modified build: %s", got)
		}
	}
}

func TestGuardedArguments(t *testing.T) {
	dir := fakeGitHub(t, testTag, []byte("payload"), testCommit)
	for _, args := range [][]string{{"--from", "dir"}, {"--from=", "--version", testTag}, {"--version", "../other"}, {"--version="}, {"--version", testTag, "--version", testTag}, {"extra"}, {"--bogus"}} {
		if code := invoke(t, args, "0.1.0", nil, &bytes.Buffer{}, &bytes.Buffer{}); code != 2 {
			t.Errorf("accepted %q", args)
		}
	}
	for _, name := range []string{"--check", "--version", "--from", "--json"} {
		if !strings.Contains(Help, name) {
			t.Fatal("missing help for", name)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "calls")); !os.IsNotExist(err) {
		t.Fatal("unexpected GitHub request")
	}
	var out, diag bytes.Buffer
	if code := invoke(t, []string{"--json", "--version", "bad"}, "dev", nil, &out, &diag); code != 2 || out.Len() != 0 || kind(t, diag.Bytes()) != "usage" {
		t.Fatal("expected a structured usage error", diag.String())
	}
}

// invoke reports an error the way the command line does.
func invoke(t *testing.T, args []string, current string, locate func() (target, error), out, diag *bytes.Buffer) int {
	t.Helper()
	if err := command(t.Context(), args, current, "revision", false, locate, out); err != nil {
		return report.Fail(diag, slices.Contains(args, "--json"), err)
	}
	return 0
}

func kind(t *testing.T, line []byte) string {
	t.Helper()
	var envelope struct{ Error report.Kind }
	if err := json.Unmarshal(line, &envelope); err != nil {
		t.Fatalf("%q: %v", line, err)
	}
	return envelope.Error.Name
}

func TestUpdateSelection(t *testing.T) {
	for _, tc := range []struct {
		current, pin      string
		modified, install bool
	}{
		{"0.9.0", "", false, true},
		{"1.0.0", "", false, false},
		{"1.0.0", testTag, false, true},
		{"0.10.1", testTag, false, false},
		{"dev", testTag, false, true},
		{"0.9.0", "", true, false},
		{"0.9.0", testTag, true, true},
	} {
		t.Run(tc.current+"-"+tc.pin, func(t *testing.T) {
			fakeGitHub(t, testTag, []byte("unused"), testCommit)
			started := errors.New("reached installer")
			r := Result{Current: tc.current}
			err := r.update(t.Context(), options{tag: tc.pin}, tc.modified, func() (target, error) { return target{}, started })
			if errors.Is(err, started) != tc.install || r.Changed {
				t.Fatalf("unexpected installation choice for %+v: %v", tc, err)
			}
		})
	}
}

func TestCheckAndNoOp(t *testing.T) {
	for _, tc := range []struct {
		current, status string
		args            []string
		code            int
	}{
		{"0.9.0", "available", []string{"--check"}, 0},
		{"0.10.1", "current", nil, 0},
		{"1.0.0", "ahead", nil, 0},
		{"dev", "development", []string{"--check"}, 0},
		{"dev", "error", nil, 2},
	} {
		t.Run(tc.status, func(t *testing.T) {
			dir := fakeGitHub(t, testTag, []byte("unused payload"), testCommit)
			var out, diag bytes.Buffer
			forbidden := func() (target, error) { t.Fatal("no-op tried to replace executable"); return target{}, nil }
			got := invoke(t, append(tc.args, "--json"), tc.current, forbidden, &out, &diag)
			var r Result
			if tc.status == "error" {
				if got != tc.code || out.Len() != 0 || kind(t, diag.Bytes()) != "usage" || !strings.Contains(diag.String(), testTag) {
					t.Fatalf("unexpected error %d %s %s", got, out.String(), diag.String())
				}
			} else if got != tc.code || diag.Len() != 0 || json.Unmarshal(out.Bytes(), &r) != nil || r.Status != tc.status || r.Changed || r.Target != testTag || r.Current != tc.current {
				t.Fatalf("unexpected result %d %s %s", got, out.String(), diag.String())
			}
			if calls, err := os.ReadFile(filepath.Join(dir, "calls")); err != nil || string(calls) != "/repositories/1518197283/releases/latest\n" {
				t.Fatalf("expected only metadata, got %q", calls)
			}
		})
	}
}

// Nobody should mistake an untouched build for a finished update.
func TestNothingUpdatedText(t *testing.T) {
	const replace = "development build (revision). To replace it with " + testTag + ", run:\n"
	for _, tc := range []struct {
		current, out, diag string
		args               []string
		code               int
	}{
		{"dev", "", "gust: Not updated: this is a " + replace + "      gust update --version " + testTag + "\n", nil, 2},
		{"dev", "This is a " + replace + "gust update --version " + testTag + "\n", "", []string{"--check"}, 0},
		{"1.0.0", "Nothing to update. Gust v1.0.0 is newer than " + testTag + ".\n", "", nil, 0},
		{"1.0.0", "Nothing to update. Gust v1.0.0 is newer than " + testTag + ".\n", "", []string{"--check"}, 0},
	} {
		fakeGitHub(t, testTag, []byte("unused payload"), testCommit)
		var out, diag bytes.Buffer
		code := invoke(t, tc.args, tc.current, nil, &out, &diag)
		if code != tc.code || out.String() != tc.out || diag.String() != tc.diag {
			t.Errorf("%s %q: %d %q %q", tc.current, tc.args, code, out.String(), diag.String())
		}
	}
}

func TestRejectedLocalPackage(t *testing.T) {
	gh := fakeGitHub(t, testTag, []byte("unused"), testCommit)
	dst := installed(t)
	locate := func() (target, error) { return dst, nil }
	for _, problem := range []string{"missing", "checksum", "linked binary", "linked manifest", "bad payload", "empty"} {
		t.Run(problem, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "local package")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			name := filename(testTag)
			data := []byte("not a release")
			if problem == "empty" {
				data = nil
			}
			binary, manifest := filepath.Join(dir, name), filepath.Join(dir, "checksums.txt")
			put(t, binary, data, 0600)
			if problem != "missing" {
				sum := store.Sum(data)
				if problem == "checksum" {
					sum = store.Sum([]byte("other"))
				}
				put(t, manifest, []byte(sum+"  "+name+"\n"), 0600)
			}
			if strings.HasPrefix(problem, "linked") {
				path := binary
				if problem == "linked manifest" {
					path = manifest
				}
				if err := os.Rename(path, path+".orig"); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(path+".orig", path); err != nil {
					t.Fatal(err)
				}
			}
			args := []string{"--from", dir, "--version", testTag}
			var out, diag bytes.Buffer
			if code := invoke(t, args, "dev", locate, &out, &diag); code != 1 || out.Len() != 0 || diag.Len() == 0 {
				t.Fatalf("%d %s %s", code, out.String(), diag.String())
			}
			if strings.HasPrefix(problem, "linked") && !strings.Contains(diag.String(), "regular file") {
				t.Fatalf("followed symlink: %s", diag.String())
			}
			checkFile(t, dst, "working binary")
		})
	}
	if _, err := os.Stat(filepath.Join(gh, "calls")); !os.IsNotExist(err) {
		t.Fatal("local package tried to read GitHub")
	}
}

// An opt-in release test runs only the disposable copy of this test binary.
// The candidate is inspected as data and is never executed.
func TestPackagedUpdate(t *testing.T) {
	if path := os.Getenv("UPGRADE_TEST_COPY"); path != "" {
		actual, err := os.Executable()
		if err != nil || actual != path {
			t.Fatal("refusing to replace anything except the disposable copy")
		}
		index := slices.Index(os.Args, "--")
		if index < 0 {
			t.Fatal("missing update arguments")
		}
		if err := Run(t.Context(), os.Args[index+1:], "dev", "test"); err != nil {
			os.Exit(report.Fail(os.Stderr, true, err))
		}
		os.Exit(0)
	}
	stage, tag := os.Getenv("GUST_TEST_UPDATE_FROM"), os.Getenv("GUST_TEST_UPDATE_TAG")
	if stage == "" && tag == "" {
		t.Skip("set GUST_TEST_UPDATE_FROM and GUST_TEST_UPDATE_TAG to exercise an actual release package")
	}
	if _, ok := version(tag); !ok || stage == "" {
		t.Fatal("expected a package directory and stable tag")
	}
	name := filename(tag)
	payload, err := os.ReadFile(filepath.Join(stage, name))
	if err != nil {
		t.Fatal(err)
	}
	info, err := buildinfo.Read(bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	var commit string
	for _, kv := range info.Settings {
		if kv.Key == "vcs.revision" {
			commit = kv.Value
		}
	}
	mock := fakeGitHub(t, tag, payload, commit)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		flags   []string
		changed bool
	}{
		{"check", []string{"--from", stage, "--check"}, false},
		{"local", []string{"--from", stage}, true},
		{"online-mock", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			copyPath := filepath.Join(dir, "gust trial "+tc.name)
			put(t, copyPath, original, 0700)
			args := []string{"-test.run=^TestPackagedUpdate$", "--", "--json", "--version", tag}
			cmd := exec.CommandContext(t.Context(), copyPath, append(args, tc.flags...)...)
			cmd.Env = append(os.Environ(), "UPGRADE_TEST_COPY="+copyPath, "GORACE=atexit_sleep_ms=0")
			var r Result
			out, err := cmd.CombinedOutput()
			if err != nil || json.Unmarshal(out, &r) != nil || r.Changed != tc.changed || r.Asset != name {
				t.Fatalf("result %q: %v", out, err)
			}
			want := original
			if tc.changed {
				want = payload
			}
			if got, err := os.ReadFile(copyPath); err != nil || !bytes.Equal(got, want) {
				t.Fatal("unexpected installed bytes", err)
			}
			if tc.name != "online-mock" {
				if _, err := os.Stat(filepath.Join(mock, "calls")); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("local install invoked gh")
				}
			}
		})
	}
}
