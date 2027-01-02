// Command walkthrough follows the README and the agent skill as a new user:
// an empty home, a short PATH, and the commands exactly as the pages print them.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"gust/scripts/internal/zigcheck"
)

const usage = `USAGE
  walkthrough --assets DIR     Follow the pages against a local release double
  walkthrough --published TAG  Follow the pages against the latest GitHub release

OPTIONS
  --assets DIR     Directory with gust_VERSION_linux_amd64 and checksums.txt
  --published TAG  Release that the documented installer has to deliver
  --zig PATH       Zig 0.17.1 for the client and the simulated workers (default zig)
  --list           Print the commands that do not run, with reasons, and stop

Run it through make walkthrough, or scripts/headless.sh go run ./scripts/walkthrough.
Needs Linux x86-64, Bash, curl and /usr/bin with the usual system tools.
`

// One stand-in answers for every provider the README names. Each worker gets
// its own home and runs the real worker program.
const provider = `#!/bin/sh
set -eu
case "${0##*/}" in
    sortie) test "$1 $3 $#" = 'exec -- 4'; name=$2 ;;
    docker) test "$1 $2 $4 $5 $#" = 'exec -i sh -c 6'; name=$3 ;;
    ssh) test "$1" = -T; while test "$1" != --; do shift; done; name=$2 ;;
esac
for script; do :; done
home='%s'/"$name"
mkdir -p "$home"
cd "$home"
exec env -i HOME="$home" PATH="$PATH" LC_ALL=C sh -c "$script"
`

type walk struct {
	ctx           context.Context
	repo, root    string
	home, project string
	env           map[string]string
	tag           string
	schema        schema
	modified      bool // the binary was built with local edits
}

type result struct{ stdout, stderr string }

// bash runs text the way a terminal would. Environment changes such as an
// export stay for the commands that follow.
func (w *walk) bash(dir, text string, extra ...string) (result, error) {
	ctx, cancel := context.WithTimeout(w.ctx, 5*time.Minute)
	defer cancel()
	state := filepath.Join(w.root, "state")
	// pipefail is stricter than a terminal: a failed download must not pass.
	cmd := exec.CommandContext(ctx, "/bin/bash", "--noprofile", "--norc", "-eo", "pipefail", "-c", "trap '/usr/bin/env -0 > \"$WALK_STATE\"' EXIT\n"+text)
	cmd.Dir = dir
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 5 * time.Second
	for _, key := range slices.Sorted(maps.Keys(w.env)) {
		cmd.Env = append(cmd.Env, key+"="+w.env[key])
	}
	cmd.Env = append(append(cmd.Env, extra...), "WALK_STATE="+state)
	var out, diag bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &diag
	err := cmd.Run()
	r := result{out.String(), diag.String()}
	if err != nil {
		return r, fmt.Errorf("%w\n%s\nstdout: %s\nstderr: %s", err, text, r.stdout, r.stderr)
	}
	if len(extra) > 0 {
		return r, nil
	}
	data, err := os.ReadFile(state)
	if err != nil {
		return r, err
	}
	clear(w.env)
	for entry := range strings.SplitSeq(strings.Trim(string(data), "\x00"), "\x00") {
		if key, value, _ := strings.Cut(entry, "="); !slices.Contains([]string{"WALK_STATE", "_", "SHLVL", "PWD", "OLDPWD"}, key) {
			w.env[key] = value
		}
	}
	return r, nil
}

// expectation says how to judge one documented command. Commands without one
// only have to succeed.
type expectation struct {
	release bool   // refuses a binary that was built with local edits
	skip    string // reason for not running it
	before  string // setup that the page explains in prose
	repo    bool   // run in the checkout instead of the project
	check   func(*walk, result) error
}

func contains(want string) func(*walk, result) error {
	return func(_ *walk, r result) error {
		if !strings.Contains(r.stdout+r.stderr, want) {
			return fmt.Errorf("expected %q in\n%s%s", want, r.stdout, r.stderr)
		}
		return nil
	}
}

func (w *walk) built() error {
	for _, name := range []string{"north", "east", "south", "west"} {
		r, err := w.bash(w.project, "zig-out/bin/"+name)
		if err != nil || strings.TrimSpace(r.stdout+r.stderr) != name {
			return fmt.Errorf("the built program %s printed %q: %v", name, r.stdout+r.stderr, err)
		}
	}
	return nil
}

