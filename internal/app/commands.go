package app

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"gust/internal/report"
	"gust/internal/upgrade"
)

const (
	readOnly   = "read_only"
	idempotent = "idempotent"
)

type option struct {
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	Values      []string `json:"enum,omitempty"`
	Default     any      `json:"default,omitempty"`
	Required    bool     `json:"required,omitempty"`
	Description string   `json:"description"`
}

// command describes one of Gust's commands. Parsing, completion, the schema
// and the tests use the same table, so they cannot disagree.
type command struct {
	name, about string
	tool        bool   // a build command, passed through unchanged
	effects     string // what running it does
	options     []option
	result      any // zero value of its JSON result, nil for plain text
	errors      []string
}

var (
	jsonOption  = option{Name: "--json", Type: "boolean", Default: false, Description: "Print one machine-readable result"}
	dryRun      = option{Name: "--dry-run", Type: "boolean", Default: false, Description: "Report what would be removed and change nothing"}
	cacheWorker = option{Name: "--worker", Type: "string", Description: "Select one worker from saved enrollment"}
	names       = option{Name: "NAME...", Type: "string[]", Required: true, Description: "Sortie session names, or machine names for another provider"}
)

var groups = map[string]string{
	"workers":    "Manage trusted Sortie workers",
	"cache":      "Inspect and limit the local cache or one enrolled worker cache",
	"compilers":  "Show or stop the Zig compilers kept for the next edit",
	"completion": "Print a shell completion script",
}

func updateCommand(name, about string) command {
	return command{name: name, about: about, effects: idempotent, options: []option{
		{Name: "--check", Type: "boolean", Default: false, Description: "Inspect the selected release without installing it"},
		{Name: "--version", Type: "tag", Description: "Select vMAJOR.MINOR.PATCH, including an older release"},
		{Name: "--from", Type: "path", Description: "Read a tagged release from this directory"}, jsonOption},
		result: upgrade.Result{}, errors: []string{"not_found", "network", "verification", "busy", "internal"}}
}

