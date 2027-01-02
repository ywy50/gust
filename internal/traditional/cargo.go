package traditional

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

func selectRust(o Options) compiler {
	// sccache rejects even version probes when Cargo enables incremental compilation.
	if o.Local || os.Getenv("CARGO_INCREMENTAL") == "1" {
		return compiler{}
	}
	return compiler{program: optional("sccache"), label: "sccache", settings: serverFallback()}
}

// CargoLocalCache keeps Cargo's usual sccache path when available.
func CargoLocalCache(o Options) bool {
	return runtime.GOOS == "linux" && runtime.GOARCH == "amd64" &&
		os.Getenv("CARGO_INCREMENTAL") != "1" && selectRust(o).program == "" &&
		(o.CargoRustc != "" || os.Getenv("RUSTC") != "" || os.Getenv("CARGO_BUILD_RUSTC") != "" || optional("rustc") != "")
}

func configureCargo(cmd *exec.Cmd, args []string, o Options) {
	if o.CargoWrapper != "" && !cargoSettings(args).wrapper {
		path := o.CargoWrapper
		if shim := o.launcher("gust-rustc"); shim != "" {
			compiler{program: path}.route(cmd, "RUST", o)
			path = shim
		}
		cmd.Env = append(cmd.Env, "RUSTC_WRAPPER="+path, "GUST_INTERNAL_RUST_SOCKET="+o.CargoSocket)
		o.trace("cargo", "direct Rust coordinator")
		return
	}
	c := selectRust(o)
	if c.program == "" {
		o.trace("cargo", "no automatic sccache")
		return
	}
	settings := cargoSettings(args)
	if settings.wrapper {
		o.trace("cargo", "preserved explicit Cargo settings")
		return
	}
	label := "RUSTC_WRAPPER=sccache"
	if path := o.launcher("gust-rustc"); path != "" {
		c.route(cmd, "RUST", o)
		cmd.Env = append(cmd.Env, "RUSTC_WRAPPER="+path)
		label = "sccache via Zig shim"
	} else {
		cmd.Env = append(cmd.Env, "RUSTC_WRAPPER="+c.program)
		cmd.Env = append(cmd.Env, c.settings...)
	}
	// sccache skips incremental crates. Since 0.20 it can keep caching the
	// others. Before that, override Cargo's default unless the user chose one.
	if !settings.incremental {
		setting := "CARGO_INCREMENTAL=0"
		if sccacheAllowsIncremental(c.program) {
			setting = "SCCACHE_ALLOW_INCREMENTAL=1"
			if _, set := os.LookupEnv("SCCACHE_ALLOW_INCREMENTAL"); set {
				setting = ""
			}
		} else if o.IncrementalDisabled != nil {
			o.IncrementalDisabled("CARGO_INCREMENTAL=0 lets sccache before 0.20 cache workspace crates")
		}
		if setting != "" {
			cmd.Env = append(cmd.Env, setting)
			label += " " + setting
		}
	}
	o.trace("cargo", label)
}

var sccacheVersion = regexp.MustCompile(`^sccache (\d+)\.(\d+)\.`)

func sccacheAllowsIncremental(program string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, program, "--version").Output()
	m := sccacheVersion.FindSubmatch(out)
	if err != nil || m == nil {
		return false
	}
	major, _ := strconv.Atoi(string(m[1]))
	minor, _ := strconv.Atoi(string(m[2]))
	return major > 0 || minor >= 20
}

type cargoConfig struct {
	wrapper, incremental, rustc bool
	// Profiles with an explicit incremental = true. An empty name means every
	// profile, or one that the line alone does not identify.
	forced []string
}

var incrementalOn = regexp.MustCompile(`incremental["']?[ \t]*=[ \t]*true`)
var profileName = regexp.MustCompile(`^(?:\[[ \t]*)?["']?profile["']?[ \t]*\.[ \t]*["']?([a-z0-9-]+)`)

// CargoIncremental reports whether the user or project turned incremental
// compilation on for a profile's output directory. Cargo applies its own
// precedence before it passes the option to rustc, so an explicit off needs no
// check here.
func CargoIncremental(args []string) func(profileDir string) bool {
	forced := cargoSettings(args).forced
	return func(dir string) bool {
		return slices.ContainsFunc(forced, func(profile string) bool {
			switch dir {
			case "debug":
				return slices.Contains([]string{"", "dev", "test"}, profile)
			case "release":
				return slices.Contains([]string{"", "release", "bench"}, profile)
			}
			return true // A custom profile can inherit from any other.
		})
	}
}

// Match a compiler key in an ordinary or dotted assignment, an inline
// table, or a table heading. Ambiguous config syntax defers to Cargo.
var cargoRustcKey = regexp.MustCompile(`(^|[.{,\[])[ \t]*["']?rustc["']?[ \t]*[=.\]]`)

func CargoAllowsWrapper(args []string) bool {
	return !cargoSettings(args).wrapper
}

func CargoAllowsRustc(args []string) bool {
	if len(args) > 0 && strings.HasPrefix(args[0], "+") {
		return false
	}
	for _, name := range []string{"RUSTC", "CARGO_BUILD_RUSTC", "RUSTUP_TOOLCHAIN"} {
		if _, set := os.LookupEnv(name); set {
			return false
		}
	}
	return !cargoSettings(args).rustc
}

