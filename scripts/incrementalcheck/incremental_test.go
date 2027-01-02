// Package incrementalcheck compares each language's own incremental build with
// and without Gust. Counts come from the build tool's log and Gust's trace.
package incrementalcheck

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"gust/scripts/internal/zigcheck"
)

var (
	gust    = flag.String("gust", "", "Gust executable to check")
	tools   = flag.String("tools", "", "directory prepared by tools.sh, searched before PATH")
	require = flag.String("require", "", "comma-separated checks that must run, or all. A missing tool then fails")
)

var steps = [4]string{"first", "unchanged", "edit", "undo"}

// Every build runs with this worker. It is a local process in a sandbox.
const worker = "gust-incremental"

type check struct {
	name    string
	tools   []string // executables that must exist, the first one is traced
	version []string
	copy    string            // fixture under examples
	files   map[string]string // further fixture files
	edit    [3]string         // file, old text, new text
	setup   []string          // run once before the first build
	build   []string
	env     []string
	units   func(log string) []string
	written string    // instead of units: each rewritten class file is a compile
	want    [4]string // units compiled in each step
	command string    // trace command of a compile
	unnamed string    // unit that the trace reports without a name
	handoff string    // trace event when Gust runs the tool without taking part
	local   [4]string // trace event of those compiles without workers
	remote  [4]string // and with the worker. Empty means no worker route
	outputs []string  // compared byte for byte
	run     [][]string
}

// printed finds compiled units in the commands or messages a tool prints.
func printed(pattern string) func(string) []string {
	re := regexp.MustCompile(pattern)
	return func(log string) []string {
		var found []string
		for _, m := range re.FindAllStringSubmatch(log, -1) {
			found = append(found, m[1])
		}
		return found
	}
}

type event struct{ Event, Command, Name, Worker, Reason string }

type result struct {
	units, events []string
	code          int
	handoffs      int
	files         map[string][]byte
	behavior      string
	log           string
}

func TestIncremental(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("the simulated workers need Linux amd64")
	}
	if *gust == "" {
		t.Skip("make incrementalcheck opts in to real build tools and dependency downloads")
	}
	bin, err := filepath.Abs(*gust)
	if err != nil {
		t.Fatal(err)
	}
	path := os.Getenv("PATH")
	if *tools != "" {
		dirs, err := filepath.Glob(filepath.Join(*tools, "bin"))
		if err != nil || len(dirs) != 1 || !filepath.IsAbs(*tools) {
			t.Fatalf("-tools needs the absolute directory prepared by tools.sh")
		}
		// Gust accepts c3c only as a regular file, so it has no link in bin.
		path = dirs[0] + ":" + filepath.Join(*tools, "c3/c3") + ":" + path
	}
	t.Setenv("PATH", path)
	if os.Getenv("HAREPATH") == "" {
		stdlib := "/usr/src/hare/stdlib"
		if *tools != "" {
			stdlib = filepath.Join(*tools, "hare", stdlib)
		}
		t.Setenv("HAREPATH", stdlib)
	}
	sandbox := exec.Command("/usr/bin/bwrap", "--unshare-all", "--ro-bind", "/", "/", "/bin/true").Run() == nil
	for _, c := range checks {
		t.Run(c.name, func(t *testing.T) {
			needed := *require == "all" || slices.Contains(strings.Split(*require, ","), c.name)
			missing := func(t *testing.T, what string) {
				if needed {
					t.Fatalf("NOT VERIFIED %s: %s is missing", c.name, what)
				}
				t.Skipf("NOT VERIFIED %s: %s is missing", c.name, what)
			}
			for _, tool := range c.tools {
				if _, err := exec.LookPath(tool); err != nil {
					missing(t, tool)
				}
			}
			version := exec.CommandContext(t.Context(), c.version[0], c.version[1:]...)
			home := t.TempDir()
			version.Env = append(os.Environ(), "HOME="+home, "GRADLE_USER_HOME="+home, "DOTNET_CLI_HOME="+home)
			out, err := version.CombinedOutput()
			if err != nil {
				missing(t, "a working "+c.tools[0])
			}
			for line := range strings.Lines(string(out)) {
				if strings.ContainsAny(line, "0123456789") {
					t.Logf("version: %s", strings.TrimSpace(line))
					break
				}
			}
			plain := c.builds(t, bin, "plain")
			for i, r := range plain {
				if got := strings.Join(r.units, " "); got != c.want[i] {
					t.Fatalf("plain %s compiled %q, want %q", steps[i], got, c.want[i])
				}
			}
			if plain[0].behavior == plain[2].behavior || plain[0].behavior != plain[3].behavior {
				t.Fatal("the edit must change the program and undoing it must restore it")
			}
			t.Run("client", func(t *testing.T) { c.compare(t, plain, c.builds(t, bin, "client"), c.local) })
			if c.remote != [4]string{} {
				t.Run("worker", func(t *testing.T) {
					if !sandbox {
						missing(t, "Bubblewrap with user namespaces")
					}
					c.compare(t, plain, c.builds(t, bin, "worker"), c.remote)
				})
			}
		})
	}
}

