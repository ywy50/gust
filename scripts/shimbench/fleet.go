package main

import (
	"bytes"
	"context"
	"debug/buildinfo"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"time"

	"gust/scripts/internal/zigcheck"
)

// Only the compiled test tools and authored fixtures are sent. The runner
// measures each variant on the VM itself, keeping SSH latency out of samples.
func onFleet(count, starts, objects int) error {
	config, err := zigcheck.Enrolled()
	if err != nil {
		return err
	}
	if len(config.Workers) == 0 {
		return fmt.Errorf("no enrolled workers")
	}
	for _, path := range []string{"bin/gust", "bin/shimbench"} {
		info, err := buildinfo.ReadFile(path)
		if err != nil {
			return err
		}
		ok := false
		for _, setting := range info.Settings {
			if setting.Key == "-trimpath" && setting.Value == "true" {
				ok = true
			}
		}
		if !ok {
			return fmt.Errorf("%s must use -trimpath", path)
		}
	}
	args := []string{"czf", "-", "bin/gust", "bin/zig-shim", "bin/shimbench", "scripts/shimbench/build.zig", "scripts/shimbench/unit.zig", "examples/zig/build.zig"}
	for _, name := range []string{"compass.zig", "north.zig", "east.zig", "west.zig", "south.zig", "north.txt", "east.txt", "west.txt", "south.txt"} {
		args = append(args, "examples/zig/src/"+name)
	}
	cmd := exec.Command("tar", args...)
	cmd.Stderr = os.Stderr
	archive, err := cmd.Output()
	if err != nil {
		return err
	}
	body := fmt.Sprintf(`set -eu
umask 077
tmp=$(mktemp -d)
trap "rm -r \"$tmp\"" EXIT
cd "$tmp"
tar xzf -
export PATH="$HOME/.cache/gust/worker/tools/0.17.1:$PATH"
unset DISPLAY WAYLAND_DISPLAY DBUS_SESSION_BUS_ADDRESS XAUTHORITY
zig version
bin/shimbench -samples %d -starts %d -objects %d`, count, starts, objects)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	errs := make([]error, len(config.Workers))
	var wg sync.WaitGroup
	var mu sync.Mutex
	for i, name := range config.Workers {
		wg.Go(func() {
			cmd, err := config.Exec(ctx, name, body)
			if err != nil {
				errs[i] = err
				return
			}
			cmd.Stdin = bytes.NewReader(archive)
			out, err := cmd.CombinedOutput()
			mu.Lock()
			fmt.Printf("\n%s\n%s\n", name, out)
			mu.Unlock()
			errs[i] = err
		})
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			return fmt.Errorf("%s: %w", config.Workers[i], err)
		}
	}
	return nil
}
