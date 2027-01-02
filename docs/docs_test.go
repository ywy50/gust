// Package docs checks the navigation and structure used by Gust's handbook.
package docs

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

var link = regexp.MustCompile(`\]\(([^) ]+)\)`)
var title = regexp.MustCompile(`(?m)^#+ (.+)$`)
var punctuation = regexp.MustCompile("[^a-z0-9_ -]")
var frontMatter = map[string]*regexp.Regexp{
	"kind":     regexp.MustCompile(`(?m)^kind: [^\s]`),
	"topic":    regexp.MustCompile(`(?m)^topic: [^\s]`),
	"audience": regexp.MustCompile(`(?m)^audience: [^\s]`),
}

func withoutCode(text string) string {
	var out strings.Builder
	inCode := false
	for line := range strings.SplitSeq(text, "\n") {
		if strings.HasPrefix(line, "```") {
			inCode = !inCode
			continue
		}
		if !inCode {
			out.WriteString(line + "\n")
		}
	}
	return out.String()
}

func hasAnchor(data, name string) bool {
	text := withoutCode(data)
	if strings.Contains(text, `<a name="`+name+`"></a>`) {
		return true
	}
	for _, match := range title.FindAllStringSubmatch(text, -1) {
		s := punctuation.ReplaceAllString(strings.ToLower(match[1]), "")
		if strings.ReplaceAll(s, " ", "-") == name {
			return true
		}
	}
	return false
}

func TestProjectGuides(t *testing.T) {
	index := read(t, "guides/README.md")
	overview := read(t, "../README.md")
	guides, err := filepath.Glob("guides/*.md")
	if err != nil || len(guides) == 0 {
		t.Fatalf("finding project guides: %v", err)
	}
	for _, path := range guides {
		if filepath.Base(path) == "README.md" {
			continue
		}
		if !strings.Contains(index, "]("+filepath.Base(path)+")") || !strings.Contains(overview, "](docs/"+path+")") {
			t.Errorf("%s needs links from the project guides and the README", path)
		}
		page := withoutCode(read(t, path))
		if !strings.Contains(page, "](README.md#set-up-the-examples)") {
			t.Errorf("%s needs the matching source build and worker setup instructions", path)
		}
		for _, section := range []string{"kind: guide", "## In your project", "## Try the example", "## Verify the build", "## Limits"} {
			_, rest, ok := strings.Cut(page, "\n"+section+"\n")
			if !ok {
				t.Errorf("%s needs %q in template order", path, section)
				break
			}
			page = "\n" + rest
		}
	}
}

func TestHandbook(t *testing.T) {
	idx := read(t, "INDEX.md")
	pages := []string{"../AGENTS.md", "../README.md", "../CHANGELOG.md", "../RELEASES.md", "../CONTRIBUTING.md", "../SECURITY.md", "../skills/gust/SKILL.md", "../skills/gust/tools.md"}
	if err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".md") {
			return nil
		}
		pages = append(pages, path)
		if path != "INDEX.md" && !strings.Contains(idx, "]("+path+")") {
			t.Errorf("%s missing from docs/INDEX.md", path)
		}
		raw := read(t, path)
		parts := strings.SplitN(raw, "---\n", 3)
		if len(parts) != 3 || parts[0] != "" {
			t.Errorf("%s needs YAML front matter", path)
			return nil
		}
		for _, key := range []string{"kind", "topic", "audience"} {
			if !frontMatter[key].MatchString(parts[1]) {
				t.Errorf("%s needs %s", path, key)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, path := range pages {
		data := read(t, path)
		if strings.Count(data, "```")%2 != 0 {
			t.Errorf("%s has an unclosed fence", path)
		}
		for _, m := range link.FindAllStringSubmatch(withoutCode(data), -1) {
			target, anchor, _ := strings.Cut(m[1], "#")
			if strings.Contains(target, "://") || strings.HasPrefix(target, "mailto:") {
				continue
			}
			dst := path
			if target != "" {
				dst = filepath.Join(filepath.Dir(path), target)
			}
			st, err := os.Stat(dst)
			if err != nil {
				t.Errorf("%s: broken link to %s", path, m[1])
				continue
			}
			if anchor != "" && !st.IsDir() && strings.HasSuffix(dst, ".md") && !hasAnchor(read(t, dst), anchor) {
				t.Errorf("%s: missing heading in %s", path, m[1])
			}
		}
	}
}

// An agent loads the whole skill for every build. Details belong in tools.md.
func TestSkillLength(t *testing.T) {
	if n := len(strings.Fields(read(t, "../skills/gust/SKILL.md"))); n > 700 {
		t.Errorf("the agent skill has %d words, the limit is 700", n)
	}
}

func TestCopyableExamples(t *testing.T) {
	data := read(t, "../README.md")
	if !strings.HasPrefix(strings.SplitN(data, "\n## ", 2)[1], "Quick start\n") {
		t.Fatal("the first README section must be Quick start")
	}
	for i, block := range strings.Split(data, "```") {
		if i%2 == 0 {
			continue
		}
		for line := range strings.SplitSeq(block, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "#") {
				t.Errorf("comment in command block: %s", line)
			}
		}
	}
}

