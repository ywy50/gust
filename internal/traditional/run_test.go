package traditional

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gust/internal/shim"
)

func TestTerminalInput(t *testing.T) {
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	prev := os.Stdin
	os.Stdin = f
	defer func() { os.Stdin = prev }()
	if terminalInput() || IsTerminal(f) {
		t.Fatal("the null device is not a terminal")
	}
}

// Exercise the exported entry point in its own process so tests can set a
// deliberately tiny PATH, observe all three streams, and assert the exit code.
func TestRunHelper(t *testing.T) {
	if os.Getenv("GUST_HELPER") != "traditional" {
		return
	}
	i := slices.Index(os.Args, "--")
	if i < 0 || i+1 >= len(os.Args) {
		t.Fatal("missing helper arguments")
	}
	os.Exit(Run(t.Context(), os.Args[i+1], os.Args[i+2:], Options{
		Trace: os.Getenv("TRACE") == "1", Local: os.Getenv("LOCAL") == "1", NoCache: os.Getenv("BYPASS") == "1",
		CosmoWrapper: os.Getenv("COSMO_WRAPPER"),
		CPPLauncher:  os.Getenv("TEST_CPP_LAUNCHER"),
		FilCLauncher: os.Getenv("TEST_FILC_LAUNCHER"),
	}))
}

type fixture struct {
	t             *testing.T
	dir, bin, tmp string
	env           []string
}

func setup(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	f := &fixture{t: t, dir: dir, bin: filepath.Join(dir, "tools 'one' [x]"), tmp: filepath.Join(dir, "temp dir")}
	for _, path := range []string{f.bin, f.tmp} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	f.env = []string{"PATH=" + f.bin, "HOME=" + dir, "TMPDIR=" + f.tmp, "CARGO_HOME=" + dir + "/cargo-home", "GUST_CACHE_DIR=" + filepath.Join(dir, "cache"), "GUST_HELPER=traditional", "GORACE=atexit_sleep_ms=0"}
	// Instrumented copies of this test executable need the test driver's
	// counter directory. Otherwise the Go runtime adds a warning to stderr.
	if testing.CoverMode() != "" {
		f.env = append(f.env, "GOCOVERDIR="+os.Getenv("GOCOVERDIR"))
	}
	return f
}
func (f *fixture) script(name, body string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.bin, name), []byte("#!/bin/sh\nset -eu\n"+body+"\n"), 0700); err != nil {
		f.t.Fatal(err)
	}
}
func (f *fixture) toolchain(tools ...string) {
	for _, name := range tools {
		switch name {
		case "ccache":
			f.script(name, `printf 'ccache[%s] ' "${CCACHE_PREFIX-unset}"
if [ -n "${CCACHE_PREFIX-}" ]; then exec "$CCACHE_PREFIX" "$@"; fi
exec "$@"`)
		case "sccache", "distcc", "configured":
			f.script(name, "printf '"+name+" '\nexec \"$@\"")
		default:
			f.script(name, `printf '%s' "${0##*/}"
for arg do printf ' <%s>' "$arg"; done
printf '\n'`)
		}
	}
}
func (f *fixture) run(code int, args ...string) (string, string) {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(f.t.Context(), 10*time.Second)
	defer cancel()
	path, err := os.Executable()
	if err != nil {
		f.t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, path, append([]string{"-test.run=^TestRunHelper$", "--"}, args...)...)
	cmd.Env = f.env
	cmd.Dir = f.dir
	cmd.Stdin = strings.NewReader("input from parent\n")
	var out, diag bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &diag
	if err := cmd.Run(); ctx.Err() != nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != code {
		f.t.Fatalf("%q expected exit %d, got %v\nstdout=%q\nstderr=%q", args, code, err, out.String(), diag.String())
	}
	leftover, err := os.ReadDir(f.tmp)
	if err != nil || len(leftover) != 0 {
		f.t.Fatalf("temporary files left behind: %v %v", leftover, err)
	}
	return out.String(), diag.String()
}

