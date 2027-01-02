package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"regexp"
	"slices"
	"strings"
)

// gaps are the known differences from CLI Spec 0.3, a candidate that asks
// tools not to claim it yet. docs/research/cli-standards.md explains each one.
// A new difference and a closed one both fail the walkthrough.
var gaps = []string{
	"no clispec version field",
	"no media_type on opaque commands",
	"no cardinality on data commands",
	"items of an array are a list, not an object",
	"no output description for schema",
	"--json is a switch, not a format with the default auto",
	"exit status 1 means both an error and a reported problem",
	"non_idempotent data commands name no idempotency key",
}

type field struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Optional bool   `json:"optional"`
	Items    any    `json:"items"`
}

type document struct {
	Clispec string `json:"clispec"`
	Output  map[string]string
	Global  []struct{ Name string } `json:"global_args"`
	Errors  []struct {
		Kind string
		Exit int `json:"exit_code"`
	}
	Commands []struct {
		Name, Effects string
		Kind          string `json:"output_kind"`
		Media         string `json:"media_type"`
		Cardinality   string
		Key           string  `json:"idempotency_key_arg"`
		Fields        []field `json:"output_fields"`
		Errors        []string
		Args          []struct {
			Name, Type string
			Required   bool
		}
	}
}

// differences applies the rules that a schema document alone can break.
func (d document) differences() (found map[string]bool, err error) {
	found = map[string]bool{}
	note := func(missing bool, gap string) {
		if missing {
			found[gap] = true
		}
	}
	kinds, names := map[string]int{}, map[string]bool{}
	for _, e := range d.Errors {
		if _, ok := kinds[e.Kind]; ok || e.Kind == "" || e.Exit == 0 {
			return nil, fmt.Errorf("invalid or repeated error kind %q", e.Kind)
		}
		kinds[e.Kind] = e.Exit
		// Gust documents exit status 1 for a healthy command that found a
		// problem, such as gust doctor.
		note(e.Exit == 1, "exit status 1 means both an error and a reported problem")
	}
	if d.Output["tty"] == "" || d.Output["piped"] == "" {
		return nil, errors.New("the schema does not declare its default output")
	}
	note(d.Clispec != "0.3", "no clispec version field")
	for _, c := range d.Commands {
		if names[c.Name] || c.Name == "" {
			return nil, fmt.Errorf("invalid or repeated command %q", c.Name)
		}
		names[c.Name] = true
		if !slices.Contains([]string{"read_only", "idempotent", "non_idempotent"}, c.Effects) {
			return nil, fmt.Errorf("%s declares effects %q", c.Name, c.Effects)
		}
		for _, kind := range c.Errors {
			if kinds[kind] == 0 {
				return nil, fmt.Errorf("%s names the undeclared error %q", c.Name, kind)
			}
		}
		if c.Kind == "opaque" {
			note(c.Media == "", "no media_type on opaque commands")
			continue
		}
		if c.Kind != "data" {
			return nil, fmt.Errorf("%s declares output %q", c.Name, c.Kind)
		}
		note(c.Cardinality == "", "no cardinality on data commands")
		note(len(c.Fields) == 0, "no output description for "+c.Name)
		note(c.Effects == "non_idempotent" && c.Key == "", "non_idempotent data commands name no idempotency key")
		for _, f := range c.Fields {
			if _, ok := f.Items.(map[string]any); f.Type == "array" && !ok {
				found["items of an array are a list, not an object"] = true
			}
		}
		for _, a := range c.Args {
			note(a.Name == "--json" && a.Type == "boolean", "--json is a switch, not a format with the default auto")
		}
	}
	return found, nil
}

var ansi = regexp.MustCompile(`\x1b\[`)

// clispec checks the installed program against the parts of the CLI Spec that
// a program can observe.
func (w *walk) clispec() error {
	// The schema needs no settings, no home and no network.
	r, err := w.bash(w.project, `/usr/bin/env -i "$(command -v gust)" schema`)
	if err != nil {
		return fmt.Errorf("gust schema in an empty environment: %w", err)
	}
	var d document
	if err := json.Unmarshal([]byte(r.stdout), &d); err != nil {
		return err
	}
	found, err := d.differences()
	if err != nil {
		return err
	}
	if got, want := slices.Sorted(maps.Keys(found)), slices.Sorted(slices.Values(gaps)); !slices.Equal(got, want) {
		return fmt.Errorf("the differences from the CLI Spec changed, update clispec.go and docs/research/cli-standards.md\nfound    %q\nrecorded %q", got, want)
	}
	usageExit := 0
	for _, e := range d.Errors {
		if e.Kind == "usage" {
			usageExit = e.Exit
		}
	}
	for _, c := range d.Commands {
		if c.Kind != "data" || !slices.ContainsFunc(c.Args, func(a struct {
			Name, Type string
			Required   bool
		}) bool {
			return a.Name == "--json"
		}) {
			continue
		}
		r, err := w.bash(w.project, "gust "+c.Name+" --no-such-option --json </dev/null")
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != usageExit || r.stdout != "" {
			return fmt.Errorf("gust %s must refuse an unknown option with status %d and no output: %v", c.Name, usageExit, err)
		}
		lines := strings.Split(strings.TrimSuffix(r.stderr, "\n"), "\n")
		var failure struct {
			Error struct{ Kind, Message string }
		}
		if json.Unmarshal([]byte(lines[len(lines)-1]), &failure) != nil || failure.Error.Kind != "usage" || failure.Error.Message == "" {
			return fmt.Errorf("gust %s must end stderr with one error object:\n%s", c.Name, r.stderr)
		}
		if c.Effects != "read_only" {
			continue
		}
		text, err := w.bash(w.project, "gust "+c.Name+" </dev/null")
		if err != nil {
			return err
		}
		if text.stdout == "" || ansi.MatchString(text.stdout+text.stderr) {
			return fmt.Errorf("gust %s must print plain text on stdout when piped", c.Name)
		}
		data, err := w.bash(w.project, "gust "+c.Name+" --json </dev/null")
		if err != nil {
			return err
		}
		var object map[string]any
		if err := json.Unmarshal([]byte(data.stdout), &object); err != nil {
			return fmt.Errorf("gust %s --json: %w", c.Name, err)
		}
		for _, f := range c.Fields {
			if _, ok := object[f.Name]; !ok && !f.Optional {
				return fmt.Errorf("gust %s --json lacks %s", c.Name, f.Name)
			}
			delete(object, f.Name)
		}
		if len(object) != 0 {
			return fmt.Errorf("gust %s --json prints undescribed fields %v", c.Name, slices.Sorted(maps.Keys(object)))
		}
	}
	fmt.Printf("  ok   CLI Spec behavior, %d recorded differences\n", len(gaps))
	return nil
}
