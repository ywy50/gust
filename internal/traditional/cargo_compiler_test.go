package traditional

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDirectCargoLocalCache(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("PATH", t.TempDir())
	t.Setenv("CARGO_HOME", t.TempDir())
	t.Setenv("CARGO_INCREMENTAL", "0")
	for _, name := range []string{"RUSTC_WRAPPER", "RUSTC_WORKSPACE_WRAPPER", "CARGO_BUILD_RUSTC_WRAPPER", "CARGO_BUILD_RUSTC_WORKSPACE_WRAPPER"} {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
	o := Options{CargoRustc: "/bin/rustc", CargoSocket: "/tmp/fixture.sock", CargoWrapper: "/tmp/fixture"}
	if CargoLocalCache(o) != (runtime.GOOS == "linux" && runtime.GOARCH == "amd64") {
		t.Fatal("local cache host selection")
	}
	cmd := &exec.Cmd{}
	configureCargo(cmd, []string{"build"}, o)
	if !strings.Contains(strings.Join(cmd.Env, " "), "GUST_INTERNAL_RUST_SOCKET="+o.CargoSocket) {
		t.Fatal("missing direct Cargo wrapper")
	}
	t.Setenv("CARGO_INCREMENTAL", "1")
	if CargoLocalCache(o) {
		t.Fatal("incremental compilation selected the local cache")
	}
}

func TestCargoJobs(t *testing.T) {
	for _, tt := range []struct {
		env, args string
		want      int
	}{
		{"", "build", 8},
		{"", "build -j 32", 32},
		{"", "build -j32", 32},
		{"", "build --jobs 32", 32},
		{"", "build --jobs=32", 32},
		{"16", "build", 16},
		{"16", "build -j 2", 2},
		{"16", "build -j default", 8},
		{"", "build -j -2", 6},
		{"", "build -j -20", 1},
		{"", "build -j", 8},
		{"", "run -- -j 32", 8},
	} {
		t.Setenv("CARGO_BUILD_JOBS", tt.env)
		if got := CargoJobs(strings.Fields(tt.args), 8); got != tt.want {
			t.Errorf("CARGO_BUILD_JOBS=%q cargo %s: %d jobs, want %d", tt.env, tt.args, got, tt.want)
		}
	}
}

func TestCargoCompilerChoices(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("CARGO_HOME", filepath.Join(dir, "cargo-home"))
	for _, name := range []string{"RUSTC", "CARGO_BUILD_RUSTC", "RUSTUP_TOOLCHAIN"} {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, "explicit")
			if CargoAllowsRustc([]string{"build"}) {
				t.Fatal("Gust would override the environment")
			}
		})
	}
	for _, args := range [][]string{
		{"+stable", "build"},
		{"build", "--config", "build.rustc='configured'"},
		{"build", "--config=other.toml"},
		{"-C", "elsewhere", "build"},
	} {
		if CargoAllowsRustc(args) {
			t.Errorf("Gust would override the compiler for %v", args)
		}
	}
	if !CargoAllowsRustc([]string{"run", "--", "--config=program-arg"}) {
		t.Error("program arguments after -- must be ignored")
	}
	if err := os.Mkdir(".cargo", 0700); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		config string
		allow  bool
	}{
		{"[build]\nrustc = \"configured\"\n", false},
		{"build . 'rustc' = \"configured\"\n", false},
		{"build = { rustc = 'configured' }\n", false},
		{"[env]\nRUSTC = { value = 'configured', force = true }\n", false},
		{"include = ['other.toml']\n", false},
		{"build.\"ru\\u0073tc\" = 'configured'\n", false},
		{"[build]\nrustc-wrapper = 'configured'\n", true},
	} {
		if err := os.WriteFile(".cargo/config.toml", []byte(tt.config), 0600); err != nil {
			t.Fatal(err)
		}
		if got := CargoAllowsRustc([]string{"build"}); got != tt.allow {
			t.Errorf("CargoAllowsRustc with %q = %v, want %v", tt.config, got, tt.allow)
		}
	}
}

