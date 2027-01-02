package cppcompile

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"gust/internal/store"
)

// forwarded env vars reach the worker compiler and enter the action key.
var forwarded = map[string]bool{
	"CPATH": true, "C_INCLUDE_PATH": true, "CPLUS_INCLUDE_PATH": true, "SOURCE_DATE_EPOCH": true,
	"LC_ALL": true, "PWD": true, "COLUMNS": true, "GCC_COLORS": true, "GCC_URLS": true, "TERM_URLS": true,
	"TERM": true, "COLORTERM": true,
}

// Terminal describes the terminal that receives the compiler's messages.
type Terminal struct {
	Columns int
	Env     []string
}

// CurrentTerminal returns nil if standard error is not a terminal.
func CurrentTerminal() *Terminal {
	columns := terminalColumns(os.Stderr)
	if columns == 0 {
		return nil
	}
	t := &Terminal{Columns: columns}
	for _, name := range []string{"TERM", "COLORTERM"} {
		if v, ok := os.LookupEnv(name); ok {
			t.Env = append(t.Env, name+"="+v)
		}
	}
	return t
}

// OnTerminal is the same compilation with messages written for a terminal.
func (a Action) OnTerminal(t Terminal) Action {
	a.Env = append(slices.Clone(a.Env), t.Env...)
	a.Columns = t.Columns
	return a
}

// Environment selects the settings of one command, or says why it is local.
func Environment(env []string) ([]string, error) {
	values := make(map[string]string, len(env))
	for _, kv := range env {
		name, value, _ := strings.Cut(kv, "=")
		values[name] = value
		if name == "LD_PRELOAD" || name == "LD_AUDIT" || name == "FAKEROOTKEY" ||
			name == "GCC_EXEC_PREFIX" || name == "COMPILER_PATH" || name == "GLIBC_TUNABLES" ||
			name == "DEPENDENCIES_OUTPUT" || name == "SUNPRO_DEPENDENCIES" || name == "GCC_COMPARE_DEBUG" ||
			name == "LD_LIBRARY_PATH" || name == "GCC_EXTRA_DIAGNOSTIC_OUTPUT" {
			if value != "" {
				return nil, fmt.Errorf("compiler environment override %s", name)
			}
		}
	}
	var out []string
	for _, name := range []string{"CPATH", "C_INCLUDE_PATH", "CPLUS_INCLUDE_PATH", "SOURCE_DATE_EPOCH",
		"COLUMNS", "GCC_COLORS", "GCC_URLS", "TERM_URLS"} {
		if v, ok := values[name]; ok {
			out = append(out, name+"="+v)
		}
	}
	locale := values["LC_ALL"]
	for _, name := range []string{"LC_MESSAGES", "LANG"} {
		if locale == "" {
			locale = values[name]
		}
	}
	language, charset, _ := strings.Cut(locale, ".")
	if _, other, _ := strings.Cut(values["LC_CTYPE"], "."); values["LC_ALL"] == "" && values["LC_CTYPE"] != "" &&
		normalized(other) != normalized(charset) {
		return nil, errors.New("compiler messages use two character sets")
	}
	switch {
	case locale == "" || locale == "C" || locale == "POSIX":
		out = append(out, "LC_ALL=C")
	case (language == "C" || strings.HasPrefix(language, "en")) && values["LANGUAGE"] == "" &&
		slices.Contains([]string{"utf8", "utf-8"}, strings.ToLower(charset)):
		// GCC's English messages differ from C only in their quotation marks.
		out = append(out, "LC_ALL=C.UTF-8")
	default:
		return nil, errors.New("compiler messages use a translated locale")
	}
	return out, nil
}

func normalized(charset string) string {
	return strings.ReplaceAll(strings.ToLower(charset), "-", "")
}