// A new session starts at AGENTS.md. Check the links from that entry point
// to the executable verification procedures as well as the plan itself.
func TestContributorEntryPoints(t *testing.T) {
	for _, tc := range []struct {
		page string
		want []string
	}{
		{"../AGENTS.md", []string{
			"docs/brief.md", "docs/cookbook/development.md", "skills/gust/SKILL.md",
			"docs/roadmaps/plan.md", "docs/decisions/0002-implementation.md",
			"docs/cookbook/headless.md", "docs/cookbook/verification.md", "docs/cookbook/fleet.md",
			"#reusable-tools-first", "#deterministic-automation-is-the-default", "RELEASES.md",
		}},
		{"roadmaps/plan.md", []string{
			"../brief.md", "../../AGENTS.md", "../../AGENTS.md#reusable-tools-first",
			"../../AGENTS.md#deterministic-automation-is-the-default",
			"../cookbook/headless.md", "../cookbook/fleet.md", "../cookbook/traditional.md", "../../RELEASES.md",
		}},
	} {
		targets := map[string]bool{}
		for _, match := range link.FindAllStringSubmatch(withoutCode(read(t, tc.page)), -1) {
			targets[match[1]] = true
		}
		for _, target := range tc.want {
			if !targets[target] {
				t.Errorf("%s must link to %s", tc.page, target)
			}
		}
	}
	instructions := read(t, "../AGENTS.md")
	makefile := read(t, "../Makefile")
	for _, name := range []string{"check", "smoke", "enginecheck", "shimcheck", "traditional-smoke", "distcccheck"} {
		if !strings.Contains(instructions, "`make "+name+"`") ||
			!strings.Contains(makefile, "\n"+name+":") {
			t.Errorf("missing documented verification target make %s", name)
		}
	}
}

func TestRoadmapHasEvidence(t *testing.T) {
	plan := read(t, "roadmaps/plan.md")
	re := regexp.MustCompile(`^- \[([ x])\] \*\*([^*]+)\*\*\. .+`)
	seen := map[string]bool{}
	for line := range strings.SplitSeq(plan, "\n") {
		if !strings.HasPrefix(line, "- [") {
			continue
		}
		m := re.FindStringSubmatch(line)
		if m == nil {
			t.Errorf("invalid task line %q", line)
			continue
		}
		if seen[m[2]] {
			t.Errorf("duplicate task %q", m[2])
		}
		seen[m[2]] = true
		if m[1] == "x" && !link.MatchString(line) {
			t.Errorf("completed task %q has no evidence link", m[2])
		}
	}
	for _, key := range []string{"Zig first", "Go 1.27", "SIMD", "Cross-build connections", "Install and update", "Release checks"} {
		if !seen[key] {
			t.Errorf("missing acceptance check for %q", key)
		}
	}
}

func mustMatch(t *testing.T, text, pattern string) []string {
	t.Helper()
	var found []string
	for _, m := range regexp.MustCompile(pattern).FindAllStringSubmatch(text, -1) {
		found = append(found, m[1])
	}
	if len(found) == 0 {
		t.Fatalf("nothing matches %s. Update this check along with the code", pattern)
	}
	return found
}