func installed(w *walk, r result) error {
	version := strings.TrimPrefix(w.tag, "v")
	if !regexp.MustCompile(`(?m)^gust ` + regexp.QuoteMeta(version) + ` \([0-9a-f]{12}\)$`).MatchString(r.stdout) {
		return fmt.Errorf("expected gust %s, got\n%s%s", version, r.stdout, r.stderr)
	}
	described, err := w.bash(w.project, "gust schema && gust version --json")
	if err != nil {
		return err
	}
	document, version, _ := strings.Cut(described.stdout, "\n")
	if w.schema, err = parseSchema([]byte(document)); err != nil {
		return err
	}
	var info struct{ Modified bool }
	err = json.Unmarshal([]byte(version), &info)
	w.modified = info.Modified
	return err
}

// hits requires that Gust restored every program and compiled none.
func hits(w *walk, r result) error {
	if !strings.Contains(r.stderr, "4 hits") || !strings.Contains(r.stderr, "0 local") || !strings.Contains(r.stderr, "0 remote") {
		return fmt.Errorf("the second build did not come from the cache:\n%s", r.stderr)
	}
	return w.built()
}

func enrolled(names ...string) func(*walk, result) error {
	return func(w *walk, _ result) error {
		r, err := w.bash(w.project, "gust workers list --json")
		if err != nil {
			return err
		}
		for _, name := range names {
			if !strings.Contains(r.stdout, `"`+name+`"`) {
				return fmt.Errorf("%s is not enrolled: %s", name, r.stdout)
			}
		}
		if _, err := w.bash(w.project, "gust workers check"); err != nil {
			return err
		}
		return w.distributes(names)
	}
}

// distributes edits every source and requires a fresh compile on each worker.
func (w *walk) distributes(names []string) error {
	if err := w.touch(); err != nil {
		return err
	}
	r, err := w.bash(w.project, "rm -rf .zig-cache zig-out\ngust --trace=json zig build", "GUST_ROUTE=remote")
	if err != nil {
		return err
	}
	trace, err := zigcheck.Parse([]byte(r.stderr))
	if err != nil {
		return fmt.Errorf("%w\n%s", err, r.stderr)
	}
	used := map[string]bool{}
	for _, e := range trace.Actions {
		if e.Event == "remote" && !e.Cached {
			used[e.Worker] = true
		}
	}
	if len(used) != len(names) || len(trace.Retries) != 0 {
		return fmt.Errorf("expected a fresh compile on each of %v:\n%s", names, r.stderr)
	}
	// The workers find Zig on PATH. A download would mean another compiler.
	if archives, err := filepath.Glob(filepath.Join(w.root, "workers/*/.cache/gust/worker/tools")); err != nil || len(archives) != 0 {
		return fmt.Errorf("a simulated worker downloaded Zig: %v %v", archives, err)
	}
	return w.built()
}

// touch gives the project contents that no other build has ever seen.
func (w *walk) touch() error {
	for _, name := range []string{"north", "east", "south", "west"} {
		f, err := os.OpenFile(filepath.Join(w.project, "src", name+".zig"), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(f, "// %s\n", rand.Text())
		if err := errors.Join(err, f.Close()); err != nil {
			return err
		}
	}
	return nil
}

func current(w *walk, r result) error {
	want := "Gust " + w.tag + " is already installed."
	if w.modified {
		want = "development build"
	}
	return contains(want)(w, r)
}

func removed(w *walk, _ result) error {
	if _, err := os.Lstat(filepath.Join(w.home, ".local/bin/gust")); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("uninstall left the program: %v", err)
	}
	if _, err := os.Stat(filepath.Join(w.home, ".cache/gust")); err != nil {
		return fmt.Errorf("uninstall removed the cache: %w", err)
	}
	return nil
}

func (w *walk) setup(zig string) error {
	w.home, w.project = filepath.Join(w.root, "home"), filepath.Join(w.root, "home/project")
	bin, runtimeDir := filepath.Join(w.root, "bin"), filepath.Join(w.root, "run")
	for _, dir := range []string{w.home, w.project, bin, runtimeDir, filepath.Join(w.root, "workers")} {
		if err := os.Mkdir(dir, 0700); err != nil {
			return err
		}
	}
	for _, name := range []string{"sortie", "ssh", "docker"} {
		if err := os.WriteFile(filepath.Join(bin, name), fmt.Appendf(nil, provider, filepath.Join(w.root, "workers")), 0700); err != nil {
			return err
		}
	}
	if err := os.Symlink(zig, filepath.Join(bin, "zig")); err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(w.repo, "examples/zig/build.zig"))
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(w.project, "build.zig"), data, 0600); err != nil {
		return err
	}
	if err := os.CopyFS(filepath.Join(w.project, "src"), os.DirFS(filepath.Join(w.repo, "examples/zig/src"))); err != nil {
		return err
	}
	w.env = map[string]string{"HOME": w.home, "PATH": bin + ":/usr/bin:/bin", "XDG_RUNTIME_DIR": runtimeDir, "TMPDIR": w.root, "LANG": "C.UTF-8"}
	return w.touch()
}