var commands = []command{
	{name: "zig", about: "Run Zig with caching and workers", tool: true},
	{name: "make", about: "Run Make with compiler wrappers", tool: true},
	{name: "cmake", about: "Run CMake with a compiler launcher", tool: true},
	{name: "ninja", about: "Run Ninja with compiler wrappers", tool: true},
	{name: "makepkg", about: "Build an Arch Linux package with compiler wrappers", tool: true},
	{name: "autoreconf", about: "Generate Autotools files locally", tool: true},
	{name: "./configure", about: "Run project configuration locally before gust make", tool: true},
	{name: "meson", about: "Wrap C and C++ drivers during meson compile", tool: true},
	{name: "scons", about: "Wrap SCons C and C++ object actions", tool: true},
	{name: "bitbake", about: "Run BitBake with its own task environment", tool: true},
	{name: "dotnet", about: "Run dotnet with native compiler workers for builds", tool: true},
	{name: "msbuild", about: "Run installed MSBuild with native compiler workers", tool: true},
	{name: "cargo", about: "Use enrolled Rust workers, sccache or the local library cache", tool: true},
	{name: "go", about: "Run Go with package workers", tool: true},
	{name: "bazel", about: "Run Bazel with its native cache and executor", tool: true},
	{name: "buck2", about: "Run Buck2 with its native execution platform", tool: true},
	{name: "swift", about: "Run the installed Swift driver and package manager locally", tool: true},
	{name: "xcodebuild", about: "Run the selected Xcode build locally", tool: true},
	{name: "turbo", about: "Run Turborepo with native compiler caching", tool: true},
	{name: "rebrew", about: "Run installed Rebrew with its own compiler and isolation", tool: true},
	{name: "hare", about: "Run Hare with verified compiler caching and workers", tool: true},
	{name: "c3c", about: "Cache C3 programs and distribute selected objects", tool: true},
	{name: "nix", about: "Run Nix with its declared inputs and sandbox policy", tool: true},
	{name: "reprotest", about: "Run reprotest with wrapped compilers", tool: true},
	{name: "gradle", about: "Run Gradle with its own build cache", tool: true},
	{name: "./gradlew", about: "Use the project Gradle wrapper", tool: true},
	{name: "mvn", about: "Run Maven with its configured extensions", tool: true},
	{name: "./mvnw", about: "Use the project Maven wrapper", tool: true},
	{name: "sbt", about: "Run sbt with its configured compilation tasks", tool: true},
	{name: "./sbt", about: "Use the project sbt launcher", tool: true},
	{name: "emerge", about: "Run Portage with sandboxed compiler caching", tool: true},
	{name: "cc", about: "Run the C compiler", tool: true},
	{name: "c++", about: "Run the C++ compiler", tool: true},
	{name: "gcc", about: "Run GCC", tool: true},
	{name: "g++", about: "Run G++", tool: true},
	{name: "clang", about: "Run Clang", tool: true},
	{name: "clang++", about: "Run Clang++", tool: true},
	{name: "filcc", about: "Run Fil-C with verified caching and workers", tool: true},
	{name: "fil++", about: "Run the Fil-C C++ driver with verified caching and workers", tool: true},
	{name: "rustc", about: "Run rustc with sccache", tool: true},
	{name: "cosmocc", about: "Run Cosmopolitan C compiler with verified caching", tool: true},
	{name: "cosmoc++", about: "Run Cosmopolitan C++ compiler with verified caching", tool: true},
	{name: "unknown-unknown-cosmo-cc", about: "Run Cosmopolitan fat C compiler with verified caching", tool: true},
	{name: "unknown-unknown-cosmo-c++", about: "Run Cosmopolitan fat C++ compiler with verified caching", tool: true},
	{name: "x86_64-unknown-cosmo-cc", about: "Run Cosmopolitan x86_64 C cross compiler with verified caching", tool: true},
	{name: "x86_64-unknown-cosmo-c++", about: "Run Cosmopolitan x86_64 C++ cross compiler with verified caching", tool: true},
	{name: "aarch64-unknown-cosmo-cc", about: "Run Cosmopolitan aarch64 C cross compiler with verified caching", tool: true},
	{name: "aarch64-unknown-cosmo-c++", about: "Run Cosmopolitan aarch64 C++ cross compiler with verified caching", tool: true},
	{name: "workers list", about: "Show your workers without connecting", effects: readOnly, options: []option{jsonOption}, result: workerReport{}, errors: []string{"config"}},
	{name: "workers set", about: "Replace the selection of trusted sessions", effects: idempotent, options: []option{names,
		{Name: "--ranges", Type: "boolean", Default: false, Description: "Interpret the first name as an inclusive numeric range"},
		{Name: "--rustc", Type: "path", Description: "Save an absolute Rust compiler executable for Cargo"}, jsonOption}, result: workerReport{}, errors: []string{"config", "internal"}},
	{name: "workers check", about: "Connect and compare compilers", effects: idempotent, options: []option{jsonOption}, result: workerReport{}, errors: []string{"config", "not_found", "internal"}},
	{name: "workers disconnect", about: "Close sessions kept open between builds", effects: idempotent, options: []option{jsonOption}, result: closedReport{}, errors: []string{"network"}},
	{name: "workers clear", about: "Forget the selection and disconnect", effects: idempotent, options: []option{jsonOption}, result: workerReport{}, errors: []string{"network", "internal"}},
	{name: "cache stats", about: "Show the location and size of the cache", effects: readOnly, options: []option{cacheWorker, jsonOption}, result: cacheReport{}, errors: []string{"config", "network", "internal"}},
	{name: "cache verify", about: "Check every entry and remove damaged ones", effects: idempotent, options: []option{jsonOption}, result: cacheReport{}, errors: []string{"internal"}},
	{name: "cache prune", about: "Remove the least recently used results above a size", effects: idempotent, options: []option{
		{Name: "--max-size", Type: "size", Required: true, Description: "Bytes, or a number followed by K, M, G or T"}, cacheWorker, dryRun, jsonOption}, result: cacheReport{}, errors: []string{"config", "network", "internal"}},
	{name: "cache clear", about: "Remove every cached result", effects: idempotent, options: []option{dryRun, jsonOption}, result: cacheReport{}, errors: []string{"internal"}},
	{name: "compilers list", about: "Show the Zig compilers kept for the next edit", effects: readOnly, options: []option{jsonOption}, result: compilersReport{}, errors: []string{"internal"}},
	{name: "compilers stop", about: "Stop every kept Zig compiler", effects: idempotent, options: []option{jsonOption}, result: stoppedReport{}, errors: []string{"internal"}},
	{name: "doctor", about: "Check this installation", effects: readOnly, options: []option{jsonOption}, result: diagnosis{}},
	updateCommand("update", "Check for or install a release"),
	updateCommand("upgrade", "Alias for update"),
	{name: "uninstall", about: "Preview or remove the current Linux user installation", effects: "non_idempotent", options: []option{
		dryRun, {Name: "--yes", Type: "boolean", Default: false, Description: "Remove only the verified executable"}, jsonOption},
		result: upgrade.Removal{}, errors: []string{"verification", "busy", "internal"}},
	{name: "completion bash", about: "Print the Bash completion script", effects: readOnly},
	{name: "completion zsh", about: "Print the Zsh completion script", effects: readOnly},
	{name: "completion fish", about: "Print the Fish completion script", effects: readOnly},
	{name: "schema", about: "Describe every command as JSON", effects: readOnly, options: []option{
		{Name: "COMMAND...", Type: "string[]", Description: "Limit the result to one command or group"}}},
	{name: "version", about: "Show the version", effects: readOnly, options: []option{jsonOption}, result: versionReport{}},
	{name: "help", about: "Show the command summary", effects: readOnly, options: []option{
		{Name: "COMMAND", Type: "string", Description: "Show the page for one command"}}},
}