// SystemAssembler resolves GCC's assembler using the build's PATH.
func SystemAssembler(env []string) error {
	path := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v
		}
	}
	for _, name := range []string{"as", "objcopy"} {
		for _, dir := range filepath.SplitList(path) {
			info, err := os.Stat(filepath.Join(dir, name))
			if err != nil || !info.Mode().IsRegular() || info.Mode()&0o111 == 0 {
				continue
			}
			if dir = filepath.Clean(dir); dir != "/usr/bin" && dir != "/bin" {
				return errors.New("non-system assembler in compiler search path")
			}
			break
		}
	}
	return nil
}

// fact is what one version of a file contributes to every plan that reads it.
type fact struct {
	stamp    store.Stamp
	file     store.File
	settled  bool
	clock    bool // __DATE__ or __TIME__
	mtime    bool // __TIMESTAMP__
	once     bool
	hidden   bool     // a pragma can silence the warning about the clock
	unsure   bool     // reads files in a way that the scan cannot follow
	tests    []string // literal names in __has_include and similar queries
	computed []string // identifiers used as names in such queries
	wrappers []string // macros that expand to such a query
}

var query = regexp.MustCompile(`\b__has_(?:include_next|include|embed)\b[ \t]*(\(?)[ \t]*(<[^>\n]+>|"[^"\n]+"|[A-Za-z_][A-Za-z0-9_]*)?`)
var clock = regexp.MustCompile(`\b__(?:DATE|TIME)__\b`)
var mtime = regexp.MustCompile(`\b__TIMESTAMP__\b`)
var once = regexp.MustCompile(`(?m)^[ \t]*#[ \t]*(?:pragma[ \t]+once|import)\b`)
var wrapper = regexp.MustCompile(`^[ \t]*#[ \t]*define[ \t]+([A-Za-z_][A-Za-z0-9_]*)(\(?)`)

// definition matches a directive that defines the query itself.
var definition = regexp.MustCompile(`^[ \t]*#[ \t]*define[ \t]+$`)

// lineStart finds the beginning of a logical line.
func lineStart(data []byte, at int) int {
	for {
		i := bytes.LastIndexByte(data[:at], '\n')
		if i < 1 || data[i-1] != '\\' {
			return i + 1
		}
		at = i
	}
}

// commented reports whether the rest of the line is a comment (* usually continues one).
func commented(before []byte) bool {
	if bytes.HasPrefix(bytes.TrimSpace(before), []byte("*")) {
		_, rest, closed := bytes.Cut(before, []byte("*/"))
		if !closed {
			return true
		}
		before = rest
	}
	for {
		i := bytes.IndexByte(before, '/')
		if i < 0 || i+1 == len(before) {
			return false
		}
		switch before[i+1] {
		case '/':
			return true
		case '*':
			_, rest, closed := bytes.Cut(before[i+2:], []byte("*/"))
			if !closed {
				return true
			}
			before = rest
		default:
			before = before[i+1:]
		}
	}
}

// mentioned matches the places where a query's name is no query.
var mentioned = regexp.MustCompile(`(?:\bdefined[ \t]*\(?[ \t]*|#[ \t]*(?:ifdef|ifndef|undef|define)[ \t]+)$`)

// directive reports whether a line is a preprocessor directive.
func directive(before []byte) bool { return bytes.ContainsAny(before, "#%") }

// opaque matches inputs that only the assembler or the compiler knows about.
var opaque = regexp.MustCompile(`incbin|\.include\b|#[ \t]*pragma[ \t]+GCC[ \t]+dependency`)

// A standalone block opener starts a comment even if already inside one.
// Reject raw strings, spliced delimiters and ambiguous logical lines.
func opaqueInput(data []byte) bool {
	match := opaque.FindIndex(data)
	if match == nil {
		return false
	}
	if string(data[match[0]:match[1]]) != ".include" || opaque.Match(data[match[1]:]) {
		return true
	}
	before := data[:match[0]]
	if bytes.Contains(before, []byte(`R"`)) || bytes.Contains(before, []byte("??/")) || bytes.Contains(before, []byte("R\\")) {
		return true
	}
	start := bytes.LastIndex(before, []byte("/*"))
	if start < 0 || !bytes.HasPrefix(before[start:], []byte("/*\n")) {
		return true
	}
	line := bytes.LastIndexByte(before[:start], '\n') + 1
	if len(bytes.Trim(before[line:start], " \t")) != 0 || (line > 0 && bytes.HasSuffix(bytes.TrimRight(before[:line-1], " \t\r\v\f"), []byte("\\"))) {
		return true
	}
	body := before[start+2:]
	return bytes.Contains(body, []byte("*/")) || bytes.ContainsAny(body, "\\\r")
}