func (c check) compare(t *testing.T, plain, got [4]result, placement [4]string) {
	t.Helper()
	for i, step := range steps {
		want, have := plain[i], got[i]
		if !slices.Equal(want.units, have.units) {
			t.Errorf("%s: compiled %v, plain tool %v", step, have.units, want.units)
		}
		if want.code != have.code {
			t.Errorf("%s: exit %d, plain tool %d", step, have.code, want.code)
		}
		if want.behavior != have.behavior {
			t.Errorf("%s: program printed %q, plain tool %q", step, have.behavior, want.behavior)
		}
		for name, data := range want.files {
			if !bytes.Equal(data, have.files[name]) {
				t.Errorf("%s: %s differs from the plain tool", step, name)
			}
		}
		if len(want.files) != len(have.files) {
			t.Errorf("%s: outputs %v, plain tool %v", step, slices.Sorted(maps.Keys(have.files)), slices.Sorted(maps.Keys(want.files)))
		}
		if c.handoff != "" && have.handoffs != 1 {
			t.Errorf("%s: want one %q event\n%s", step, c.handoff, have.log)
		}
		var events []string
		if c.command != "" && placement[i] != "" {
			for _, unit := range want.units {
				events = append(events, placement[i]+" "+unit)
			}
		}
		if !slices.Equal(events, have.events) {
			t.Errorf("%s: trace %v, want %v\n%s", step, have.events, events, have.log)
		}
	}
}

