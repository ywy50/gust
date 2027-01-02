// Package traditional wraps conventional build tools via installed caches (no VM provisioning or distccd).
package traditional

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"gust/internal/cppcompile"
	"gust/internal/linker"
)

type Options struct {
	Trace                            bool
	TraceJSON                        bool
	Local                            bool
	NoCache                          bool
	CargoWrapper, CargoSocket        string
	CargoRustc                       string
	IncrementalDisabled              func(reason string)
	CPPLauncher, CPPSocket           string
	FilCLauncher                     string
	CosmoWrapper                     string
	RebrewSocket, RebrewActionSocket string
	RebrewEnv                        []string
	BuildJobs                        int
}

var compilers = []string{"cc", "c++", "gcc", "g++", "clang", "clang++"}
var launchers = []string{"ccache", "sccache", "distcc"}

func (o Options) trace(tool, decision string) {
	if o.Trace {
		fmt.Fprintf(os.Stderr, "gust: %-8s %s\n", tool, decision)
	}
}

// Run forwards all tool args unchanged (incl. make -j and Cargo --) with child-only env overrides.
func Run(ctx context.Context, tool string, args []string, opts Options) int {
	if err := linker.Validate(os.Getenv("GUST_LINKER")); !opts.NoCache && err != nil {
		fmt.Fprintln(os.Stderr, "gust:", err)
		return 2
	}
	msbuild := tool == "msbuild" || tool == "dotnet"
	if !BuildFrontend(tool) && !msbuild && tool != "make" && tool != "ninja" && tool != "makepkg" && tool != "cmake" && tool != "cargo" && tool != "rustc" && !slices.Contains(compilers, tool) && !cppcompile.IsFilC(tool) {
		fmt.Fprintf(os.Stderr, "gust: unsupported build tool %q\n", tool)
		return 2
	}
	if BuildFrontend(tool) && !opts.NoCache && DelegateReason(tool, args) != "" {
		opts = Options{NoCache: true, Trace: opts.Trace}
	}
	exe, err := Lookup(tool)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gust:", err)
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			return 127
		}
		return 126
	}
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = buildEnv()
	if tool == "cmake" {
		cmd.Env = slices.DeleteFunc(cmd.Env, func(kv string) bool {
			return strings.HasPrefix(kv, "GUST_REBREW_SOCKET=") || strings.HasPrefix(kv, "REBREW_ACTION_SOCKET=")
		})
		if opts.RebrewSocket != "" {
			cmd.Env = append(cmd.Env, "GUST_REBREW_SOCKET="+opts.RebrewSocket)
		}
		if opts.RebrewActionSocket != "" {
			cmd.Env = append(cmd.Env, "REBREW_ACTION_SOCKET="+opts.RebrewActionSocket)
		}
		cmd.Env = append(cmd.Env, opts.RebrewEnv...)
	}
	if opts.BuildJobs > 0 {
		jobs := strconv.Itoa(opts.BuildJobs)
		switch tool {
		case "cmake":
			cmd.Env = append(cmd.Env, "CMAKE_BUILD_PARALLEL_LEVEL="+jobs)
		case "make":
			cmd.Args = slices.Insert(cmd.Args, 1, "-j"+jobs)
		}
	}
	if tool == "cargo" && opts.CargoRustc != "" {
		cmd.Env = append(cmd.Env, "RUSTC="+opts.CargoRustc)
	}
	if tool != "scons" && (opts.CPPLauncher != "" || opts.FilCLauncher != "") {
		cmd.Env = append(cmd.Env, "GUST_INTERNAL_CPP_SOCKET="+opts.CPPSocket)
	}
	if opts.CPPLauncher != "" && tool != "scons" {
		// A project's own ccache keeps its cache and distributes its misses.
		cmd.Env = append(cmd.Env, "CCACHE_PREFIX="+opts.CPPLauncher)
	}
	switch {
	case opts.NoCache || msbuild && opts.CPPLauncher == "":
		opts.trace(tool, "pass through")
	case tool == "cargo":
		configureCargo(cmd, args, opts)
		if done := prepareRustLink(cmd, tool, args, opts); done != nil {
			defer done()
		}
		if opts.CargoWrapper != "" && !terminalInput() {
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			cmd.WaitDelay = 2 * time.Second
			cmd.Cancel = func() error {
				err := syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
				if errors.Is(err, syscall.ESRCH) {
					return os.ErrProcessDone
				}
				return err
			}
			defer func() {
				if ctx.Err() != nil && cmd.Process != nil {
					_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
				}
			}()
		}
	case tool == "rustc":
		if done := prepareRustLink(cmd, tool, args, opts); done != nil {
			defer done()
			break
		}
		c := selectRust(opts)
		if c.program == "" || c.wrapped(exe) {
			opts.trace(tool, "no automatic wrapper")
		} else {
			c.direct(cmd, exe, tool, args, opts)
		}
	default:
		c := compiler{program: opts.CPPLauncher, label: "native C and C++ workers"}
		if c.program == "" && cppcompile.IsFilC(exe) {
			c = compiler{program: opts.FilCLauncher, label: "Fil-C cache"}
		} else if c.program == "" {
			c = selectCompiler(opts, opts.sortieDistcc(cmd))
		}
		if linker.Enabled() && (tool == "make" || tool == "makepkg" || tool == "cmake" || tool == "ninja") {
			dir, err := c.installLinkShim(cmd, opts, os.Executable)
			if err != nil {
				fmt.Fprintln(os.Stderr, "gust: cannot prepare linker:", err)
				return 126
			}
			defer os.RemoveAll(dir)
		}
		switch {
		case tool == "cmake":
			if c.program == "" && opts.CosmoWrapper == "" && opts.FilCLauncher == "" {
				opts.trace(tool, "no eligible compiler wrapper")
			} else {
				c.cmake(cmd, args, opts)
			}
		case tool == "scons":
			if dir := c.scons(cmd, opts); dir != "" {
				defer os.RemoveAll(dir)
			}
		case tool == "make" || tool == "ninja" || tool == "makepkg" || tool == "meson" || msbuild:
			if c.program == "" && opts.CosmoWrapper == "" && opts.FilCLauncher == "" {
				opts.trace(tool, "no eligible compiler wrapper")
			} else if dir, err := c.shims(cmd, opts); err != nil {
				opts.trace(tool, "pass through: "+err.Error())
			} else if dir != "" {
				defer os.RemoveAll(dir)
				cmd.Env = append(cmd.Env, "PATH="+dir+":"+cleanPath())
				if tool == "makepkg" && c.program != "" {
					c.packageEnv(cmd, opts)
				}
				opts.trace(tool, "compiler shims ready")
			} else {
				opts.trace(tool, "compilers absent or already wrapped")
			}
		case c.wrapped(exe):
			opts.trace(tool, "existing compiler wrapper")
		default:
			if code, ok := linker.Run(ctx, exe, args, linker.Options{Trace: opts.Trace, TraceJSON: opts.TraceJSON}); ok {
				return code
			}
			if c.program == "" {
				opts.trace(tool, "no eligible compiler wrapper")
			} else {
				c.direct(cmd, exe, tool, args, opts)
			}
		}
	}
	if tool == "makepkg" {
		// makepkg removes its lock and partial files when it is interrupted.
		// A terminal has already sent it the signal.
		cmd.Cancel = func() error {
			if terminalInput() && strings.Contains(fmt.Sprint(context.Cause(ctx)), "interrupt") {
				return nil
			}
			return cmd.Process.Signal(syscall.SIGTERM)
		}
	}
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() {
				return 128 + int(status.Signal())
			}
			return exit.ExitCode()
		}
		if ctx.Err() != nil {
			return 130
		}
		fmt.Fprintln(os.Stderr, "gust:", err)
		return 126
	}
	return 0
}

