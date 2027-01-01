package traditional

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"

	"gust/internal/linker"
)

const (
	RustLinkWrapper = "gust-fast-rustc"
	RustLinkDir     = "GUST_INTERNAL_RUST_LINK_DIR"
	rustNext        = "GUST_INTERNAL_RUST_LINK_NEXT"
	rustTrace       = "GUST_INTERNAL_RUST_LINK_TRACE"
)

var rustDrivers = []string{"cc", "gcc", "x86_64-linux-gnu-gcc"}

// prepareRustLink installs an outer Cargo wrapper, or arms a direct rustc.
// The temporary driver directory is visible only to eligible rustc processes.
func prepareRustLink(cmd *exec.Cmd, tool string, args []string, opts Options) func() {
	if !linker.Enabled() || runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		return nil
	}
	trace := linker.Options{Trace: opts.Trace, TraceJSON: opts.TraceJSON}
	reason := ""
	if tool == "cargo" {
		if !CargoAllowsWrapper(args) {
			reason = "explicit Cargo wrapper or configuration"
		}
	} else {
		reason = rustLinkSkip(args)
	}
	if reason != "" {
		trace.Report(tool, "default", reason)
		return nil
	}
	dir, err := os.MkdirTemp("", "gust-rust-link-")
	if err != nil {
		trace.Report(tool, "default", "cannot create Rust linker directory")
		return nil
	}
	events, err := installRustAliases(dir, opts.Trace || opts.TraceJSON)
	if err != nil {
		os.RemoveAll(dir)
		trace.Report(tool, "default", "cannot prepare Rust linker aliases")
		return nil
	}
	cleanup := func() {
		if events != nil {
			_, _ = io.Copy(os.Stderr, events)
			events.Close()
		}
		os.RemoveAll(dir)
	}
	if events != nil {
		// Cargo and rustc capture compiler and linker stderr. Keep trace
		// messages separate so they never become compiler warnings.
		mode := "text"
		if opts.TraceJSON {
			mode = "json"
		}
		cmd.Env = append(cmd.Env, rustTrace+"="+mode)
	}
	cmd.Env = append(cmd.Env, RustLinkDir+"="+dir)
	if tool == "cargo" {
		var previous string
		for _, kv := range cmd.Env {
			if value, ok := strings.CutPrefix(kv, "RUSTC_WRAPPER="); ok {
				previous = value
			}
		}
		cmd.Env = append(cmd.Env, rustNext+"="+previous, "RUSTC_WRAPPER="+filepath.Join(dir, RustLinkWrapper))
	} else {
		cmd.Env = append(cmd.Env, "PATH="+dir+":"+cleanPath())
	}
	return cleanup
}

func installRustAliases(dir string, trace bool) (*os.File, error) {
	exe, err := os.Executable()
	if err != nil || !filepath.IsAbs(dir) || strings.ContainsRune(dir, ':') {
		return nil, os.ErrInvalid
	}
	for _, name := range append(slices.Clone(rustDrivers), RustLinkWrapper) {
		if err := os.Symlink(exe, filepath.Join(dir, name)); err != nil {
			return nil, err
		}
	}
	if trace {
		return os.OpenFile(filepath.Join(dir, "events"), os.O_CREATE|os.O_EXCL|os.O_RDONLY, 0600)
	}
	return nil, nil
}

// RustLink handles only the private aliases of an enabled build.
func RustLink(ctx context.Context, name string, args []string) (int, bool) {
	dir := os.Getenv(RustLinkDir)
	if dir == "" || name != RustLinkWrapper && !slices.Contains(rustDrivers, name) {
		return 0, false
	}
	mode := os.Getenv(rustTrace)
	trace := linker.Options{Rust: true, Trace: mode == "text", TraceJSON: mode == "json", TraceWriter: io.Discard}
	if mode != "" {
		f, err := os.OpenFile(filepath.Join(dir, "events"), os.O_WRONLY|os.O_APPEND|syscall.O_NOFOLLOW, 0)
		if err == nil {
			defer f.Close()
			trace.TraceWriter = f
		}
	}
	if name == RustLinkWrapper {
		return rustCompiler(dir, args, trace), true
	}
	// rustc may prepend its own rustlib/bin. Keep that entry when
	// removing our directory, including on an unmodified retry.
	parts := strings.Split(os.Getenv("PATH"), ":")
	parts = slices.DeleteFunc(parts, func(part string) bool { return part == dir })
	os.Setenv("PATH", strings.Join(parts, ":"))
	os.Unsetenv(RustLinkDir)
	os.Unsetenv(rustTrace)
	driver, err := exec.LookPath(name)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 127, true
	}
	if candidate, prefix, ok := rustLinkArgs(args); ok {
		trace.Original = args
		trace.RustLLD = prefix
		if code, handled := runRustCandidate(ctx, driver, candidate, trace); handled {
			return code, true
		}
	} else {
		trace.Report(name, "default", "unsupported Rust driver arguments")
	}
	return rustExec(driver, append([]string{name}, args...)), true
}

func rustCompiler(dir string, args []string, trace linker.Options) int {
	if len(args) == 0 {
		return 2
	}
	next := os.Getenv(rustNext)
	os.Unsetenv(rustNext)
	os.Unsetenv("RUSTC_WRAPPER")
	if next != "" {
		os.Setenv("RUSTC_WRAPPER", next)
	}
	if reason := rustLinkSkip(args[1:]); reason == "" {
		os.Setenv("PATH", dir+":"+os.Getenv("PATH"))
		// Keep the worker coordinator's local slot accounting. It always
		// delegates links carrying RustLinkDir back to this client.
		if os.Getenv("GUST_INTERNAL_RUST_SOCKET") == "" {
			next = ""
		}
	} else {
		if reason != "compiler query" && reason != "non-binary crate" {
			trace.Report("rustc", "default", reason)
		}
		os.Unsetenv(RustLinkDir)
		os.Unsetenv(rustTrace)
	}
	if next != "" {
		args = append([]string{next}, args...)
	}
	exe, err := exec.LookPath(args[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 127
	}
	return rustExec(exe, args)
}

func rustExec(exe string, args []string) int {
	err := syscall.Exec(exe, args, os.Environ())
	fmt.Fprintln(os.Stderr, err)
	return 126
}
