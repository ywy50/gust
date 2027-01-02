package linker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"unsafe"
)

// Run returns handled=false when the caller should keep its existing route.
// The driver path and environment must already be free of PATH shims.
func Run(ctx context.Context, driver string, args []string, opts Options) (int, bool) {
	if !Enabled() {
		return 0, false
	}
	if !opts.Rust {
		if reason := eligible(args); reason != "" {
			if reason != "compile only" {
				opts.Report(driver, "default", reason)
			}
			return 0, false
		}
	}
	for _, key := range []string{"LD", "LD_PRELOAD", "LD_AUDIT", "LDEMULATION", "GNUTARGET", "COMPILER_PATH", "GCC_EXEC_PREFIX", "CCC_OVERRIDE_OPTIONS", "COLLECT_GCC", "LD_RUN_PATH"} {
		if os.Getenv(key) != "" {
			opts.Report(driver, "default", "explicit "+key)
			return 0, false
		}
	}
	setting := os.Getenv("GUST_LINKER")
	if err := Validate(setting); err != nil {
		fmt.Fprintln(os.Stderr, "gust:", err)
		return 2, true
	}
	names := Candidates
	if setting != "auto" {
		names = []string{setting}
	} else if opts.Rust {
		names = []string{"lld", "mold", "wild"}
	}
	for _, name := range names {
		if name == "mold" && !opts.Rust && gcSections(args) {
			const reason = "mold may retain imports from discarded sections"
			if setting == "auto" {
				opts.Report(driver, name, reason)
				continue
			}
			opts.Report(driver, "default", reason)
			return 0, false
		}
		if name == "wild" {
			if reason := wildRisk(args); reason != "" {
				opts.Report(driver, "default", reason)
				return 0, false
			}
		}
		if opts.Rust && name == "lld" && opts.RustLLD != "" {
			if err := probeRustLLD(ctx, driver, opts.RustLLD); err != nil {
				if ctx.Err() != nil {
					return 130, true
				}
				opts.Report(driver, "default", err.Error())
				return 0, false
			}
			opts.Report(driver, name, "Rust sysroot")
			args = append(slices.Clip(args), opts.RustLLD)
			return attempt(ctx, driver, args, name, "-fuse-ld=lld", opts), true
		}
		flag, err := Probe(ctx, driver, name)
		switch {
		case ctx.Err() != nil:
			return 130, true
		case errors.Is(err, errDriver):
			opts.Report(driver, "default", err.Error())
			return 0, false
		case err != nil:
			opts.Report(driver, name, err.Error())
			if setting != "auto" {
				fmt.Fprintf(os.Stderr, "gust: GUST_LINKER=%s: %v\n", name, err)
				return 2, true
			}
		default:
			return attempt(ctx, driver, args, name, flag, opts), true
		}
	}
	opts.Report(driver, "default", "no verified linker")
	return 0, false
}

func attempt(ctx context.Context, driver string, args []string, name, flag string, opts Options) int {
	var lease *os.File
	if !opts.Rust && os.Getenv(linkActive) != "1" {
		lease = linkLease(ctx, lowLinkMemory(os.DirFS("/")))
		if lease != nil {
			defer lease.Close()
		}
		if ctx.Err() != nil {
			return 130
		}
	}
	// Failed links can emit gigabytes of undefined references. Spool to
	// anonymous files, discarding the first diagnostics on a project retry.
	var output [2]*os.File
	for i := range output {
		f, err := os.CreateTemp("", "gust-diagnostics-")
		if err != nil {
			opts.Report(driver, "default", "cannot stage linker diagnostics")
			return original(ctx, driver, args, opts, lease)
		}
		defer f.Close()
		_ = os.Remove(f.Name())
		output[i] = f
	}
	opts.Report(driver, name, "selected")
	cmd := driverCommand(ctx, driver, append(slices.Clip(args), flag), lease)
	cmd.Stdout, cmd.Stderr = output[0], output[1]
	err := cmd.Run()
	if err == nil && opts.Verify != nil {
		err = opts.Verify(name)
		if err != nil {
			opts.Report(driver, name, err.Error())
		}
	}
	if ctx.Err() != nil {
		return 130
	}
	var exit *exec.ExitError
	if err == nil || errors.As(err, &exit) && canceled(exitCode(err)) {
		var copyErr error
		for i, stream := range []*os.File{os.Stdout, os.Stderr} {
			if _, e := io.Copy(stream, io.NewSectionReader(output[i], 0, 1<<63-1)); e != nil && copyErr == nil {
				copyErr = e
			}
		}
		if err == nil {
			if copyErr != nil {
				return 1
			}
			return 0
		}
		return exitCode(err)
	}
	opts.Report(driver, "default", "retry after "+name+" failure")
	code := original(ctx, driver, args, opts, lease)
	if code == 0 && !opts.Rust && !opts.TraceJSON {
		fmt.Fprintf(os.Stderr, "gust: warning: %s failed for %s, project linker succeeded\n", name, filepath.Base(driver))
	}
	return code
}

const linkActive = "GUST_INTERNAL_LINK_ACTIVE"

// A driver may run a nested build and wait for it. Its children share
// the admission already held by this process, including during fallback.
func driverCommand(ctx context.Context, driver string, args []string, lease *os.File) *exec.Cmd {
	cmd := exec.CommandContext(ctx, driver, args...)
	if lease != nil {
		cmd.Env = append(cmd.Environ(), linkActive+"=1")
	}
	isolateDriver(cmd)
	return cmd
}

// isolateDriver lets a cancelled link kill the driver and the programs it started.
// A terminal stdin keeps the driver in the foreground group so Ctrl-C still reaches it.
func isolateDriver(cmd *exec.Cmd) {
	var size [4]uint16
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, os.Stdin.Fd(), syscall.TIOCGWINSZ, uintptr(unsafe.Pointer(&size))); errno == 0 {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}

func original(ctx context.Context, driver string, args []string, opts Options, lease *os.File) int {
	if opts.Original != nil {
		args = opts.Original
	}
	retry := driverCommand(ctx, driver, args, lease)
	retry.Stdin, retry.Stdout, retry.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := retry.Run(); err != nil {
		// argv and env share ARG_MAX. Drop the lease before removing its
		// recursion marker, and only retry a driver that never started.
		if lease != nil && retry.Process == nil && errors.Is(err, syscall.E2BIG) {
			lease.Close()
			return original(ctx, driver, args, opts, nil)
		}
		return exitCode(err)
	}
	return 0
}

func canceled(status int) bool {
	switch syscall.Signal(status - 128) {
	case syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT, syscall.SIGKILL:
		return true
	}
	return false
}

func exitCode(err error) int {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if status := exit.Sys().(syscall.WaitStatus); status.Signaled() {
			return 128 + int(status.Signal())
		}
		return exit.ExitCode()
	}
	fmt.Fprintln(os.Stderr, "gust:", err)
	return 126
}