func TestCompilerSelection(t *testing.T) {
	all := []string{"ccache", "distcc", "sccache"}
	hosts := []string{"DISTCC_HOSTS=localhost"}
	for _, tc := range []struct {
		name       string
		tools, env []string
		prefix     string
	}{
		{"no-tools", nil, nil, ""},
		{"no-hosts", []string{"distcc"}, nil, ""},
		{"explicit-hosts", []string{"distcc"}, hosts, "distcc "},
		{"ccache-first", all, nil, "ccache[unset] "},
		{"distcc-prefix", all, hosts, "ccache[distcc] distcc "},
		{"sccache-last", []string{"sccache", "distcc"}, nil, "sccache "},
		{"explicit-prefix", all, append(hosts, "CCACHE_PREFIX=configured"), "ccache[configured] configured "},
		{"empty-prefix", all, append(hosts, "CCACHE_PREFIX="), "ccache[] "},
		{"disabled", all, []string{"CCACHE_DISABLE=1"}, ""},
		{"local", all, append(hosts, "LOCAL=1", "CCACHE_PREFIX=configured"), "ccache[] "},
		{"no-local-sccache", []string{"sccache", "distcc"}, append(hosts, "LOCAL=1"), ""},
		{"bypass", all, append(hosts, "BYPASS=1"), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			f.toolchain("cc", "configured")
			f.toolchain(tc.tools...)
			f.env = append(f.env, tc.env...)
			out, diag := f.run(0, "cc", "-c", "a b.c", "", "$a", "'", "-o", "a b.o")
			want := tc.prefix + "cc <-c> <a b.c> <> <$a> <'> <-o> <a b.o>\n"
			if out != want || diag != "" {
				t.Fatalf("want %q, got %q, stderr %q", want, out, diag)
			}
		})
	}
}

func TestMakeCrossAlias(t *testing.T) {
	f := setup(t)
	f.toolchain("aarch64-linux-gnu-gcc", "aarch64-linux-gnu-g++", "mipsel-linux-gnu-gcc", "mipsel-linux-gnu-g++", "ccache")
	f.script("worker", `printf 'worker '; exec "$@"`)
	f.script("make", `aarch64-linux-gnu-gcc -c "unit name.c" -Wa,-march=armv8.5-a
aarch64-linux-gnu-g++ -c test.cc
mipsel-linux-gnu-gcc -c test.c
mipsel-linux-gnu-g++ -c test.cc`)
	want := "aarch64-linux-gnu-gcc <-c> <unit name.c> <-Wa,-march=armv8.5-a>\naarch64-linux-gnu-g++ <-c> <test.cc>\n" +
		"mipsel-linux-gnu-gcc <-c> <test.c>\nmipsel-linux-gnu-g++ <-c> <test.cc>\n"
	if out, diag := f.run(0, "make"); out != want || diag != "" {
		t.Fatal(out, diag)
	}
	f.env = append(f.env, "TEST_CPP_LAUNCHER="+filepath.Join(f.bin, "worker"))
	routed := "worker " + strings.ReplaceAll(strings.TrimSuffix(want, "\n"), "\n", "\nworker ") + "\n"
	if out, diag := f.run(0, "make"); out != routed || diag != "" {
		t.Fatal(out, diag)
	}
}

func TestMakeTransparent(t *testing.T) {
	f := setup(t)
	f.toolchain(append(slices.Clone(compilers), launchers...)...)
	f.env = append(f.env, "DISTCC_HOSTS=localhost", "CC=clang", "CXX=g++", "TRACE=1", "MAKEFLAGS=-j4 --jobserver-auth=3,4")
	f.script("make", `
printf 'make %s %s [%s]' "$CC" "$CXX" "$MAKEFLAGS"
for arg do printf ' <%s>' "$arg"; done
printf '\n'
"$CC" -c "file name.c"
"$CXX" -c compiler.cpp
ccache cc -c explicit.c
sccache gcc -c explicit-gcc.c
distcc clang++ -c explicit.cpp
c++ -c hardcoded.cpp
printf 'stdin: '
read -r message
printf '%s\n' "$message"
echo 'diagnostic' >&2
exit 23`)
	out, diag := f.run(23, "make", "-j2", "CC=clang", "CFLAGS=-O2 -g", "all")
	want := `make clang g++ [-j4 --jobserver-auth=3,4] <-j2> <CC=clang> <CFLAGS=-O2 -g> <all>
ccache[distcc] distcc clang <-c> <file name.c>
ccache[distcc] distcc g++ <-c> <compiler.cpp>
ccache[unset] cc <-c> <explicit.c>
sccache gcc <-c> <explicit-gcc.c>
distcc clang++ <-c> <explicit.cpp>
ccache[distcc] distcc c++ <-c> <hardcoded.cpp>
stdin: input from parent
`
	if out != want || strings.Count(diag, "ccache + distcc") != 3 || !strings.HasSuffix(diag, "diagnostic\n") {
		t.Fatalf("want %q, got %q, stderr %q", want, out, diag)
	}
}