func inspect(data []byte) fact {
	var f fact
	f.clock, f.mtime = clock.Match(data), mtime.Match(data)
	f.once = once.Match(data)
	f.hidden = bytes.Contains(data, []byte("date-time")) || bytes.Contains(data, []byte("-Weverything"))
	f.unsure = opaqueInput(data)
	for _, m := range query.FindAllSubmatchIndex(data, -1) {
		before := data[lineStart(data, m[0]):m[0]]
		if commented(before) || definition.Match(before) {
			continue
		}
		var name string
		if m[4] >= 0 {
			name = string(data[m[4]:m[5]])
		}
		literal := name != "" && (name[0] == '<' || name[0] == '"')
		macro := wrapper.FindSubmatch(before)
		switch {
		case literal:
			f.tests = append(f.tests, name)
		case macro != nil && (len(macro[2]) != 0 || name == ""):
			f.wrappers = append(f.wrappers, string(macro[1]))
		case name != "" && m[3] != m[2]:
			f.computed = append(f.computed, name)
		case directive(before) && !mentioned.Match(before):
			f.unsure = true // for example a comment inside the query
		}
	}
	return f
}

// traceable checks macros from the command line like the text of a file.
func traceable(args []string) error {
	for i, arg := range args {
		value, ok := strings.CutPrefix(strings.TrimPrefix(arg, "-Wp,"), "-D")
		if ok && value == "" && i+1 < len(args) {
			value = args[i+1]
		}
		_, value, _ = strings.Cut(value, "=")
		if ok && (clock.MatchString(value) || mtime.MatchString(value) || strings.Contains(value, "__has_") ||
			strings.Contains(value, "date-time") || strings.Contains(value, "-Weverything") || opaque.MatchString(value)) {
			return errors.New("macro reads the clock or a file")
		}
	}
	return nil
}

// Planner caches per-build file contents, revalidating by metadata.
type Planner struct {
	mu    sync.Mutex
	facts map[string]fact
	// macros holds the results of uses by file and macro name.
	macros map[string]use
	// useRE and defineRE hold compiled patterns keyed by macro name.
	useRE, defineRE map[string]*regexp.Regexp
}

// compiled returns a cached pattern. The expression depends on the macro name,
// so each name is compiled once for this Planner.
func (pl *Planner) compiled(cache *map[string]*regexp.Regexp, name, expr string) *regexp.Regexp {
	pl.mu.Lock()
	if re := (*cache)[name]; re != nil {
		pl.mu.Unlock()
		return re
	}
	pl.mu.Unlock()
	re := regexp.MustCompile(expr)
	pl.mu.Lock()
	if *cache == nil {
		*cache = make(map[string]*regexp.Regexp)
	}
	if existing := (*cache)[name]; existing != nil {
		re = existing
	} else {
		(*cache)[name] = re
	}
	pl.mu.Unlock()
	return re
}