// CargoJobs resolves Cargo concurrency from args, env, and CPUs (ignores build.jobs in TOML).
func CargoJobs(args []string, cpus int) int {
	setting := os.Getenv("CARGO_BUILD_JOBS")
	for i, arg := range args {
		if arg == "--" {
			break
		}
		if arg == "-j" || arg == "--jobs" {
			if i+1 < len(args) {
				setting = args[i+1]
			}
		} else if value, ok := strings.CutPrefix(arg, "--jobs="); ok {
			setting = value
		} else if value, ok := strings.CutPrefix(arg, "-j"); ok {
			setting = strings.TrimPrefix(value, "=")
		}
	}
	n, err := strconv.Atoi(setting)
	switch {
	case err != nil || n == 0:
		return cpus // "default", or a mistake that Cargo reports itself
	case n < 0:
		return max(1, cpus+n)
	}
	return n
}

func cargoSettings(args []string) cargoConfig {
	var c cargoConfig
	for _, name := range []string{"RUSTC_WRAPPER", "RUSTC_WORKSPACE_WRAPPER", "CARGO_BUILD_RUSTC_WRAPPER", "CARGO_BUILD_RUSTC_WORKSPACE_WRAPPER"} {
		// An empty RUSTC_WRAPPER explicitly disables wrapping.
		if _, set := os.LookupEnv(name); set {
			c.wrapper = true
		}
	}
	for _, kv := range os.Environ() {
		name, value, _ := strings.Cut(kv, "=")
		rest, profile := strings.CutPrefix(name, "CARGO_PROFILE_")
		if name == "CARGO_INCREMENTAL" || name == "CARGO_BUILD_INCREMENTAL" || profile && strings.HasSuffix(name, "_INCREMENTAL") {
			c.incremental = true
			if name == "CARGO_INCREMENTAL" && value == "1" || name != "CARGO_INCREMENTAL" && value == "true" {
				profile, _, _ := strings.Cut(strings.ToLower(rest), "_")
				if rest == name {
					profile = ""
				}
				c.forced = append(c.forced, profile)
			}
		}
	}
	dir, err := os.Getwd()
	if err != nil {
		return cargoConfig{wrapper: true, rustc: true}
	}
	manifest := filepath.Join(dir, "Cargo.toml")
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break
		}
		if arg == "--config" || strings.HasPrefix(arg, "--config=") || strings.HasPrefix(arg, "-C") {
			return cargoConfig{wrapper: true, rustc: true}
		}
		if arg == "--manifest-path" && i+1 < len(args) {
			i++
			manifest = args[i]
		}
		if value, ok := strings.CutPrefix(arg, "--manifest-path="); ok {
			manifest = value
		}
	}

	// --manifest-path may select a workspace profile outside the current directory.
	for {
		c.readConfig(filepath.Join(dir, ".cargo"))
		if parent := filepath.Dir(dir); parent == dir {
			break
		} else {
			dir = parent
		}
	}
	home := os.Getenv("CARGO_HOME")
	if home == "" {
		user, err := os.UserHomeDir()
		if err != nil {
			return cargoConfig{wrapper: true, rustc: true}
		}
		home = filepath.Join(user, ".cargo")
	}
	c.readConfig(home)
	manifest, err = filepath.Abs(manifest)
	if err != nil {
		c.unknownIncremental()
	}
	for {
		c.inspect(manifest, true)
		dir = filepath.Dir(manifest)
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		manifest = filepath.Join(parent, "Cargo.toml")
	}
	return c
}

func (c *cargoConfig) readConfig(dir string) {
	for _, name := range []string{"config", "config.toml"} {
		c.inspect(filepath.Join(dir, name), false)
	}
}

// Detect declarations rather than interpreting TOML or executing Cargo.
// Ambiguous config includes and unreadable files defer to Cargo.
func (c *cargoConfig) inspect(path string, manifest bool) {
	st, err := os.Stat(path)
	if os.IsNotExist(err) {
		return
	}
	if err == nil && st.Mode().IsRegular() && st.Size() <= 1<<20 {
		if data, err := os.ReadFile(path); err == nil {
			var table string
			for line := range strings.SplitSeq(string(data), "\n") {
				line = strings.TrimSpace(line)
				if line == "" || strings.HasPrefix(line, "#") {
					continue
				}
				line = strings.ReplaceAll(strings.ToLower(line), "_", "-")
				key, _, _ := strings.Cut(line, "=")
				key = strings.Trim(key, " \t\"'")
				if !manifest && (key == "include" || cargoRustcKey.MatchString(line) || key == "cargo-build-rustc" || strings.Contains(line, `\`)) {
					c.rustc = true
				}
				if !manifest && (key == "include" || strings.Contains(line, "cargo-incremental") || strings.Contains(line, "rustc-wrapper") || strings.Contains(line, "rustc-workspace-wrapper")) {
					c.wrapper = true
				}
				if manifest && key == "workspace" {
					c.unknownIncremental() // The workspace's profiles are in another directory.
				}
				var profile string
				if m := profileName.FindStringSubmatch(line); m != nil {
					profile = m[1]
				}
				if strings.HasPrefix(line, "[") {
					table = profile
				} else if profile == "" {
					profile = table
				}
				if strings.Contains(line, "incremental") {
					c.incremental = true
				}
				if incrementalOn.MatchString(line) {
					c.forced = append(c.forced, profile)
				}
			}
			return
		}
	}
	if !manifest {
		c.wrapper, c.rustc = true, true
	}
	c.unknownIncremental()
}

// unknownIncremental leaves the decision to Cargo.
func (c *cargoConfig) unknownIncremental() {
	c.incremental = true
	c.forced = append(c.forced, "")
}
