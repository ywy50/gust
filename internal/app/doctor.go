package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"gust/internal/fleet"
	"gust/internal/linker"
	"gust/internal/shim"
	"gust/internal/store"
	"gust/internal/zig"
)

const doctorHelp = `USAGE
  gust doctor [--json]

Checks the local installation without contacting a worker or the network.
Exit status 1 means something needs fixing. Missing optional tools are listed
as information. With GUST_LINKER enabled, GCC and Clang on PATH link and
run temporary native probes. The checks leave saved probe results alone.

NEXT
  gust workers check  Connect to enrolled workers and compare compilers
`

type finding struct {
	Name   string `json:"name"`
	Status string `json:"status"` // ok, info or problem
	Detail string `json:"detail"`
	Fix    string `json:"fix,omitempty"`
}

type diagnosis struct {
	Version  string    `json:"version"`
	Revision string    `json:"revision"`
	Platform string    `json:"platform"`
	Healthy  bool      `json:"healthy"`
	Checks   []finding `json:"checks"`
}

func (d *diagnosis) add(name, status, detail, fix string) {
	d.Checks = append(d.Checks, finding{name, status, detail, fix})
	if status == "problem" {
		d.Healthy = false
	}
}

func doctor(ctx context.Context, opts options, p parsed, version, revision string, out io.Writer) (int, error) {
	d := diagnosis{Version: version, Revision: revision, Platform: runtime.GOOS + "/" + runtime.GOARCH, Healthy: true}
	d.zig(ctx)
	d.cache()
	d.workers(opts)
	d.tools()
	d.linkers(ctx, os.Getenv("GUST_LINKER"), linker.Check)
	if p.json {
		if err := json.NewEncoder(out).Encode(d); err != nil {
			return 0, err
		}
	} else {
		fmt.Fprintf(out, "Gust %s (%s) on %s\n\n", d.Version, d.Revision, d.Platform)
		for _, c := range d.Checks {
			fmt.Fprintf(out, "%-8s  %-12s  %s\n", c.Status, c.Name, c.Detail)
			if c.Fix != "" {
				fmt.Fprintf(out, "%-8s  %-12s  %s\n", "", "", c.Fix)
			}
		}
		if d.Healthy {
			fmt.Fprintln(out, "\nReady to build.")
		} else {
			fmt.Fprintln(out, "\nFix the problems above, then run gust doctor again.")
		}
	}
	if !d.Healthy {
		return 1, nil
	}
	return 0, nil
}

func (d *diagnosis) zig(ctx context.Context) {
	name := getenv("GUST_ZIG", "zig")
	path, err := exec.LookPath(name)
	if err != nil {
		if os.Getenv("GUST_ZIG") != "" {
			d.add("zig", "problem", "cannot run "+name, "Correct or unset GUST_ZIG")
			return
		}
		d.add("zig", "info", "not installed", "Needed only for Zig projects. Install 0.17.1 or 0.16.0")
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	raw, err := exec.CommandContext(ctx, path, "version").Output()
	version := strings.TrimSpace(string(raw))
	switch {
	case err != nil || version == "":
		d.add("zig", "problem", path+" does not report a version", "Reinstall Zig, or select another one with GUST_ZIG")
	case !zig.SupportedVersion(version):
		d.add("zig", "info", version+" at "+path, "Builds work but are not cached. Gust supports 0.17 and 0.16 releases")
	default:
		d.add("zig", "ok", version+" at "+path, "")
	}
	if shim.Available() {
		d.add("shim", "ok", "native Zig shim included", "")
	} else {
		d.add("shim", "info", "using the Go fallback", "Install a release, or build with Zig 0.17.1, for faster compiler calls")
	}
}

func (d *diagnosis) cache() {
	const fix = "Choose a writable directory with GUST_CACHE_DIR"
	dir, err := store.UserDir()
	if err != nil {
		d.add("cache", "problem", err.Error(), fix)
		return
	}
	s, err := store.Open(dir)
	if err == nil {
		var f *os.File
		if f, err = os.CreateTemp(filepath.Join(s.Dir, "tmp"), "doctor-*"); err == nil {
			f.Close()
			err = os.Remove(f.Name())
		}
	}
	if err != nil {
		d.add("cache", "problem", err.Error(), fix)
		return
	}
	u, err := s.Usage()
	if err != nil {
		d.add("cache", "problem", err.Error(), fix)
		return
	}
	d.add("cache", "ok", fmt.Sprintf("%d results, %s at %s", u.Actions, formatSize(u.Bytes), dir), "")
}

func (d *diagnosis) workers(opts options) {
	c, err := fleet.LoadPool(opts.names, opts.via)
	if err != nil {
		d.add("workers", "problem", err.Error(), "Enroll again with gust workers set NAME...")
		return
	}
	if len(c.Workers) == 0 {
		d.add("workers", "info", "none enrolled, compiling locally", "Add trusted machines with gust workers set NAME...")
		return
	}
	detail := strings.Join(c.Workers, ", ")
	if c.Via != "" {
		detail += " through " + c.Via
	}
	if err := c.Ready(); err != nil {
		d.add("workers", "problem", detail+": "+err.Error(), "Builds fall back to this machine until this is fixed")
		return
	}
	d.add("workers", "ok", detail, "Connections are not tested here. Run gust workers check")
}

func (d *diagnosis) tools() {
	for _, tool := range []struct{ name, use string }{
		{"ccache", "Caches C and C++ in Make, CMake and Ninja builds"},
		{"distcc", "Distributes C and C++"},
		{"sccache", "Caches Rust, and C or C++ without ccache"},
		{"cosmocc", "Compiles Actually Portable Executables with Cosmopolitan"},
		{"curl", "Downloads releases for gust update"},
	} {
		if path, err := exec.LookPath(tool.name); err == nil {
			d.add(tool.name, "ok", path, "")
		} else {
			d.add(tool.name, "info", "not installed", tool.use)
		}
	}
}
