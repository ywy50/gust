package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// command is a fenced shell block or an inline `gust ...` command, in the
// order a reader meets it. Key names its place, so that editing the command
// keeps the expectation that belongs to it.
type command struct {
	key, text string
	block     bool
}

var (
	heading = regexp.MustCompile(`^#+ (.+)$`)
	inline  = regexp.MustCompile("`(gust [^`]+)`")
	assign  = regexp.MustCompile(`^[A-Z_]+=('[^']*'|\S*)\s+`)
)

// commands returns everything in a page that a reader could copy and run.
// An inline command that repeats an earlier one is listed once.
func commands(page string) []command {
	var found []command
	seen := map[string]bool{}
	section, fence, count := "", "", 0
	var body []string
	for line := range strings.SplitSeq(page, "\n") {
		if lang, ok := strings.CutPrefix(line, "```"); ok {
			if fence == "" {
				fence, body = "```"+lang, nil
				continue
			}
			if fence == "```sh" || fence == "```bash" {
				count++
				found = append(found, command{fmt.Sprintf("%s/%d", section, count), strings.Join(body, "\n"), true})
			}
			fence = ""
			continue
		}
		if fence != "" {
			body = append(body, line)
			continue
		}
		if m := heading.FindStringSubmatch(line); m != nil {
			section, count = m[1], 0
		}
		for _, m := range inline.FindAllStringSubmatch(line, -1) {
			if !seen[m[1]] {
				seen[m[1]] = true
				found = append(found, command{m[1], m[1], false})
			}
		}
	}
	return found
}

type described struct {
	Name string `json:"name"`
	Kind string `json:"output_kind"`
	Args []struct {
		Name string `json:"name"`
	} `json:"args"`
}

type schema struct {
	Global   []struct{ Name string } `json:"global_args"`
	Commands []described             `json:"commands"`
}

func parseSchema(data []byte) (schema, error) {
	var s schema
	err := json.Unmarshal(data, &s)
	if err == nil && len(s.Commands) == 0 {
		err = fmt.Errorf("gust schema lists no commands")
	}
	return s, err
}

// check compares a documented command with what the program says it accepts.
// It covers the commands that a walkthrough cannot run as well.
func (s schema) check(text string) error {
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSpace(line)
		for assign.MatchString(line) {
			line = assign.ReplaceAllString(line, "")
		}
		line, ok := strings.CutPrefix(line, "gust ")
		if !ok {
			continue
		}
		words := strings.Fields(line)
		for len(words) > 0 && strings.HasPrefix(words[0], "-") {
			name, _, _ := strings.Cut(words[0], "=")
			if !slices.ContainsFunc(s.Global, func(o struct{ Name string }) bool { return o.Name == name }) {
				return fmt.Errorf("gust has no global option %s", name)
			}
			words = words[1:]
		}
		if len(words) == 0 || words[0] == "…" {
			continue
		}
		if err := s.accepts(words); err != nil {
			return err
		}
	}
	return nil
}

func (s schema) accepts(words []string) error {
	// The help offers any installed shell, so the schema cannot list them.
	if words[0] == "bash" || words[0] == "zsh" {
		return nil
	}
	var match *described
	group := false
	path := strings.Join(words, " ") + " "
	for i, c := range s.Commands {
		if strings.HasPrefix(path, c.Name+" ") {
			match = &s.Commands[i]
		}
		group = group || strings.HasPrefix(c.Name, words[0]+" ")
	}
	if match == nil {
		if group && (len(words) == 1 || strings.HasPrefix(words[1], "-")) {
			return nil
		}
		return fmt.Errorf("gust has no command %q", strings.Join(words, " "))
	}
	if match.Kind == "opaque" {
		return nil
	}
	for _, word := range words {
		name, _, _ := strings.Cut(word, "=")
		if strings.HasPrefix(name, "--") && !slices.ContainsFunc(match.Args, func(a struct {
			Name string `json:"name"`
		}) bool {
			return a.Name == name
		}) {
			return fmt.Errorf("gust %s has no option %s", match.Name, name)
		}
	}
	return nil
}