func (pl *Planner) fact(path string) (fact, error) {
	info, err := os.Stat(path)
	if err != nil {
		return fact{}, err
	}
	if !info.Mode().IsRegular() || info.Size() > 256<<20 {
		return fact{}, errIrregular
	}
	if privateInput(path) {
		return fact{}, errors.New("private compiler input")
	}
	stamp := store.StampOf(info)
	pl.mu.Lock()
	known, ok := pl.facts[path]
	pl.mu.Unlock()
	if ok && known.settled && known.stamp == stamp {
		return known, nil
	}
	read := time.Now()
	data, err := os.ReadFile(path)
	if err != nil {
		return fact{}, err
	}
	after, err := os.Stat(path)
	if err != nil || store.StampOf(after) != stamp {
		return fact{}, errors.New("compiler input changed during discovery")
	}
	f := inspect(data)
	f.stamp, f.settled = stamp, stamp.SettledAt(read)
	f.file = store.File{Path: strings.TrimPrefix(path, "/"), Hash: store.Sum(data), Size: int64(len(data)), Exec: info.Mode()&0111 != 0}
	pl.mu.Lock()
	if pl.facts == nil {
		pl.facts = make(map[string]fact)
	}
	pl.facts[path] = f
	pl.mu.Unlock()
	return f, nil
}

// tree records traversed dirs and symlinks so sandbox lookups match the host.
type tree struct {
	dirs  map[string]bool
	links map[string]string
}

var errMissing = errors.New("missing path")
var errIrregular = errors.New("compiler input is not a regular file")

// visit follows a path like the kernel does and returns the physical path.
func (t *tree) visit(path string) (string, error) {
	rest := strings.Split(path, "/")
	current := "/"
	for hops := 0; len(rest) > 0; {
		part := rest[0]
		rest = rest[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			current = filepath.Dir(current)
			continue
		}
		next := filepath.Join(current, part)
		if t.dirs[next] {
			current = next
			continue
		}
		target, linked := t.links[next]
		if !linked {
			info, err := os.Lstat(next)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
					return next, errMissing
				}
				return next, err
			}
			switch {
			case info.IsDir():
				if !absolute(next) {
					return next, errors.New("unsupported directory in a compiler search path")
				}
				t.dirs[next] = true
				current = next
				continue
			case info.Mode()&os.ModeSymlink == 0:
				if len(rest) != 0 {
					return next, errMissing
				}
				return next, nil
			}
			if target, err = os.Readlink(next); err != nil {
				return next, err
			}
			t.links[next] = target
		}
		if hops++; hops > 40 {
			return next, errors.New("too many symbolic links")
		}
		if filepath.IsAbs(target) {
			current = "/"
		}
		rest = append(strings.Split(target, "/"), rest...)
	}
	return current, nil
}

// dependencies splits the prerequisites of a single Make rule.
func dependencies(text string) ([]string, error) {
	text = strings.TrimSuffix(strings.ReplaceAll(text, "\\\n", " "), "\n")
	if strings.Contains(text, "\n") {
		return nil, errors.New("compiler reported C++ module dependencies")
	}
	var paths []string
	var path strings.Builder
	flush := func() {
		if path.Len() != 0 {
			paths = append(paths, path.String())
			path.Reset()
		}
	}
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch {
		case c == ' ':
			flush()
		case c == '\\' && i+1 < len(text) && (text[i+1] == ' ' || text[i+1] == '#'),
			c == '$' && i+1 < len(text) && text[i+1] == '$':
			i++
			path.WriteByte(text[i])
		default:
			path.WriteByte(c)
		}
	}
	flush()
	return paths, nil
}

type search struct{ quote, angle, duplicate []string }

func parseSearch(log string) (search, error) {
	var s search
	var list *[]string
	for line := range strings.SplitSeq(log, "\n") {
		switch {
		case strings.HasPrefix(line, `ignoring duplicate directory "`):
			s.duplicate = append(s.duplicate, strings.TrimSuffix(strings.TrimPrefix(line, `ignoring duplicate directory "`), `"`))
		case line == `#include "..." search starts here:`:
			list = &s.quote
		case line == `#include <...> search starts here:`:
			list = &s.angle
		case line == "End of search list.":
			return s, nil
		case list != nil && strings.HasPrefix(line, " "):
			*list = append(*list, line[1:])
		}
	}
	return s, errors.New("unrecognized GCC include search")
}

