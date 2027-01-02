package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gust/scripts/internal/zigcheck"
)

// Expectations by place in the page: a section heading and the number of the
// block in it, or the exact text of an inline command.
var readme = map[string]expectation{
	"Quick start/1": {check: installed},
	"Quick start/2": {check: func(w *walk, _ result) error { return w.built() }},
	"Quick start/3": {check: hits},

	"Use your other machines/1": {check: enrolled("gust-1", "gust-2")},
	"Use your other machines/2": {check: enrolled("office-1", "office-2")},
	"Use your other machines/3": {check: enrolled("builder")},
	"Use your other machines/4": {check: contains("builder")},

	"Other build tools/1": {skip: "needs Cargo and Make projects"},

	"gust doctor":                      {check: contains("zig")},
	"gust workers list":                {check: contains("builder")},
	"gust cache stats --worker gust-1": {before: "gust workers set gust-1 gust-2"},
	"gust update":                      {release: true, check: current},
	"gust upgrade":                     {release: true, check: current},
	"gust completion fish":             {check: contains("complete -c gust")},
	"gust --help":                      {check: contains("gust schema")},

	"For agents/1": {repo: true, check: contains("Linked")},
	"gust schema":  {check: contains(`"schema_version"`)},

	"Update or uninstall/1": {check: current},
	"Update or uninstall/2": {check: contains(".local/bin/gust")},
	"Update or uninstall/3": {check: removed},
	"Update or uninstall/4": {skip: "needs macOS"},
}

var skill = map[string]expectation{
	"Build with Gust/1":    {check: contains("")},
	"See what happened/1":  {check: traced},
	"Use Sortie workers/1": {check: enrolled("gust-1", "gust-2")},
	"gust schema cache":    {check: contains(`"cache prune"`)},
	"gust --local":         {skip: "names an option for any build command"},
	"gust doctor --json":   {check: contains(`"checks"`)},
	"gust update --check":  {check: current},
	"gust update":          {release: true, check: current},
	"gust uninstall --yes": {check: removed},
	"gust workers set --ranges gust-01..gust-04": {check: func(w *walk, _ result) error {
		r, err := w.bash(w.project, "gust workers list")
		if err == nil && !strings.Contains(r.stdout, "gust-04") {
			err = fmt.Errorf("the range did not enroll gust-04: %s", r.stdout)
		}
		return err
	}},
	"gust cache prune --worker gust-1 --max-size 10G --dry-run --json": {
		before: "gust workers set gust-1 gust-2", check: contains(`"dry_run":true`)},
	"gust cache stats --worker gust-1 --json": {check: contains(`"worker":"gust-1"`)},
	"gust update --version TAG":               {skip: "placeholder, replaces a development build"},
	"gust uninstall --dry-run --json":         {check: contains(`"removed":false`)},
}

var notes = map[string]expectation{
	"gust workers set --rustc=/abs/path/to/rustc NAME...": {skip: "placeholder, needs a Rust compiler"},
}

func traced(w *walk, _ result) error {
	data, err := os.ReadFile(filepath.Join(w.project, "gust-trace.jsonl"))
	if err != nil {
		return err
	}
	trace, err := zigcheck.Parse(data)
	if err == nil && len(trace.Actions) != 4 {
		err = errors.New("expected one event for each of the four programs")
	}
	return err
}

// unavailable names the commands that no run covers. They still have to match
// the command table of the program.
func unavailable(text string) string {
	if strings.Contains(text, "\n") {
		return ""
	}
	for prefix, reason := range tools {
		if strings.HasPrefix(text+" ", prefix+" ") {
			return reason
		}
	}
	return ""
}

var tools = map[string]string{
	"gust bash":               "opens an interactive shell",
	"gust zsh":                "opens an interactive shell",
	"gust cargo":              "needs a Cargo project, see make rustcheck",
	"gust make":               "needs a Make project, see make traditional-smoke",
	"gust cmake":              "needs a CMake project, see make traditional-smoke",
	"gust ninja":              "needs a Ninja project, see make traditional-smoke",
	"gust makepkg":            "needs Arch Linux",
	"gust cosmocc":            "needs Cosmopolitan, see make cosmocheck",
	"gust emerge":             "needs Gentoo, see make portagecheck",
	"gust ./configure":        "needs an Autotools project, see make buildtoolcheck",
	"gust meson":              "needs a Meson project, see make buildtoolcheck",
	"gust scons":              "needs an SCons project, see make buildtoolcheck",
	"gust bitbake":            "needs BitBake, see make bitbakecheck",
	"gust dotnet":             "needs the .NET SDK",
	"gust msbuild":            "needs MSBuild",
	"gust nix":                "needs Nix, see make nixcheck",
	"gust filcc":              "needs Fil-C, see make filccheck",
	"gust fil++":              "needs Fil-C, see make filccheck",
	"gust go":                 "needs a Go module",
	"gust bazel":              "needs Bazel, see make nativeclientscheck",
	"gust buck2":              "needs Buck2, see make nativeclientscheck",
	"gust turbo":              "needs Turborepo, see make turbocheck",
	"gust --trace=json turbo": "needs Turborepo, see make turbocheck",
	"gust rebrew":             "needs Rebrew",
	"gust hare":               "needs Hare, see make harecheck",
	"gust c3c":                "needs C3, see make c3check",
	"gust gradle":             "needs Gradle, see make jvmcheck",
	"gust mvn":                "needs Maven, see make jvmcheck",
	"gust sbt":                "needs sbt, see make jvmcheck",
	"gust swift":              "needs Swift",
	"gust xcodebuild":         "needs macOS",
}

func (o options) printSkipped() {
	for _, p := range []struct {
		name, text string
		expect     map[string]expectation
	}{{"README.md", o.readme, readme}, {"skills/gust/tools.md", o.notes, notes}, {"skills/gust/SKILL.md", o.skill, skill}} {
		fmt.Println(p.name)
		for _, c := range commands(p.text) {
			reason := p.expect[c.key].skip
			if reason == "" {
				reason = unavailable(c.text)
			}
			if reason != "" {
				fmt.Printf("  %-60q %s\n", c.text, reason)
			}
		}
	}
}