// defaults lets a group run without naming its most common command.
var defaults = map[string]string{"workers": "list", "cache": "stats", "compilers": "list"}

func (c command) first() string { name, _, _ := strings.Cut(c.name, " "); return name }

// top returns the words that can follow gust, in table order.
func top(match func(command) bool) []string {
	var found []string
	for _, c := range commands {
		if match(c) && !slices.Contains(found, c.first()) {
			found = append(found, c.first())
		}
	}
	return found
}

func all(command) bool { return true }

func summary(name string) string {
	if about := groups[name]; about != "" {
		return about
	}
	i := slices.IndexFunc(commands, func(c command) bool { return c.name == name })
	return commands[i].about
}

// following lists what completion can offer after a first word.
func following(name string) []string {
	var words []string
	add := func(word string) {
		if !slices.Contains(words, word) {
			words = append(words, word)
		}
	}
	for _, c := range commands {
		if _, sub, ok := strings.Cut(c.name, " "); ok && c.first() == name {
			add(sub)
		}
	}
	for _, c := range commands {
		if c.first() == name {
			for _, o := range c.options {
				if strings.HasPrefix(o.Name, "--") {
					add(o.Name)
				}
			}
		}
	}
	return words
}

// distance is the number of single-character edits between two words.
func distance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := range len(a) {
		diagonal := row[0]
		row[0] = i + 1
		for j := range len(b) {
			cost := diagonal
			if a[i] != b[j] {
				cost++
			}
			diagonal = row[j+1]
			row[j+1] = min(cost, row[j]+1, row[j+1]+1)
		}
	}
	return row[len(b)]
}

// suggest names the closest known word, or falls back to general advice.
func suggest(word string, known []string, otherwise string) string {
	best, edits := "", 3
	for _, k := range known {
		if d := distance(word, k); d < edits && d < len(word) && d*2 <= len(k) {
			best, edits = k, d
		}
	}
	if best == "" {
		return otherwise
	}
	return fmt.Sprintf("Did you mean %q?", best)
}

type parsed struct {
	command
	values map[string]string
	args   []string
	json   bool
}

func (p parsed) has(name string) bool { _, ok := p.values[name]; return ok }