// Compare the handbook with the program so that a new command, setting,
// trace event, Make target or package cannot ship without documentation.
func TestDocumentationCoverage(t *testing.T) {
	app := read(t, "../internal/app/app.go")
	source := ""
	if err := filepath.WalkDir("../internal", func(path string, d fs.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") {
			source += read(t, path)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	cli, config := read(t, "contracts/cli.md"), read(t, "contracts/configuration.md")
	skill, guide := read(t, "../skills/gust/SKILL.md"), read(t, "cookbook/development.md")
	help := strings.SplitN(app, "`", 3)[1]

	for _, name := range mustMatch(t, help, `(?m)^  gust (?:\[options\] )?((?:\./)?[a-z][a-z0-9+-]*)`) {
		if name != "compiler" && name != "shell" && !strings.Contains(cli, "`gust "+name) {
			t.Errorf("gust %s is missing from contracts/cli.md", name)
		}
	}
	for _, flag := range mustMatch(t, help, `(?m)^  (?:-[a-z], |    )(--[a-z-]+)`) {
		if !strings.Contains(cli+read(t, "cookbook/update.md"), flag) {
			t.Errorf("%s is missing from the command reference", flag)
		}
	}
	for _, name := range mustMatch(t, source, `"(GUST_[A-Z_]+)=?"`) {
		if strings.HasPrefix(name, "GUST_INTERNAL_") || name == "GUST_" {
			continue
		}
		if !strings.Contains(config, "`"+name+"`") || !strings.Contains(help, "  "+name+" ") {
			t.Errorf("%s must appear in contracts/configuration.md and gust --help", name)
		}
	}
	events := mustMatch(t, app+read(t, "../internal/app/trace.go"), `(?:Event: |b\.record\(start, )"([a-z]+)"`)
	for _, name := range events {
		if !strings.Contains(cli, "| `"+name+"` |") || !strings.Contains(skill, "| `"+name+"` |") {
			t.Errorf("trace event %s must appear in contracts/cli.md and the agent skill", name)
		}
	}
	for _, name := range mustMatch(t, read(t, "../Makefile"), `(?m)^([a-z][a-z-]*):`) {
		if !strings.Contains(guide, "| `make "+name+"` |") {
			t.Errorf("make %s is missing from cookbook/development.md", name)
		}
	}
	dirs, err := os.ReadDir("../internal")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range dirs {
		if d.IsDir() && !strings.Contains(guide, "`internal/"+d.Name()+"`") {
			t.Errorf("internal/%s is missing from the code map", d.Name())
		}
	}
}

// The plan has to say which release each open task belongs to, and a design
// must not claim a status that the index contradicts.
func TestPlanAndDesignsAgree(t *testing.T) {
	plan, idx := read(t, "roadmaps/plan.md"), read(t, "INDEX.md")
	milestones := strings.SplitN(strings.SplitN(plan, "## Milestones", 2)[1], "### Next steps", 2)[0]
	for _, name := range mustMatch(t, plan, `(?m)^- \[ \] \*\*([^*]+)\*\*`) {
		if !strings.Contains(milestones, "**"+name+"**") {
			t.Errorf("open task %q belongs to no milestone", name)
		}
	}
	files, err := filepath.Glob("designs/*.md")
	if err != nil || len(files) == 0 {
		t.Fatal("no designs", err)
	}
	statusLine := regexp.MustCompile(`(?m)^status: (planned|in progress|implemented)$`)
	for _, path := range files {
		matched := statusLine.FindAllStringSubmatch(read(t, path), -1)
		if len(matched) == 0 {
			t.Fatalf("nothing matches %s. Update this check along with the code", `(?m)^status: (planned|in progress|implemented)$`)
		}
		status := matched[0][1]
		label := strings.ToUpper(status[:1]) + status[1:]
		if !strings.Contains(idx, "]("+path+") | "+label+" |") {
			t.Errorf("%s is %s, but docs/INDEX.md disagrees", path, status)
		}
		data := read(t, path)
		for _, name := range []string{"Goal", "Current behavior", "Design", "Settings", "Failure handling", "Implementation steps", "Checks", "Measurement", "Out of scope"} {
			if status != "implemented" && !strings.Contains(data, "\n## "+name+"\n") {
				t.Errorf("%s needs a section called %s", path, name)
			}
		}
		if !strings.Contains(plan, "../"+path) {
			t.Errorf("%s is missing from the plan", path)
		}
	}
}
