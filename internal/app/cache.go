package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"gust/internal/fleet"
	"gust/internal/report"
	"gust/internal/store"
	"gust/internal/worker"
)

const cacheHelp = `USAGE
  gust cache [stats] [--worker NAME] [--json]
  gust cache verify [--json]
  gust cache clear [--dry-run] [--json]
  gust cache prune --max-size SIZE [--worker NAME] [--dry-run] [--json]

COMMANDS
  stats     Show cache location and size
  verify    Check every entry and remove damaged ones
  prune     Remove the least recently used results above a size
  clear     Remove all local results

OPTIONS
  --worker NAME    Use one enrolled worker and its saved connection
  --max-size SIZE  Bytes, or a number followed by K, M, G or T
  --dry-run        Report what would be removed and change nothing
  --json           Print one machine-readable result

EXAMPLES
  gust cache                                                  Local usage
  gust cache prune --max-size 10G                             Keep recent results
  gust cache verify --json                                    Check local data
  gust cache stats --worker gust-1                            Worker usage
  gust cache prune --worker gust-1 --max-size 10G --dry-run    Preview cleanup
`

type cacheReport struct {
	Worker string `json:"worker,omitempty"`
	Path   string `json:"path"`
	store.Usage
	Damaged *int   `json:"damaged,omitempty"`
	Removed *int64 `json:"removed_bytes,omitempty"`
	DryRun  bool   `json:"dry_run,omitempty"`
}

func parseSize(text string) (int64, error) {
	number, shift := text, 0
	if len(text) > 0 {
		if i := strings.IndexByte("KMGT", text[len(text)-1]&^0x20); i >= 0 {
			number, shift = text[:len(text)-1], 10*(i+1)
		}
	}
	n, err := strconv.ParseInt(number, 10, 64)
	if err != nil || n < 0 || n > (1<<62)>>shift {
		return 0, fmt.Errorf("invalid size %q, expected a number such as 500M or 10G", text)
	}
	return n << shift, nil
}

func formatSize(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	value, unit := float64(n), "B"
	for _, next := range []string{"KiB", "MiB", "GiB", "TiB"} {
		value, unit = value/1024, next
		if next == "TiB" || math.Round(value*10)/10 < 1024 {
			break
		}
	}
	return fmt.Sprintf("%.1f %s", value, unit)
}

// cacheCommand returns 1 when it found damage, so a script can react even
// though the damaged entries are already gone.
func cacheCommand(ctx context.Context, opts options, p parsed, out io.Writer) (int, error) {
	action := strings.TrimPrefix(p.name, "cache ")
	var limit int64
	if text, ok := p.values["--max-size"]; ok {
		var err error
		if limit, err = parseSize(text); err != nil {
			return 0, report.As("usage", "See gust help cache", err)
		}
	}
	if opts.names != "" || opts.via != "" {
		return 0, report.New("usage", "Use --worker NAME after cache stats or cache prune", "build routing options do not select a cache")
	}
	var r cacheReport
	var err error
	dry := p.has("--dry-run")
	if p.has("--worker") {
		name := p.values["--worker"]
		if name == "" || opts.local || opts.bypass {
			return 0, report.New("usage", "See gust help cache", "--worker needs one name and cannot be combined with --local or --no-cache")
		}
		req := worker.CacheRequest{Action: action}
		if action == "prune" {
			req.Limit = &limit
			if dry {
				req.Action = "preview"
			}
		}
		res, err := fleet.Cache(ctx, name, req)
		if err != nil {
			return 0, err
		}
		r = cacheReport{Worker: name, Path: "~/.cache/gust/worker", Usage: *res.Usage, Removed: res.Removed, DryRun: dry}
	} else {
		r, err = maintain(action, limit, dry)
	}
	if err != nil {
		return 0, err
	}
	if p.json {
		if err := json.NewEncoder(out).Encode(r); err != nil {
			return 0, err
		}
	} else {
		if r.Worker != "" {
			fmt.Fprintf(out, "Worker    %s\n", r.Worker)
		}
		fmt.Fprintf(out, "Location  %s\nResults   %d\nFiles     %d\nSize      %s\n", r.Path, r.Actions, r.Blobs, formatSize(r.Bytes))
		if r.Damaged != nil {
			fmt.Fprintf(out, "Damaged   %d removed\n", *r.Damaged)
		}
		if r.Removed != nil && r.DryRun {
			fmt.Fprintf(out, "Would free  %s\n", formatSize(*r.Removed))
		} else if r.Removed != nil {
			fmt.Fprintf(out, "Freed     %s\n", formatSize(*r.Removed))
		}
	}
	if r.Damaged != nil && *r.Damaged > 0 {
		return 1, nil
	}
	return 0, nil
}

func maintain(action string, limit int64, dry bool) (cacheReport, error) {
	var r cacheReport
	dir, err := store.UserDir()
	if err != nil {
		return r, err
	}
	r.Path = dir
	r.DryRun = dry
	// Looking at a cache that was never used must not create one.
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		switch action {
		case "verify":
			r.Damaged = new(int)
		case "prune", "clear":
			r.Removed = new(int64)
		}
		return r, nil
	}
	s, err := store.Open(dir)
	if err != nil {
		return r, err
	}
	switch action {
	case "verify":
		n, err := s.Verify()
		r.Damaged = &n
		if err != nil {
			return r, err
		}
	case "prune":
		var freed int64
		r.Usage, freed, err = s.PruneUsage(limit, time.Now(), dry)
		r.Removed = &freed
		return r, err
	case "clear":
		var freed int64
		freed, err = s.Clear(dry)
		r.Removed = &freed
	}
	if err != nil {
		return r, err
	}
	r.Usage, err = s.Usage()
	return r, err
}