// GCC -H marks usable PCH files with ! and rejected candidates with x.
// A rejected candidate can change diagnostics or fail with -Werror=invalid-pch.
var gccPCH = regexp.MustCompile(`(?m)^\.*[!x] `)

// Plan lists all command inputs via local -M plus separate __has_include resolution.
func (pl *Planner) Plan(ctx context.Context, t *Tool, dir string, args, env []string, p Invocation) (Action, func() error, error) {
	if err := p.checkTarget(t.Bundle, args); err != nil {
		return Action{}, nil, err
	}
	a := Action{Dir: dir, ToolID: t.Key(), Args: args, Env: append(slices.Clone(env), "PWD="+dir)}
	if t.Clang {
		if p.noColor {
			a.Env = append(a.Env, "NO_COLOR=1")
		}
		digest, err := p.clangPlan(ctx, t.Exe, a)
		if err != nil {
			return a, nil, err
		}
		a.ClangPlan = digest
		p.scan = append(slices.Clone(p.scan), "--no-default-config")
	}
	if p.Native {
		n, err := t.native()
		if err != nil {
			return a, nil, err
		}
		a.Native = &n
	}
	// The scan list splits every -Wp group into its individual definitions.
	if err := traceable(p.scan); err != nil {
		return a, nil, err
	}
	started := time.Now()
	preprocess := func(options ...string) *exec.Cmd {
		cmd := compilerCommand(ctx, t.Exe, append(slices.Clone(p.scan), options...)...)
		cmd.Dir = dir
		for _, kv := range a.Env {
			if !strings.HasPrefix(kv, "LC_ALL=") {
				cmd.Env = append(cmd.Env, kv)
			}
		}
		return cmd
	}
	dated := slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "SOURCE_DATE_EPOCH=") })
	mode := []string{"-M"}
	if !t.Clang && p.Language != "assembler-with-cpp" {
		// Plain -M skips the PCH search, including files shadowing a header
		// in another directory. Trace the compiler's own search privately.
		mode = append(mode, "-fpch-preprocess", "-H")
	} else if t.Clang && !dated {
		// -M suppresses warnings. Check the exit code even for pasted clock
		// names or when the user's diagnostics omit the warning option.
		mode = []string{"-E", "-MD", "-o", os.DevNull, "-Wno-error", "-Werror=date-time", "-Wsystem-headers"}
	}
	cmd := preprocess(append(mode, "-MT", "gust-inputs", "-MF", "-", "-v")...)
	var output, log bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &log
	if err := cmd.Run(); err != nil {
		return a, nil, fmt.Errorf("%s dependency scan failed: %w: %.240s", t.compilerName(), err, log.String())
	}
	if !t.Clang && gccPCH.Match(log.Bytes()) {
		return a, nil, errors.New("GCC precompiled headers stay local")
	}
	text, ok := strings.CutPrefix(output.String(), "gust-inputs:")
	if !ok {
		return a, nil, errors.New("unrecognized GCC dependency output")
	}
	inputs, err := dependencies(text)
	if err != nil {
		return a, nil, err
	}
	lookup, err := parseSearch(log.String())
	if err != nil {
		return a, nil, err
	}
	tr := tree{dirs: make(map[string]bool), links: make(map[string]string)}
	at := func(path string) string {
		if filepath.IsAbs(path) {
			return path
		}
		return dir + "/" + path
	}
	facts := make(map[string]fact)
	add := func(path string) (fact, error) {
		real, err := tr.visit(at(path))
		if err != nil {
			return fact{}, fmt.Errorf("compiler input %.200s: %w", path, err)
		}
		if f, ok := facts[real]; ok {
			return f, nil
		}
		if !absolute(real) {
			return fact{}, errors.New("unsupported compiler input path")
		}
		f, err := pl.fact(real)
		if err != nil {
			return f, err
		}
		if changedDuringDiscovery(f.stamp, started) {
			return f, errors.New("compiler input changed during discovery")
		}
		facts[real] = f
		return f, nil
	}
	if _, err := tr.visit(dir); err != nil {
		return a, nil, errors.New("unavailable compiler working directory")
	}
	if t.Clang {
		// Clang rediscovers its C++ include directories from this marker.
		for line := range strings.SplitSeq(log.String(), "\n") {
			if gcc, ok := strings.CutPrefix(line, "Selected GCC installation: "); ok {
				if _, err := add(gcc + "/crtbegin.o"); err != nil {
					return a, nil, err
				}
				if p.code16 && strings.Contains(log.String(), "\nSelected multilib: 32;") {
					if _, err := add(gcc + "/32/crtbegin.o"); err != nil {
						return a, nil, err
					}
				}
				break
			}
		}
	}
	dirs := slices.Concat(lookup.quote, lookup.angle)
	for _, d := range slices.Concat(dirs, lookup.duplicate) {
		if _, err := tr.visit(at(d)); err != nil && !errors.Is(err, errMissing) {
			return a, nil, err
		}
	}
	var read []origin
	for _, path := range append(inputs, p.Extra...) {
		if strings.HasSuffix(path, ".gch") {
			return a, nil, fmt.Errorf("%s precompiled headers stay local", t.compilerName())
		}
		f, err := add(path)
		if err != nil {
			return a, nil, err
		}
		if f.unsure {
			return a, nil, fmt.Errorf("%s reads files that %s does not report", filepath.Base(path), t.compilerName())
		}
		// A pragma can silence -Werror=date-time even for clock names
		// constructed by token pasting, with no literal macro in any input.
		if t.Clang && !dated && f.hidden {
			return a, nil, errors.New("Clang clock diagnostic may be suppressed")
		}
		read = append(read, origin{filepath.Dir(at(path)), f})
	}
	if t.Clang && precompiled(at, dirs, slices.Concat(inputs, p.Extra)) {
		return a, nil, fmt.Errorf("%s precompiled headers stay local", t.compilerName())
	}
	clockLiteral := slices.ContainsFunc(read, func(o origin) bool { return o.mtime || o.clock && !dated })
	hiddenClock := slices.ContainsFunc(read, func(o origin) bool { return o.hidden })
	// GCC token pasting can expand __TIME__ or __TIMESTAMP__ with no literal
	// name in any input. Ask -Wdate-time even when the source scan is clean.
	if t.Clang {
		if clockLiteral && (hiddenClock || readsClock(preprocess, args, dated)) {
			return a, nil, errors.New("source uses the clock")
		}
	} else if clockLiteral && hiddenClock || readsClock(preprocess, args, dated) {
		return a, nil, errors.New("source uses the clock")
	}
	if err := pl.queries(args, dirs, read, add); err != nil {
		return a, nil, err
	}
	// GCC #pragma once deduplicates equal files only with matching mtimes; sandbox equalizes them.
	byHash := make(map[string]fact)
	for _, f := range facts {
		if prev, ok := byHash[f.file.Hash]; ok && f.once && (t.Clang || prev.stamp.Modified != f.stamp.Modified) {
			// Identical worker inputs may share an inode. Clang uses that
			// identity even when both client headers have the same timestamp.
			return a, nil, errors.New("ambiguous identical headers with #pragma once")
		}
		byHash[f.file.Hash] = f
	}
	for _, path := range p.outputs() {
		parent, err := tr.visit(filepath.Dir(path))
		if err != nil {
			return a, nil, errors.New("missing compiler output directory")
		}
		if info, err := os.Lstat(filepath.Join(parent, filepath.Base(path))); err == nil && !info.Mode().IsRegular() {
			return a, nil, errors.New("compiler output is not a regular file")
		}
	}
	for d := range tr.dirs {
		a.Dirs = append(a.Dirs, d)
	}
	slices.Sort(a.Dirs)
	for path, target := range tr.links {
		a.Links = append(a.Links, Link{path, target})
	}
	slices.SortFunc(a.Links, func(a, b Link) int { return strings.Compare(a.Path, b.Path) })
	for _, f := range facts {
		a.Files = append(a.Files, f.file)
	}
	slices.SortFunc(a.Files, func(a, b store.File) int { return strings.Compare(a.Path, b.Path) })
	if _, err := a.Validate(t.Bundle); err != nil {
		return a, nil, err
	}
	check := func() error {
		for path, f := range facts {
			info, err := os.Stat(path)
			if err != nil || store.StampOf(info) != f.stamp {
				return errors.New("compiler input changed while processing the job")
			}
			if !f.settled {
				now, err := store.Describe(path, f.file.Path)
				if err != nil || now != f.file {
					return errors.New("compiler input changed while processing the job")
				}
			}
		}
		return t.Verify()
	}
	return a, check, nil
}

