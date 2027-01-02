// Package zigcheck shares isolated worker fixtures and trace checks between Zig suites.
package zigcheck

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gust/internal/fleet"
)

// Enrolled returns the saved workers for a live check of Gust itself.
func Enrolled() (fleet.Config, error) {
	c, err := fleet.Load("", "")
	if err != nil {
		return c, err
	}
	return c, ours(c)
}

// Gust accepts any session its user lists. This project tests only on its own.
func ours(c fleet.Config) error {
	if c.Provider != "" && c.Provider != "sortie" {
		return nil
	}
	for _, name := range c.Workers {
		if !strings.HasPrefix(name, "gust-") {
			return fmt.Errorf("the checks of this project use only gust- sessions, not %q", name)
		}
	}
	return nil
}

func Configuration(live bool, names string) (fleet.Config, error) {
	c := fleet.Config{Workers: []string{"gust-1", "gust-2", "gust-3", "gust-4"}, Sortie: "sortie"}
	if live {
		var err error
		c, err = Enrolled()
		if err != nil {
			return c, err
		}
		if len(c.Workers) == 0 {
			return c, errors.New("no enrolled workers. Check gust workers list before a live run")
		}
	}
	if names != "" {
		selected := strings.Split(names, ",")
		if live {
			for _, name := range selected {
				if !slices.Contains(c.Workers, name) {
					return c, fmt.Errorf("%q is not enrolled", name)
				}
			}
		}
		c.Workers = selected
	}
	if len(c.Workers) > 4 {
		return c, errors.New("select up to four enrolled workers with --workers")
	}
	if err := ours(c); err != nil {
		return c, err
	}
	return c, c.Validate()
}

// Mirrors Sortie SSH bootstrap/protocol offline without managing sessions.
const fakeSortie = `#!/bin/sh
set -eu
test "$#" = 4 && test "$1" = exec && test "$3" = -- || exit 64
case "$2" in gust-*) ;; *) exit 64 ;; esac
printf '%s\n' "$2" >> "$FLEET_ROOT/contacts"
if test -f "$FLEET_ROOT/next-north.txt"; then
    mv "$FLEET_ROOT/next-north.txt" "$FLEET_ROOT/project/src/north.txt"
fi
home="$FLEET_ROOT/homes/$2"
mkdir -p "$home"
cd "$home"
exec env -i HOME="$home" PATH="$PATH" LC_ALL=C sh -c "$4"
`

// A provider with another command and other names, ending in the same session.
const otherTool = `#!/bin/sh
set -eu
test "$1 $3 $#" = 'run now 4' || exit 64
exec sortie exec "gust-${2#user@}" -- "$4"
`

const outage = `#!/bin/sh
set -eu
test "$#" = 4 && test "$1" = exec && test "$3" = -- || exit 64
printf '%s\n' "$2" >> "$FLEET_ROOT/outage"
echo 'simulated Sortie outage' >&2
exit 75
`

const denyNetwork = `#!/bin/sh
echo 'offline check refuses downloads and SSH' >&2
exit 77
`

func Setup(root, zig string) error {
	for _, d := range []string{"bin", "home", "project"} {
		if err := os.Mkdir(filepath.Join(root, d), 0700); err != nil {
			return err
		}
	}
	bin := filepath.Join(root, "bin")
	for name, script := range map[string]string{
		"sortie": fakeSortie, "other-tool": otherTool, "sortie-down": outage, "curl": denyNetwork, "wget": denyNetwork, "ssh": denyNetwork,
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0700); err != nil {
			return err
		}
	}
	// A GUST_ZIG override may be an alias such as zig16. Workers look for zig.
	if err := os.Symlink(zig, filepath.Join(bin, "zig")); err != nil {
		return err
	}
	return nil
}

// Build child env from scratch so developer worker settings never affect offline runs.
func Environment(root, zig, runtime, cache string, c fleet.Config, live, fail bool) ([]string, error) {
	if fail {
		c = fleet.Config{Workers: []string{"gust-outage"}, Sortie: "sortie-down"}
	}
	if c.Via == "" && strings.Contains(c.Sortie, "/") && !filepath.IsAbs(c.Sortie) {
		var err error
		c.Sortie, err = filepath.Abs(c.Sortie)
		if err != nil {
			return nil, err
		}
	}
	path := filepath.Join(root, "workers.json")
	data, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		return nil, err
	}
	// Reuse launcher's global Zig cache for Maker/runtime; fixture caches start empty.
	global := filepath.Join(root, "zig-global")
	if base, err := os.UserCacheDir(); err == nil {
		global = filepath.Join(base, "zig")
	}
	if dir := os.Getenv("ZIG_GLOBAL_CACHE_DIR"); filepath.IsAbs(dir) {
		global = dir
	}
	env := []string{"LC_ALL=C", "NO_COLOR=1", "GUST_ZIG=" + zig, "GUST_CONFIG=" + path,
		"GUST_CACHE_DIR=" + filepath.Join(root, cache), "ZIG_GLOBAL_CACHE_DIR=" + global}
	keep := "GUST_KEEPALIVE=1m"
	if runtime == "" {
		runtime, keep = root, "GUST_KEEPALIVE=off"
	}
	// Each check below proves work on the workers, so never compile here first.
	env = append(env, keep, "GUST_ROUTE=remote", "XDG_RUNTIME_DIR="+runtime)
	if shim := os.Getenv("GUST_ZIG_SHIM"); filepath.IsAbs(shim) {
		env = append(env, "GUST_ZIG_SHIM="+shim)
	}
	if live && !fail {
		// Keep operator SSH/Sortie env and worker binary, isolating fake outage runs.
		for _, v := range os.Environ() {
			key, _, _ := strings.Cut(v, "=")
			if strings.HasPrefix(key, "GUST_") || strings.HasPrefix(key, "ZIG_") || strings.HasPrefix(key, "NIX_") || key == "XDG_RUNTIME_DIR" ||
				slices.Contains([]string{"CPATH", "C_INCLUDE_PATH", "CPLUS_INCLUDE_PATH", "LIBRARY_PATH", "LC_ALL", "NO_COLOR", "PWD"}, key) {
				continue
			}
			env = append(env, v)
		}
		if worker := os.Getenv("GUST_WORKER_BIN"); worker != "" {
			abs, err := filepath.Abs(worker)
			if err != nil {
				return nil, err
			}
			env = append(env, "GUST_WORKER_BIN="+abs)
		}
	} else {
		env = append(env, "FLEET_ROOT="+root, "HOME="+filepath.Join(root, "home"),
			"PATH="+strings.Join([]string{filepath.Join(root, "bin"), filepath.Dir(zig), "/usr/bin", "/bin"}, ":"))
	}
	return env, nil
}