// follow runs one page from top to bottom. A command without an expectation
// must work as printed. An expectation without a command is out of date.
func (w *walk) follow(page string, text string, expect map[string]expectation) error {
	list := commands(text)
	for key := range expect {
		if !slices.ContainsFunc(list, func(c command) bool { return c.key == key }) {
			return fmt.Errorf("%s no longer contains %q, update scripts/walkthrough/pages.go", page, key)
		}
	}
	described := false
	for _, c := range list {
		e := expect[c.key]
		// The first README block installs the program that describes itself.
		if !described && w.schema.Commands != nil {
			described = true
			for _, c := range list {
				if err := w.schema.check(c.text); err != nil {
					return fmt.Errorf("%s, %s: %w", page, c.key, err)
				}
			}
		}
		if e.skip == "" {
			e.skip = unavailable(c.text)
		}
		if e.release && w.modified {
			e.skip = "a development build needs an explicit --version"
		}
		if e.skip != "" {
			fmt.Printf("  skip %-50q %s\n", c.text, e.skip)
			continue
		}
		if e.before != "" {
			if _, err := w.bash(w.project, e.before); err != nil {
				return fmt.Errorf("%s, before %s: %w", page, c.key, err)
			}
		}
		dir := w.project
		if e.repo {
			dir = w.repo
		}
		start := time.Now()
		// The pages write … for the build command of the reader.
		r, err := w.bash(dir, strings.ReplaceAll(c.text, "…", "zig build"))
		if err == nil && e.check != nil {
			err = e.check(w, r)
		}
		if err != nil {
			return fmt.Errorf("%s, %s: %w", page, c.key, err)
		}
		fmt.Printf("  ok   %-50q %.1f s\n", c.text, time.Since(start).Seconds())
	}
	return nil
}

// Files of the real user that no run may change.
type realHome struct {
	dir     string
	files   map[string]string
	actions map[string]bool
	cached  bool
}

func observe(dir string) (realHome, error) {
	h := realHome{dir: dir, files: map[string]string{}, actions: map[string]bool{}}
	for _, name := range []string{".local/bin/gust", ".agents/skills/gust", ".config/gust"} {
		err := filepath.WalkDir(filepath.Join(dir, name), func(path string, d fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			sum := ""
			if info.Mode().IsRegular() {
				data, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				sum = fmt.Sprintf("%x", sha256.Sum256(data))
			}
			h.files[path] = fmt.Sprint(info.Mode(), info.Size(), info.ModTime().UnixNano(), sum)
			return nil
		})
		if err != nil {
			return h, err
		}
	}
	_, err := os.Lstat(filepath.Join(dir, ".cache/gust"))
	h.cached = err == nil
	h.actions, err = actions(dir)
	return h, err
}

func actions(home string) (map[string]bool, error) {
	found := map[string]bool{}
	root := filepath.Join(home, ".cache/gust/actions")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil // never created, or evicted by the owner's own build
		}
		if err == nil && d.Type().IsRegular() {
			found[d.Name()] = true
		}
		return err
	})
	return found, err
}

// unchanged compares the real home with its state before the run. Other builds
// on this machine may fill the real cache meanwhile, so look for results of
// this run in it. Its sources are unique, and so are their keys.
func (h realHome) unchanged(private string) error {
	after, err := observe(h.dir)
	if err != nil {
		return err
	}
	if !maps.Equal(h.files, after.files) {
		return errors.New("the installed Gust, its settings or its skill changed in the real home")
	}
	if !h.cached && after.cached {
		return errors.New("a cache appeared in the real home")
	}
	ours, err := actions(private)
	if err != nil {
		return err
	}
	if len(ours) == 0 {
		return errors.New("the walkthrough left no results in its own cache")
	}
	for name := range ours {
		if after.actions[name] && !h.actions[name] {
			return errors.New("a result of this run reached the cache in the real home")
		}
	}
	return nil
}

type options struct{ assets, published, zig, readme, notes, skill string }