// changedDuringDiscovery reports whether stamp cannot prove the file was
// already unchanged when discovery started. A whole-second clock can record a
// write after start in the same second, or hide a write for Settled.
func changedDuringDiscovery(stamp store.Stamp, started time.Time) bool {
	if stamp.Change >= started.UnixNano() {
		return true
	}
	if stamp.Change%int64(time.Second) != 0 {
		return false
	}
	return !time.Unix(0, stamp.Change).Add(store.Settled).Before(started)
}

// precompiled finds sibling or search-dir .gch files for Clang.
func precompiled(at func(string) string, dirs, headers []string) bool {
	exists := func(path string) bool { _, err := os.Stat(path + ".gch"); return err == nil }
	var own []string // Nobody puts one into the system's directories.
	for _, d := range dirs {
		if d = filepath.Clean(at(d)); !within(d, "/usr") {
			own = append(own, d)
		}
	}
	for _, header := range headers {
		path := filepath.Clean(at(header))
		if !within(path, "/usr") && exists(path) {
			return true
		}
		for _, d := range dirs {
			name, err := filepath.Rel(filepath.Clean(at(d)), path)
			if err != nil || !filepath.IsLocal(name) {
				continue
			}
			for _, other := range own {
				if exists(filepath.Join(other, name)) {
					return true
				}
			}
		}
	}
	return false
}

