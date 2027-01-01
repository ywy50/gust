package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	"gust/internal/report"
	"gust/internal/upgrade"
)

const uninstallHelp = `USAGE
  gust uninstall [--dry-run | --yes] [--json]

OPTIONS
  --dry-run    Preview removal without changing files (default)
  --yes        Remove only the running executable at ~/.local/bin/gust
  --json       Print one machine-readable result
  -h, --help   Show this page

SCOPE
  Linux user installs only. Run directly without sudo or symlinks.
  For a package-managed install, use the package manager.
  Keeps configuration, caches, skill links, sessions and worker files.

EXAMPLES
  gust uninstall --dry-run     Verify the file and show its path
  gust uninstall --yes         Remove the verified binary
`

func uninstall(ctx context.Context, opts options, p parsed, out io.Writer, remove func(context.Context, bool) (upgrade.Removal, error)) error {
	if p.has("--yes") && p.has("--dry-run") || opts.names != "" || opts.via != "" {
		return report.New("usage", "See gust help uninstall", "choose --dry-run or --yes without worker options")
	}
	r, err := remove(ctx, p.has("--yes"))
	if err != nil {
		return err
	}
	if p.json {
		return json.NewEncoder(out).Encode(r)
	}
	if r.Removed {
		_, err = fmt.Fprintf(out, "Removed %q. Kept configuration, caches, skills and sessions.\n", r.Path)
	} else {
		_, err = fmt.Fprintf(out, "Would remove only %q. Run gust uninstall --yes to confirm.\n", r.Path)
	}
	return err
}