func TestMakePreservesPath(t *testing.T) {
	f := setup(t)
	f.script("ccache", `exec "$@"`)
	f.script("cc", `printf "%s\n" "$PATH"`)
	f.script("make", `cc
PATH="/before:$PATH:/after" cc`)
	out, _ := f.run(0, "make")
	if out != f.bin+"\n/before:"+f.bin+":/after\n" {
		t.Errorf("compiler saw a stale shim path: %q", out)
	}
}

func TestExistingLauncherAliases(t *testing.T) {
	f := setup(t)
	f.script("ccache", `printf '%s\n' "${0##*/}"`)
	f.script("make", "cc")
	if err := os.Symlink("ccache", filepath.Join(f.bin, "cc")); err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"cc", "make"} {
		out, _ := f.run(0, tool)
		if out != "cc\n" {
			t.Errorf("%s double-wrapped: %q", tool, out)
		}
	}
}

func TestCargoOverrides(t *testing.T) {
	for _, tc := range []struct {
		name            string
		env, args       []string
		config, content string
		want            string
	}{
		{"sccache", nil, []string{"build", "--offline"}, "", "", "auto"},
		{"argument", nil, []string{"run", "--", "--config"}, "", "", "auto"},
		{"empty-wrapper", []string{"RUSTC_WRAPPER="}, nil, "", "", ""},
		{"user", []string{"RUSTC_WRAPPER=/explicit wrapper"}, nil, "", "", "/explicit wrapper"},
		{"workspace", []string{"RUSTC_WORKSPACE_WRAPPER=custom"}, nil, "", "", "unset"},
		{"environment", []string{"CARGO_BUILD_RUSTC_WRAPPER=custom"}, nil, "", "", "unset"},
		{"command-line", nil, []string{"--config", "build.rustc-wrapper=\"tool\"", "build"}, "", "", "unset"},
		{"project-config", nil, nil, ".cargo/config.toml", "[build]\nrustc-wrapper = \"tool\"\n", "unset"},
		{"cargo-home", nil, nil, "cargo-home/config", "[build]\nrustc-workspace-wrapper = \"tool\"\n", "unset"},
		{"config-include", nil, nil, "cargo-home/config.toml", "include = [\"tools.toml\"]\n", "unset"},
		{"ordinary-config", nil, nil, ".cargo/config.toml", "[build]\njobs = 2\n", "auto"},
		{"local", []string{"LOCAL=1"}, nil, "", "", "unset"},
		{"bypass", []string{"BYPASS=1"}, nil, "", "", "unset"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			f.toolchain("sccache")
			f.script("cargo", `printf '[%s]' "${RUSTC_WRAPPER-unset}"
for arg do printf ' <%s>' "$arg"; done`)
			f.env = append(f.env, tc.env...)
			if tc.config != "" {
				path := filepath.Join(f.dir, tc.config)
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(tc.content), 0600); err != nil {
					t.Fatal(err)
				}
			}
			out, diag := f.run(0, append([]string{"cargo"}, tc.args...)...)
			want := tc.want
			if want == "auto" {
				want = filepath.Join(f.bin, "sccache")
				if shim.Available() {
					root := filepath.Join(f.dir, "cache")
					payload, err := shim.Install(root)
					if err != nil {
						t.Fatal(err)
					}
					want = filepath.Join(filepath.Dir(payload), "gust-rustc")
					if got, err := filepath.EvalSymlinks(want); err != nil || got != payload {
						t.Fatalf("Cargo launcher does not share the native payload: %v", err)
					}
				}
			}
			want = "[" + want + "]"
			for _, arg := range tc.args {
				want += fmt.Sprintf(" <%s>", arg)
			}
			if out != want || diag != "" {
				t.Fatalf("want %q, got %q, stderr %q", want, out, diag)
			}
		})
	}
}

func TestRunStatus(t *testing.T) {
	f := setup(t)
	f.run(127, "make")
	f.run(2, "not-a-tool")
	f.script("cargo", "kill -TERM $$")
	f.run(143, "cargo", "test")
	f.script("clang", "exit 53")
	f.toolchain("ccache")
	f.run(53, "clang")
}