// readsClock checks whether GCC actually expands a clock macro (not just mentions it).
func readsClock(preprocess func(...string) *exec.Cmd, scan []string, dated bool) bool {
	if slices.Contains(scan, "-w") {
		return true // It hides the answer.
	}
	cmd := preprocess("-E", "-o", os.DevNull, "-Wdate-time", "-Wsystem-headers", "-Wno-error", "-fdiagnostics-show-option")
	var log strings.Builder
	cmd.Stderr = &log
	if cmd.Run() != nil {
		return true
	}
	// The quotation marks around the name differ between GCC versions.
	return strings.Contains(log.String(), "__TIMESTAMP__") ||
		!dated && strings.Contains(log.String(), "[-Wdate-time]")
}

type origin struct {
	dir string
	fact
}

func (pl *Planner) definitionOf(name string) *regexp.Regexp {
	return pl.compiled(&pl.defineRE, name, `(?m)^[ \t]*#[ \t]*define[ \t]+`+name+`[ \t]+(<[^>\n]+>|"[^"\n]+")`)
}

// queries resolves existence queries across all search dirs (active branch unknown).
func (pl *Planner) queries(args, dirs []string, read []origin, add func(string) (fact, error)) error {
	var wrappers []string
	known := make(map[string]bool)
	wrap := func(names []string) {
		for _, w := range names {
			if !known[w] {
				known[w] = true
				wrappers = append(wrappers, w)
			}
		}
	}
	for _, o := range read {
		wrap(o.wrappers)
	}
	computed := make(map[string]bool)
	type test struct{ dir, name string }
	tests := make(map[test]bool)
	note := func(o origin, name string) {
		switch name[0] {
		case '<':
			tests[test{"", name[1 : len(name)-1]}] = true
		case '"':
			tests[test{o.dir, name[1 : len(name)-1]}] = true
		default:
			computed[name] = true
		}
	}
	// One query pass can scan the same inputs for every wrapper and computed
	// name. Keep each file's bytes for this call only.
	bodies := make([][]byte, len(read))
	ready := make([]bool, len(read))
	body := func(i int) ([]byte, error) {
		if ready[i] {
			return bodies[i], nil
		}
		data, err := os.ReadFile("/" + read[i].file.Path)
		if err != nil {
			return nil, err
		}
		bodies[i], ready[i] = data, true
		return data, nil
	}
	for _, o := range read {
		for _, name := range slices.Concat(o.tests, o.computed) {
			note(o, name)
		}
	}
	for i := 0; i < len(wrappers); i++ { // The list grows inside.
		for j, o := range read {
			found, err := pl.uses(o, wrappers[i], func() ([]byte, error) { return body(j) })
			if err != nil {
				return err
			}
			for _, name := range found.names {
				note(o, name)
			}
			wrap(found.wrappers)
		}
	}
	for name := range computed {
		pattern, found := pl.definitionOf(name), false
		for i, o := range read {
			data, err := body(i)
			if err != nil {
				return err
			}
			for _, m := range pattern.FindAllSubmatch(data, -1) {
				note(o, string(m[1]))
				found = true
			}
		}
		for i, arg := range args {
			value, ok := strings.CutPrefix(arg, "-D"+name+"=")
			if !ok && arg == "-D" && i+1 < len(args) {
				value, ok = strings.CutPrefix(args[i+1], name+"=")
			}
			if ok && len(value) > 2 && (value[0] == '<' || value[0] == '"') {
				note(origin{}, value)
				found = true
			}
		}
		if !found {
			return fmt.Errorf("existence query for a computed name %.80s", name)
		}
	}
	bodies, ready = nil, nil
	for t := range tests {
		candidates := dirs
		if t.dir != "" {
			candidates = append([]string{t.dir}, dirs...)
		}
		if filepath.IsAbs(t.name) {
			candidates = []string{""}
		}
		for _, d := range candidates {
			path := t.name
			if d != "" {
				path = d + "/" + t.name
			}
			if _, err := add(path); err != nil && !errors.Is(err, errMissing) && !errors.Is(err, errIrregular) {
				return err
			}
		}
	}
	return nil
}