func TestCargoIncrementalSettings(t *testing.T) {
	for _, name := range []string{"CARGO_INCREMENTAL", "CARGO_BUILD_INCREMENTAL", "CARGO_PROFILE_DEV_INCREMENTAL", "CARGO_PROFILE_RELEASE_INCREMENTAL"} {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
	type dirs struct{ debug, release, custom bool }
	all, none := dirs{true, true, true}, dirs{}
	for _, tc := range []struct {
		name, env, file, text string
		want                  dirs
	}{
		{"default", "", "", "", none},
		{"on", "CARGO_INCREMENTAL=1", "", "", all},
		{"off", "CARGO_INCREMENTAL=0", "", "", none},
		{"word that Cargo reads as off", "CARGO_INCREMENTAL=true", "", "", none},
		{"build on", "CARGO_BUILD_INCREMENTAL=true", "", "", all},
		{"build off", "CARGO_BUILD_INCREMENTAL=false", "", "", none},
		{"dev on", "CARGO_PROFILE_DEV_INCREMENTAL=true", "", "", dirs{true, false, true}},
		{"dev off", "CARGO_PROFILE_DEV_INCREMENTAL=false", "", "", none},
		{"release on", "CARGO_PROFILE_RELEASE_INCREMENTAL=true", "", "", dirs{false, true, true}},
		{"config on", "", ".cargo/config.toml", "[build]\nincremental = true\n", all},
		{"config off", "", ".cargo/config.toml", "[build]\nincremental = false\n", none},
		{"config profile", "", ".cargo/config.toml", "[profile.dev]\nincremental = true\n", dirs{true, false, true}},
		{"dotted config", "", ".cargo/config.toml", "build.incremental=true\n", all},
		{"alias", "", ".cargo/config.toml", "[alias]\nb = \"build --config profile.dev.incremental=true\"\n", all},
		{"dev", "", "Cargo.toml", "[profile.dev]\nopt-level = 1\nincremental = true # faster edits\n", dirs{true, false, true}},
		{"dev off", "", "Cargo.toml", "[profile.dev]\nincremental = false\n", none},
		{"test", "", "Cargo.toml", "[ profile . \"test\" ]\nincremental=true\n", dirs{true, false, true}},
		{"release", "", "Cargo.toml", "[profile.release]\nincremental = true\n[profile.dev]\nincremental = false\n", dirs{false, true, true}},
		{"package", "", "Cargo.toml", "[profile.dev.package.leaf]\nincremental = true\n", dirs{true, false, true}},
		{"custom", "", "Cargo.toml", "[profile.fast]\ninherits = \"release\"\nincremental = true\n", dirs{false, false, true}},
		{"dotted", "", "Cargo.toml", "profile.dev.incremental = true\n", dirs{true, false, true}},
		{"inline table", "", "Cargo.toml", "[profile]\ndev = { incremental = true }\n", all},
		{"after another table", "", "Cargo.toml", "[profile.release]\nlto = true\n[workspace.metadata.x]\nincremental = true\n", all},
		{"other workspace", "", "Cargo.toml", "[package]\nworkspace = \"../other\"\n", all},
		{"member's own", "", "Cargo.toml", "[package]\nedition.workspace = true\n[features]\nincremental = []\n", none},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			t.Setenv("CARGO_HOME", filepath.Join(dir, "home"))
			if name, value, ok := strings.Cut(tc.env, "="); ok {
				t.Setenv(name, value)
			}
			if tc.file != "" {
				if err := os.MkdirAll(filepath.Dir(tc.file), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(tc.file, []byte(tc.text), 0600); err != nil {
					t.Fatal(err)
				}
			}
			on := CargoIncremental([]string{"build"})
			if got := (dirs{on("debug"), on("release"), on("fast")}); got != tc.want {
				t.Fatalf("explicitly on %+v, want %+v", got, tc.want)
			}
		})
	}
}