func TestCargoIncremental(t *testing.T) {
	for _, tc := range []struct {
		name       string
		env, args  []string
		file, text string
		want       string
	}{
		{"default", nil, nil, "", "", "0"},
		{"env", []string{"CARGO_INCREMENTAL=1"}, nil, "", "", "1"},
		{"named-profile", []string{"CARGO_PROFILE_DEV_INCREMENTAL=true"}, nil, "", "", "unset"},
		{"cargo-home", nil, nil, "cargo-home/config", "[build]\nincremental = true\n", "unset"},
		{"project", nil, nil, "Cargo.toml", "[profile.dev]\nincremental=true\n", "unset"},
		{"workspace", nil, []string{"build", "--manifest-path", "sub/child/Cargo.toml"}, "sub/Cargo.toml", "[profile.test]\nincremental = true\n", "unset"},
		{"plain-project", nil, nil, "Cargo.toml", "[package]\nname=\"fixture\"\n# incremental = false\n", "0"},
		{"unknown-config", nil, []string{"--config=other.toml"}, "", "", "unset"},
		{"local", []string{"LOCAL=1"}, nil, "", "", "unset"},
		{"custom-wrapper", []string{"RUSTC_WRAPPER="}, nil, "", "", "unset"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			f.toolchain("sccache")
			f.script("cargo", `printf '%s' "${CARGO_INCREMENTAL-unset}"`)
			f.env = append(f.env, tc.env...)
			if tc.file != "" {
				path := filepath.Join(f.dir, tc.file)
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(tc.text), 0600); err != nil {
					t.Fatal(err)
				}
			}
			out, diag := f.run(0, append([]string{"cargo"}, tc.args...)...)
			if out != tc.want || diag != "" {
				t.Fatalf("want %q, got %q, stderr %q", tc.want, out, diag)
			}
		})
	}
}

func TestCargoSccacheIncremental(t *testing.T) {
	for _, tc := range []struct {
		name, version string
		env           []string
		want          string
	}{
		{"before 0.20", "sccache 0.19.3", nil, "0,unset"},
		{"unknown", "something else", nil, "0,unset"},
		{"0.20", "sccache 0.20.0", nil, "unset,1"},
		{"later major", "sccache 1.0.0", nil, "unset,1"},
		{"0.20 with the user's own mode", "sccache 0.20.1", []string{"SCCACHE_ALLOW_INCREMENTAL=cache"}, "unset,cache"},
		{"0.20 with an explicit off", "sccache 0.20.0", []string{"CARGO_INCREMENTAL=0"}, "0,unset"},
		{"0.20 with an explicit profile", "sccache 0.20.0", []string{"CARGO_PROFILE_DEV_INCREMENTAL=true"}, "unset,unset"},
		{"before 0.20 with an explicit profile", "sccache 0.19.3", []string{"CARGO_PROFILE_DEV_INCREMENTAL=false"}, "unset,unset"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			f.script("sccache", `test "$1" = --version && echo '`+tc.version+`'`)
			f.script("cargo", `printf '%s,%s' "${CARGO_INCREMENTAL-unset}" "${SCCACHE_ALLOW_INCREMENTAL-unset}"`)
			f.env = append(f.env, tc.env...)
			if out, diag := f.run(0, "cargo", "build"); out != tc.want || diag != "" {
				t.Fatalf("want %q, got %q, stderr %q", tc.want, out, diag)
			}
		})
	}
}

func TestMakeRoutesCosmopolitanWithoutCcache(t *testing.T) {
	f := setup(t)
	f.toolchain("cc", "ccache", "cosmocc", "cosmoc++", "x86_64-unknown-cosmo-cc")
	f.script("gust-cosmo", `printf 'cosmo-wrap %s' "${1##*/}"
shift
for arg do printf ' <%s>' "$arg"; done
printf '\n'`)
	f.script("make", `
cosmocc -c -o a.o a.c
cosmoc++ -c -o b.o b.cc
x86_64-unknown-cosmo-cc -c -o c.o c.c
cc -c -o d.o d.c
ccache cosmocc -c -o e.o e.c
`)
	f.env = append(f.env, "COSMO_WRAPPER="+filepath.Join(f.bin, "gust-cosmo"))
	out, diag := f.run(0, "make")
	want := `cosmo-wrap cosmocc <-c> <-o> <a.o> <a.c>
cosmo-wrap cosmoc++ <-c> <-o> <b.o> <b.cc>
cosmo-wrap x86_64-unknown-cosmo-cc <-c> <-o> <c.o> <c.c>
ccache[unset] cc <-c> <-o> <d.o> <d.c>
ccache[unset] cosmocc <-c> <-o> <e.o> <e.c>
`
	if out != want || diag != "" {
		t.Fatalf("want %q, got %q, stderr %q", want, out, diag)
	}
}