func run(ctx context.Context, repo string, o options) (err error) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		return errors.New("the simulated workers and gust uninstall need Linux x86-64")
	}
	if (o.assets == "") == (o.published == "") {
		return errors.New("choose either --assets or --published")
	}
	zig, err := exec.LookPath(o.zig)
	if err != nil {
		return err
	}
	if zig, err = filepath.EvalSymlinks(zig); err != nil {
		return err
	}
	account, err := user.Current() // $HOME may already be private
	if err != nil {
		return err
	}
	real, err := observe(account.HomeDir)
	if err != nil {
		return err
	}
	env := map[string]string{}
	tag := o.published
	var github *double
	if o.assets != "" {
		matches, err := filepath.Glob(filepath.Join(o.assets, "gust_*_linux_amd64"))
		if err != nil || len(matches) != 1 {
			return fmt.Errorf("expected one gust_VERSION_linux_amd64 in %s", o.assets)
		}
		revision, err := exec.CommandContext(ctx, "git", "-C", repo, "rev-parse", "HEAD").Output()
		if err != nil {
			return err
		}
		tag = "v" + strings.TrimSuffix(strings.TrimPrefix(filepath.Base(matches[0]), "gust_"), "_linux_amd64")
		github = &double{tag: tag, revision: strings.TrimSpace(string(revision)), assets: o.assets, root: repo}
		dir, err := os.MkdirTemp("", "gust-double-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		proxy, ca, stop, err := github.start(dir)
		if err != nil {
			return err
		}
		defer stop()
		env["HTTPS_PROXY"], env["CURL_CA_BUNDLE"] = proxy, ca
	} else if token := os.Getenv("GH_TOKEN"); token != "" {
		// Hosted machines share an address and its anonymous request limit.
		// Gust then asks the GitHub CLI, which reads this token.
		env["GH_TOKEN"] = token
	}
	visit := func(name string, pages func(*walk) error) error {
		root, err := os.MkdirTemp("", "gust-walk-")
		if err != nil {
			return err
		}
		w := &walk{ctx: ctx, repo: repo, root: root, tag: tag}
		defer os.RemoveAll(root)
		if err := w.setup(zig); err != nil {
			return err
		}
		maps.Copy(w.env, env)
		fmt.Println(name)
		err = pages(w)
		// Uninstall keeps open sessions, and an early failure can too.
		if _, missing := os.Stat(filepath.Join(w.home, ".local/bin/gust")); missing == nil {
			_, closing := w.bash(w.project, "gust workers disconnect")
			err = errors.Join(err, closing)
		}
		if err != nil {
			return err
		}
		return real.unchanged(w.home)
	}
	if err := visit("README.md", func(w *walk) error { return w.follow("README.md", o.readme, readme) }); err != nil {
		return err
	}
	if err := visit("skills/gust/SKILL.md", func(w *walk) error {
		install := commands(o.readme)[0]
		r, err := w.bash(w.project, install.text)
		if err == nil {
			err = installed(w, r)
		}
		if err != nil {
			return fmt.Errorf("installing for the skill: %w", err)
		}
		if err := w.clispec(); err != nil {
			return err
		}
		if err := w.follow("tools.md", o.notes, notes); err != nil {
			return err
		}
		return w.follow("SKILL.md", o.skill, skill)
	}); err != nil {
		return err
	}
	if github != nil && len(github.refused) > 0 {
		return fmt.Errorf("the commands contacted other hosts: %v", github.refused)
	}
	fmt.Printf("The README and the agent skill work with Gust %s\n", tag)
	return nil
}

func load(repo string, o *options) error {
	for path, text := range map[string]*string{"README.md": &o.readme, "skills/gust/tools.md": &o.notes, "skills/gust/SKILL.md": &o.skill} {
		data, err := os.ReadFile(filepath.Join(repo, path))
		if err != nil {
			return err
		}
		*text = string(data)
	}
	return nil
}

func main() {
	var o options
	list := false
	flags := flag.NewFlagSet("walkthrough", flag.ContinueOnError)
	flags.Usage = func() { fmt.Fprint(flags.Output(), usage) }
	flags.StringVar(&o.assets, "assets", "", "")
	flags.StringVar(&o.published, "published", "", "")
	flags.StringVar(&o.zig, "zig", "zig", "")
	flags.BoolVar(&list, "list", false, "")
	if err := flags.Parse(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	repo, err := os.Getwd()
	if err == nil {
		err = load(repo, &o)
	}
	if err == nil && o.assets != "" {
		o.assets, err = filepath.Abs(o.assets)
	}
	if err == nil && list {
		o.printSkipped()
		return
	}
	if err == nil {
		err = run(ctx, repo, o)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "walkthrough:", err)
		stop()
		os.Exit(1)
	}
}