func terminalInput() bool {
	return IsTerminal(os.Stdin)
}

// IsTerminal excludes character devices such as /dev/null.
func IsTerminal(f *os.File) bool {
	var size [4]uint16
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), syscall.TIOCGWINSZ, uintptr(unsafe.Pointer(&size)))
	return errno == 0
}

// Restrict tool lookup to absolute PATH entries so repo-local ./ccache cannot intercept inputs.
func optional(name string) string {
	path, err := Lookup(name)
	if err != nil || !filepath.IsAbs(path) {
		return ""
	}
	return path
}

type compiler struct {
	program  string
	label    string
	settings []string
}

func selectCompiler(o Options, sortie bool) compiler {
	ccache, distcc, sccache := optional("ccache"), optional("distcc"), optional("sccache")
	if o.Local || (!sortie && strings.TrimSpace(os.Getenv("DISTCC_HOSTS")) == "") {
		distcc = ""
	}
	_, cacheDisabled := os.LookupEnv("CCACHE_DISABLE")
	switch {
	case ccache != "" && !cacheDisabled:
		c := compiler{program: ccache, label: "ccache"}
		if o.Local {
			c.settings = []string{"CCACHE_PREFIX=", "CCACHE_PREFIX_CPP=", "CCACHE_REMOTE_STORAGE="}
		} else if _, overridden := os.LookupEnv("CCACHE_PREFIX"); distcc != "" && !overridden {
			c.label = "ccache + distcc on misses"
			c.settings = []string{"CCACHE_PREFIX=distcc"}
		}
		return c
	case distcc != "":
		return compiler{program: distcc, label: "distcc"}
	case !o.Local && !cacheDisabled && sccache != "":
		return compiler{program: sccache, label: "sccache", settings: serverFallback()}
	default:
		return compiler{}
	}
}

func serverFallback() []string {
	if _, ok := os.LookupEnv("SCCACHE_IGNORE_SERVER_IO_ERROR"); ok {
		return nil
	}
	return []string{"SCCACHE_IGNORE_SERVER_IO_ERROR=1"}
}

// Skip masquerading symlinks/hardlinks from existing caches or parent gust make.
func (c compiler) wrapped(path string) bool {
	if isShim(path) {
		return true
	}
	info, err := os.Stat(path)
	if err != nil {
		return true
	}
	for _, tool := range launchers {
		if other, err := os.Stat(optional(tool)); err == nil && os.SameFile(info, other) {
			return true
		}
	}
	real, err := filepath.EvalSymlinks(path)
	return err != nil || slices.Contains(launchers, filepath.Base(real)) || isShim(real)
}