func TestMakeRoutesCosmopolitanOnlyWhenNoTraditionalLaunchers(t *testing.T) {
	f := setup(t)
	f.toolchain("cosmocc")
	f.script("gust-cosmo", `printf 'cosmo-wrap %s' "${1##*/}"
shift
for arg do printf ' <%s>' "$arg"; done
printf '\n'`)
	f.script("make", `cosmocc -c -o a.o a.c`)
	f.env = append(f.env, "COSMO_WRAPPER="+filepath.Join(f.bin, "gust-cosmo"))
	out, diag := f.run(0, "make")
	want := "cosmo-wrap cosmocc <-c> <-o> <a.o> <a.c>\n"
	if out != want || diag != "" {
		t.Fatalf("want %q, got %q, stderr %q", want, out, diag)
	}
}

func TestReproducibleEnvPreserved(t *testing.T) {
	const (
		epoch     = "1700000000"
		prefixMap = "dst%.a%+b%#c=/src%.x%+y%#z:.=/build/pkg"
		tz        = "UTC"
		locale    = "C"
		zeroAR    = "1"
		pySeed    = "0"
	)
	reproEnv := []string{
		"SOURCE_DATE_EPOCH=" + epoch,
		"BUILD_PATH_PREFIX_MAP=" + prefixMap,
		"TZ=" + tz,
		"LC_ALL=" + locale,
		"ZERO_AR_DATE=" + zeroAR,
		"PYTHONHASHSEED=" + pySeed,
	}
	wantEnv := fmt.Sprintf("SDE=%s|BPM=%s|TZ=%s|LC=%s|AR=%s|PY=%s\n", epoch, prefixMap, tz, locale, zeroAR, pySeed)
	dump := `printf 'SDE=%s|BPM=%s|TZ=%s|LC=%s|AR=%s|PY=%s\n' "${SOURCE_DATE_EPOCH-}" "${BUILD_PATH_PREFIX_MAP-}" "${TZ-}" "${LC_ALL-}" "${ZERO_AR_DATE-}" "${PYTHONHASHSEED-}"`

	for _, tool := range []string{"make", "ninja", "cmake", "cargo", "cc", "rustc"} {
		t.Run(tool, func(t *testing.T) {
			f := setup(t)
			f.env = append(f.env, reproEnv...)
			f.toolchain("ccache", "sccache")
			switch tool {
			case "make", "ninja":
				f.script("cc", dump+`
for arg do printf '<%s>' "$arg"; done
printf '\n'`)
				f.script(tool, `cc -ffile-prefix-map=/build/pkg=. -fdebug-prefix-map=/a=/b`)
				out, _ := f.run(0, tool)
				want := "ccache[unset] " + wantEnv + "<-ffile-prefix-map=/build/pkg=.><-fdebug-prefix-map=/a=/b>\n"
				if out != want {
					t.Fatalf("%s: got %q, want %q", tool, out, want)
				}
			case "cc":
				f.script("cc", dump+`
for arg do printf '<%s>' "$arg"; done
printf '\n'`)
				out, _ := f.run(0, "cc", "-ffile-prefix-map=/build/pkg=.", "-c", "a.c")
				want := "ccache[unset] " + wantEnv + "<-ffile-prefix-map=/build/pkg=.><-c><a.c>\n"
				if out != want {
					t.Fatalf("cc: got %q, want %q", out, want)
				}
			case "rustc":
				f.script("rustc", dump+`
for arg do printf '<%s>' "$arg"; done
printf '\n'`)
				out, _ := f.run(0, "rustc", "--remap-path-prefix=/build/pkg=.", "lib.rs")
				want := "sccache " + wantEnv + "<--remap-path-prefix=/build/pkg=.><lib.rs>\n"
				if out != want {
					t.Fatalf("rustc: got %q, want %q", out, want)
				}
			case "cmake":
				f.script("cmake", dump)
				out, _ := f.run(0, "cmake", "-S", ".", "-B", "build")
				if out != wantEnv {
					t.Fatalf("cmake: got %q, want %q", out, wantEnv)
				}
			case "cargo":
				f.script("cargo", dump)
				out, _ := f.run(0, "cargo", "build")
				if out != wantEnv {
					t.Fatalf("cargo: got %q, want %q", out, wantEnv)
				}
			}
		})
	}
}