// use is what one file does with one macro around an existence query.
type use struct {
	names    []string
	wrappers []string // macros that pass their own parameter on
}

func (pl *Planner) uses(o origin, macro string, body func() ([]byte, error)) (use, error) {
	key := o.file.Path + "\x00" + o.file.Hash + "\x00" + macro
	pl.mu.Lock()
	found, ok := pl.macros[key]
	pl.mu.Unlock()
	if ok {
		return found, nil
	}
	data, err := body()
	if err != nil {
		return found, err
	}
	if bytes.Contains(data, []byte(macro)) {
		pattern := pl.compiled(&pl.useRE, macro, `\b`+macro+`\b[ \t]*(\(?)[ \t]*(<[^>\n]+>|"[^"\n]+"|[A-Za-z_][A-Za-z0-9_]*)?`)
		for _, m := range pattern.FindAllSubmatchIndex(data, -1) {
			before := data[lineStart(data, m[0]):m[0]]
			if commented(before) || definition.Match(before) {
				continue
			}
			var name string
			if m[4] >= 0 && m[3] != m[2] {
				name = string(data[m[4]:m[5]])
			}
			outer := wrapper.FindSubmatch(before)
			switch {
			case outer != nil && (name == "" || len(outer[2]) != 0 && name[0] != '<' && name[0] != '"'):
				found.wrappers = append(found.wrappers, string(outer[1]))
			case name != "":
				found.names = append(found.names, name)
			case directive(before) && !mentioned.Match(before):
				return found, errors.New("existence query in an unknown form")
			}
		}
	}
	pl.mu.Lock()
	if pl.macros == nil {
		pl.macros = make(map[string]use)
	}
	pl.macros[key] = found
	pl.mu.Unlock()
	return found, nil
}
