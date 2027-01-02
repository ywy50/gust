package gocompile

import (
	"encoding/json"
	"flag"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gust/internal/store"
)

// Settings comes from the selected driver. Only the target, experiments and
// validated reproducibility epoch enter the action.
type Settings struct {
	GOTOOLDIR, GOFLAGS, GOVERSION, GOOS, GOARCH, GOAMD64, GOEXPERIMENT string
	Epoch                                                              string
}

type Plan struct {
	Action         Action
	Local          []store.File
	Output, Header string
}

func privateInput(path string) bool {
	for part := range strings.SplitSeq(path, "/") {
		switch part {
		case ".git", ".hg", ".svn", ".ssh", ".aws", ".gnupg", ".netrc", ".npmrc", ".env",
			"id_rsa", "id_ed25519", "id_ecdsa", "id_ecdsa_sk", "id_dsa":
			return true
		}
		if strings.HasPrefix(part, ".env.") || strings.HasSuffix(part, ".pem") || strings.HasSuffix(part, ".key") {
			return true
		}
	}
	return false
}

func (p *Plan) add(path, name string) error {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || !filepath.IsAbs(path) || filepath.Clean(path) != path || privateInput(path) {
		return ErrLocal
	}
	f, err := store.Describe(path, name)
	if err != nil {
		return err
	}
	f.Exec = false
	p.Action.Files = append(p.Action.Files, f)
	f.Path = strings.TrimPrefix(path, "/")
	p.Local = append(p.Local, f)
	return nil
}

func (s Settings) Plan(exe, id string, args []string) (*Plan, error) {
	p := &Plan{}
	a := &p.Action
	a.ToolID, a.Tool = id, filepath.Base(exe)
	a.AMD64, a.Experiment, a.Epoch = s.GOAMD64, s.GOEXPERIMENT, s.Epoch
	if filepath.Dir(exe) != s.GOTOOLDIR || s.GOOS != "linux" || s.GOARCH != "amd64" || !version.MatchString(s.GOVERSION) {
		return nil, ErrLocal
	}
	flags := flag.NewFlagSet(a.Tool, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&p.Output, "o", "", "")
	flags.StringVar(&a.Package, "p", "", "")
	trim := flags.String("trimpath", "", "")
	var inc, defs []string
	var imports, embeds, abi string
	var complete, pack, nolocal bool
	switch a.Tool {
	case "compile":
		flags.StringVar(&a.Language, "lang", "", "")
		flags.StringVar(&a.GoVersion, "goversion", "", "")
		flags.StringVar(&a.BuildID, "buildid", "", "")
		flags.IntVar(&a.Concurrency, "c", 0, "")
		flags.StringVar(&imports, "importcfg", "", "")
		flags.StringVar(&embeds, "embedcfg", "", "")
		flags.StringVar(&abi, "symabis", "", "")
		flags.StringVar(&p.Header, "asmhdr", "", "")
		flags.BoolVar(&complete, "complete", false, "")
		flags.BoolVar(&pack, "pack", false, "")
		flags.BoolVar(&nolocal, "nolocalimports", false, "")
	case "asm":
		flags.BoolVar(&a.GenSymabis, "gensymabis", false, "")
		flags.Func("I", "", func(v string) error { inc = append(inc, filepath.Clean(v)); return nil })
		flags.Func("D", "", func(v string) error { defs = append(defs, v); return nil })
	default:
		return nil, ErrLocal
	}
	if flags.Parse(args) != nil || flags.NArg() == 0 {
		return nil, ErrLocal
	}
	mapping, tail, _ := strings.Cut(*trim, ";")
	src, to, _ := strings.Cut(mapping, "=>")
	work := filepath.Dir(p.Output)
	if !filepath.IsAbs(src) || !filepath.IsAbs(work) || tail != work+"=>" || !logical(to) {
		return nil, ErrLocal
	}
	a.Trim = to
	ext := ".go"
	if a.Tool == "asm" {
		ext = ".s"
		if len(inc) != 2 || inc[0] != work || !filepath.IsAbs(inc[1]) ||
			!slices.Equal(defs, []string{"GOOS_linux", "GOARCH_amd64", "GOAMD64_" + s.GOAMD64}) ||
			!a.GenSymabis && flags.NArg() != 1 {
			return nil, ErrLocal
		}
	} else {
		a.AssemblyHeader = p.Header != ""
		if !nolocal || !pack || complete == a.AssemblyHeader || a.GoVersion != s.GOVERSION || imports != filepath.Join(work, "importcfg") ||
			(a.AssemblyHeader && (p.Header != filepath.Join(work, "go_asm.h") || abi != filepath.Join(work, "symabis"))) ||
			(!a.AssemblyHeader && abi != "") {
			return nil, ErrLocal
		}
		if err := p.config(imports, embeds); err != nil {
			return nil, err
		}
		if a.AssemblyHeader {
			if err := p.add(abi, "symabis"); err != nil {
				return nil, err
			}
		}
	}
	headers := make(map[string]bool)
	for _, path := range flags.Args() {
		if filepath.Dir(path) != src || filepath.Ext(path) != ext {
			return nil, ErrLocal
		}
		if err := p.add(path, "src/"+filepath.Base(path)); err != nil {
			return nil, err
		}
		if a.Tool == "asm" {
			if err := p.includes(path, []string{src, work, inc[1]}, headers); err != nil {
				return nil, err
			}
		}
	}
	return p, a.Validate(id)
}

