package zig

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// makerArgs is how many arguments runnerCommand puts before the user's own.
const makerArgs = 5

// WithJobs sets the job limit of a runner from Preflight for Zig 0.17.
func WithJobs(runner *exec.Cmd, flag string) {
	at := 1 + makerArgs
	if at < len(runner.Args) && strings.HasPrefix(runner.Args[at], "-j") {
		runner.Args[at] = flag
		return
	}
	runner.Args = slices.Insert(runner.Args, at, flag)
}

// Programs counts the steps of the requested build that start a program other
// than the compiler, such as tests and code generators. At most that many can
// run at once under any job limit. Zig configures the build for the answer and
// reuses that configuration for the build itself. What build.zig printed
// meanwhile goes to stderr if Zig will not run it again.
func (t Tool) Programs(ctx context.Context, runner *exec.Cmd, stderr io.Writer) (int, error) {
	if t.Version != "0.17.1" || len(runner.Args) < 1+makerArgs {
		return 0, errors.New("this Zig version does not describe its build graph")
	}
	args := runner.Args[1+makerArgs:]
	cmd := exec.CommandContext(ctx, runner.Path, slices.Concat(runner.Args[1:1+makerArgs], []string{"--print-configuration-path"}, args)...)
	cmd.Dir, cmd.Env = runner.Dir, runner.Env
	var out, log bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &log
	if err := cmd.Run(); err != nil {
		return 0, err // The build itself reports what is wrong.
	}
	path := strings.TrimSuffix(out.String(), "\n")
	if !filepath.IsAbs(path) {
		path = filepath.Join(runner.Dir, path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		_, _ = stderr.Write(log.Bytes())
		return 0, err
	}
	g, err := parseGraph(data)
	if err != nil || !g.poisoned {
		_, _ = stderr.Write(log.Bytes())
	}
	if err != nil {
		return 0, err
	}
	return g.programs(args)
}

// graph reads the configuration file of Zig 0.17.1, which is the memory of
// Configuration in lib/std/Build/Configuration.zig.
type graph struct {
	words    []uint32 // the header, without the strings that follow it
	names    []byte
	steps    []byte
	extra    []byte
	poisoned bool // Zig runs build.zig again for the next build
}

const (
	headerWords = 11
	stepWords   = 5
)

var errGraph = errors.New("unexpected Zig build configuration")

func word(data []byte, i uint64) (uint32, error) {
	if i >= uint64(len(data)/4) {
		return 0, errGraph
	}
	return binary.NativeEndian.Uint32(data[4*i:]), nil
}

func parseGraph(data []byte) (graph, error) {
	var g graph
	for i := range uint64(headerWords) {
		w, err := word(data, i)
		if err != nil {
			return g, err
		}
		g.words = append(g.words, w)
	}
	names, steps, extra := uint64(g.words[0]), 4*stepWords*uint64(g.words[1]), 4*uint64(g.words[7])
	body := data[4*headerWords:]
	// The tables between the steps and the extra data do not matter here.
	if names+steps+extra > uint64(len(body)) {
		return g, errGraph
	}
	g.names, g.steps, g.extra = body[:names], body[names:names+steps], body[uint64(len(body))-extra:]
	g.poisoned = g.words[10]&1 != 0
	return g, nil
}

// quiet lists the steps that only compile or handle files. Any other tag
// counts as a program. The numbers are Configuration.Step.Tag.
var quiet = map[uint32]bool{
	0:  true, // check_file
	1:  true, // compile
	2:  true, // config_header
	3:  true, // fail
	6:  true, // install_artifact
	7:  true, // install_dir
	8:  true, // install_file
	10: true, // options
	12: true, // top_level
	13: true, // translate_c
	14: true, // update_source_files
	15: true, // write_file
}

const topLevel = 12

// programs walks from the default step and every top-level step that args
// name. An option value that looks like a step only adds to the count.
func (g graph) programs(args []string) (int, error) {
	if i := slices.Index(args, "--"); i >= 0 {
		args = args[:i]
	}
	total := uint64(g.words[1])
	step := func(i uint64, field uint64) (uint32, error) { return word(g.steps, i*stepWords+field) }
	tag := func(i uint64) (uint32, error) {
		at, err := step(i, 4)
		if err != nil {
			return 0, err
		}
		flags, err := word(g.extra, uint64(at))
		return flags & 31, err
	}
	pending := []uint64{uint64(g.words[8])}
	for i := range total {
		kind, err := tag(i)
		if err != nil {
			return 0, err
		}
		if kind != topLevel {
			continue
		}
		at, err := step(i, 0)
		if err != nil || uint64(at) >= uint64(len(g.names)) {
			return 0, errGraph
		}
		name, _, ok := bytes.Cut(g.names[at:], []byte{0})
		if !ok {
			return 0, errGraph
		}
		if slices.Contains(args, string(name)) {
			pending = append(pending, i)
		}
	}
	seen := make([]bool, total)
	count := 0
	for len(pending) > 0 {
		i := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if i >= total {
			return 0, errGraph
		}
		if seen[i] {
			continue
		}
		seen[i] = true
		kind, err := tag(i)
		if err != nil {
			return 0, err
		}
		if !quiet[kind] {
			count++
		}
		at, err := step(i, 2)
		if err != nil {
			return 0, err
		}
		n, err := word(g.extra, uint64(at))
		if err != nil {
			return 0, err
		}
		for d := range uint64(n) {
			dep, err := word(g.extra, uint64(at)+1+d)
			if err != nil {
				return 0, err
			}
			pending = append(pending, uint64(dep))
		}
	}
	return count, nil
}