// parse finds one of Gust's own commands and checks its options.
func parse(args []string) (parsed, error) {
	p := parsed{values: map[string]string{}, json: wantsJSON(args)}
	name, rest := args[0], args[1:]
	if groups[name] != "" {
		sub := defaults[name]
		if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
			sub, rest = rest[0], rest[1:]
		}
		var known []string
		for _, c := range commands {
			if c.first() == name {
				known = append(known, strings.TrimPrefix(c.name, name+" "))
			}
		}
		if !slices.Contains(known, sub) {
			hint := suggest(sub, known, "Choose "+strings.Join(known, ", "))
			if sub == "" {
				return p, report.New("usage", hint, "gust %s needs a command", name)
			}
			return p, report.New("usage", hint, "unknown %s command %q", name, sub)
		}
		name += " " + sub
	}
	i := slices.IndexFunc(commands, func(c command) bool { return c.name == name })
	if i < 0 || commands[i].tool {
		return p, report.New("usage", suggest(name, top(all), "See gust --help"), "unknown command %q", name)
	}
	p.command = commands[i]
	page := "See gust help " + p.first()
	var flags []string
	var positional *option
	for i, o := range p.options {
		if strings.HasPrefix(o.Name, "--") {
			flags = append(flags, o.Name)
		} else {
			positional = &p.options[i]
		}
	}
	for len(rest) > 0 {
		arg := rest[0]
		rest = rest[1:]
		if !strings.HasPrefix(arg, "-") {
			if positional == nil || (!strings.HasSuffix(positional.Name, "...") && len(p.args) > 0) {
				return p, report.New("usage", page, "unexpected argument %q", arg)
			}
			p.args = append(p.args, arg)
			continue
		}
		flag, value, inline := strings.Cut(arg, "=")
		j := slices.IndexFunc(p.options, func(o option) bool { return o.Name == flag })
		if j < 0 {
			return p, report.New("usage", suggest(flag, flags, page), "unknown option %q for gust %s", flag, p.name)
		}
		if p.has(flag) {
			return p, report.New("usage", page, "%s was given twice", flag)
		}
		if p.options[j].Type == "boolean" {
			if inline {
				return p, report.New("usage", page, "%s takes no value", flag)
			}
			value = "true"
		} else if !inline {
			if len(rest) == 0 {
				return p, report.New("usage", page, "%s needs a value", flag)
			}
			value, rest = rest[0], rest[1:]
		}
		p.values[flag] = value
	}
	for _, o := range p.options {
		if o.Required && !p.has(o.Name) && (strings.HasPrefix(o.Name, "--") || len(p.args) == 0) {
			return p, report.New("usage", page, "gust %s needs %s", p.name, o.Name)
		}
	}
	return p, nil
}

// wantsJSON looks for --json before the other arguments are checked, so a
// mistake elsewhere still produces a JSON error.
func wantsJSON(args []string) bool {
	if i := slices.Index(args, "--"); i >= 0 {
		args = args[:i]
	}
	return slices.Contains(args, "--json")
}

type outputField struct {
	Name     string        `json:"name"`
	Type     string        `json:"type"`
	Optional bool          `json:"optional,omitempty"`
	Items    []outputField `json:"items,omitempty"`
}

// describe reads the fields from the type that is really encoded.
func describe(t reflect.Type) []outputField {
	var fields []outputField
	for i := range t.NumField() {
		f := t.Field(i)
		if f.Anonymous {
			fields = append(fields, describe(f.Type)...)
			continue
		}
		tag, extra, _ := strings.Cut(f.Tag.Get("json"), ",")
		kind := f.Type
		for kind.Kind() == reflect.Pointer {
			kind = kind.Elem()
		}
		field := outputField{Name: tag, Optional: strings.Contains(extra, "omitempty")}
		switch kind.Kind() {
		case reflect.String:
			field.Type = "string"
		case reflect.Bool:
			field.Type = "boolean"
		case reflect.Slice:
			field.Type = "array"
			if kind.Elem().Kind() == reflect.Struct {
				field.Items = describe(kind.Elem())
			}
		default:
			field.Type = "integer"
		}
		fields = append(fields, field)
	}
	return fields
}