func (p *Plan) config(imports, embeds string) error {
	data, err := os.ReadFile(imports)
	if err != nil {
		return err
	}
	var config strings.Builder
	for line := range strings.SplitSeq(string(data), "\n") {
		if line == "" || line == "# import config" {
			continue
		}
		field, value, ok := strings.Cut(line, "=")
		kind, pkg, _ := strings.Cut(field, " ")
		if !ok || !logical(pkg) {
			return ErrLocal
		}
		if kind == "packagefile" {
			name := "exports/" + strconv.Itoa(len(p.Local))
			if err := p.add(value, name); err != nil {
				return err
			}
			value = "/" + name
		} else if kind != "importmap" || !logical(value) {
			return ErrLocal
		}
		config.WriteString(field + "=" + value + "\n")
	}
	p.Action.Imports = config.String()
	if embeds == "" {
		return nil
	}
	data, err = os.ReadFile(embeds)
	if err != nil {
		return err
	}
	var embed struct {
		Patterns map[string][]string
		Files    map[string]string
	}
	if json.Unmarshal(data, &embed) != nil || len(embed.Files) == 0 {
		return ErrLocal
	}
	for _, key := range slices.Sorted(maps.Keys(embed.Files)) {
		name := "embeds/" + strconv.Itoa(len(p.Local))
		if !logical(key) {
			return ErrLocal
		}
		if err := p.add(embed.Files[key], name); err != nil {
			return err
		}
		embed.Files[key] = "/" + name
	}
	data, _ = json.Marshal(embed)
	p.Action.Embeds = string(data)
	return nil
}

var include = regexp.MustCompile(`^#\s*include\s*"([a-zA-Z0-9_.-]+\.h)"\s*$`)

// The assembler opens a literal header in the package directory first, then
// the work and tool directories. Replanning rechecks shadowing as well.
func (p *Plan) includes(path string, dirs []string, seen map[string]bool) error {
	data, err := os.ReadFile(path)
	if err != nil || store.Sum(data) != p.Action.Files[len(p.Action.Files)-1].Hash {
		return ErrLocal
	}
	// A line inside a block comment, a raw string or a continued macro
	// can look like a literal include without being read by the assembler.
	if strings.Contains(string(data), "/*") || strings.ContainsAny(string(data), "\x60\\") {
		return ErrLocal
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		line, _, _ = strings.Cut(line, "//")
		line = strings.TrimSpace(line)
		if !strings.Contains(line, "#") || strings.HasPrefix(line, "#define ") && strings.Count(line, "#") == 1 {
			continue
		}
		match := include.FindStringSubmatch(line)
		if match == nil {
			return ErrLocal
		}
		name := match[1]
		if seen[name] {
			continue
		}
		seen[name] = true
		var header string
		for _, dir := range dirs {
			header = filepath.Join(dir, name)
			if _, err := os.Stat(header); !os.IsNotExist(err) {
				break
			}
		}
		if err := p.add(header, "headers/"+name); err != nil {
			return err
		}
		if err := p.includes(header, dirs, seen); err != nil {
			return err
		}
	}
	return nil
}