// builds runs the four steps in a new copy. Every route uses the same path in
// turn, so that paths stored in outputs cannot hide or cause a difference.
func (c check) builds(t *testing.T, bin, route string) (results [4]result) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	root := filepath.Join(os.TempDir(), "gust-incremental-"+strings.ReplaceAll(c.name, " ", "-"))
	must(os.Mkdir(root, 0700))
	defer os.RemoveAll(root)
	driver, err := exec.LookPath(c.tools[0])
	must(err)
	config, err := zigcheck.Configuration(false, worker)
	must(err)
	must(zigcheck.Setup(root, driver))
	project := filepath.Join(root, "project", "a project")
	must(os.Mkdir(project, 0700))
	if c.copy != "" {
		must(os.CopyFS(project, os.DirFS(filepath.Join("../../examples", c.copy))))
	}
	for name, text := range c.files {
		name = filepath.Join(project, name)
		must(os.MkdirAll(filepath.Dir(name), 0700))
		must(os.WriteFile(name, []byte(text), 0600))
	}
	// Plugins and libraries are downloaded once and shared by all routes.
	downloads := filepath.Join(root, "downloads")
	if *tools != "" {
		downloads = filepath.Join(*tools, "downloads")
	}
	expand := strings.NewReplacer("$ROOT", root, "$DOWNLOADS", downloads, "$HAREPATH", os.Getenv("HAREPATH")).Replace
	env, err := zigcheck.Environment(root, driver, "", "cache", config, false, false)
	must(err)
	env = append(env, "PATH="+filepath.Join(root, "bin")+":"+os.Getenv("PATH"), "GUST_WORKER_SLOTS=2",
		"JAVA_HOME="+os.Getenv("JAVA_HOME"), "GOCOVERDIR="+os.Getenv("GOCOVERDIR"))
	if route != "worker" {
		env = append(env, "GUST_WORKERS=off", "GUST_ROUTE=auto")
	}
	for _, v := range c.env {
		env = append(env, expand(v))
	}
	invoke := func(args []string, wrapped bool) (string, int) {
		t.Helper()
		args = slices.Clone(args)
		for i := range args {
			args[i] = expand(args[i])
		}
		if wrapped {
			args = append([]string{bin, "--trace=json"}, args...)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, args[0], args[1:]...)
		cmd.Dir, cmd.Env, cmd.WaitDelay = project, env, 5*time.Second
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", route, args, err, out)
		}
		return string(out), cmd.ProcessState.ExitCode()
	}
	if c.setup != nil {
		invoke(c.setup, route != "plain")
	}
	source := filepath.Join(project, c.edit[0])
	original, err := os.ReadFile(source)
	must(err)
	edited := strings.Replace(string(original), c.edit[1], c.edit[2], 1)
	if edited == string(original) {
		t.Fatalf("the edit does not apply to %s", c.edit[0])
	}
	classes := map[string]time.Time{}
	rewritten := func() (units []string) {
		names, err := filepath.Glob(filepath.Join(project, c.written))
		must(err)
		for _, name := range names {
			info, err := os.Stat(name)
			must(err)
			if classes[name] != info.ModTime() {
				// Scala and Kotlin also write Leaf$.class or MainKt.class.
				unit, _, _ := strings.Cut(strings.TrimSuffix(filepath.Base(name), ".class"), "$")
				units = append(units, strings.TrimSuffix(unit, "Kt"))
			}
			classes[name] = info.ModTime()
		}
		slices.Sort(units)
		return slices.Compact(units)
	}
	for i, step := range steps {
		switch step {
		case "edit":
			must(os.WriteFile(source, []byte(edited), 0600))
		case "undo":
			must(os.WriteFile(source, original, 0600))
		}
		out, code := invoke(c.build, route != "plain")
		r := result{code: code, log: out, files: map[string][]byte{}}
		var log strings.Builder
		for line := range strings.Lines(out) {
			var e event
			if !strings.HasPrefix(line, `{"`) || json.Unmarshal([]byte(line), &e) != nil || e.Event == "" {
				log.WriteString(line)
				continue
			}
			if route == "plain" || e.Event == "remote" && e.Worker != worker {
				t.Fatalf("%s %s: unexpected event %s", route, step, line)
			}
			if e.Event+" "+e.Command == c.handoff {
				r.handoffs++
				continue
			}
			if e.Name == "" && c.unnamed != "" {
				e.Name = c.unnamed
			}
			// Go reports standard library packages without a name.
			library := e.Reason == "local Go tool" && step == "first"
			if e.Command == c.command && !library && !strings.Contains(e.Reason, "link") {
				r.events = append(r.events, e.Event+" "+filepath.Base(e.Name))
			}
		}
		if c.written != "" {
			r.units = rewritten()
		} else {
			r.units = c.units(log.String())
		}
		slices.Sort(r.units)
		slices.Sort(r.events)
		for _, pattern := range c.outputs {
			names, err := filepath.Glob(filepath.Join(project, pattern))
			must(err)
			if len(names) == 0 {
				t.Fatalf("%s %s: no output %s", route, step, pattern)
			}
			for _, name := range names {
				r.files[strings.TrimPrefix(name, project)], err = os.ReadFile(name)
				must(err)
			}
		}
		for _, args := range c.run {
			printed, _ := invoke(args, false)
			r.behavior += printed
		}
		t.Logf("%-6s %-9s compiled=%v trace=%v exit=%d", route, step, r.units, r.events, r.code)
		results[i] = r
	}
	return results
}
