package rustcompile

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"slices"
	"strings"

	"gust/internal/store"
)

// folder stands for the checkout in a shared key and its entry. Paths, rustc's
// dependency files and its messages never contain this byte.
const folder = "\x00"

// plainFolder has the same spelling in a path, a dependency file and JSON.
var plainFolder = regexp.MustCompile(`^[A-Za-z0-9/._+@,~-]+$`)

var errFolder = errors.New("an output contains the checkout's folder")

// pathArg is the part of an argument that holds a path.
type pathArg struct{ arg, start, end int }

// markPath records a path at the end of an argument.
func (p *Invocation) markPath(arg int, path string) {
	end := len(p.Args[arg])
	p.paths = append(p.paths, pathArg{arg, end - len(path), end})
}

// markRemap records the folder of a remap. Like rustc, it splits at the last
// equals sign.
func (p *Invocation) markRemap(arg int, value string) {
	from := value[:max(0, strings.LastIndex(value, "="))]
	start := len(p.Args[arg]) - len(value)
	p.paths = append(p.paths, pathArg{arg, start, start + len(from)})
	p.remaps = append(p.remaps, from)
}

// Shared finds a result of the same action in another checkout.
type Shared struct {
	Key    string
	action Action
	root   string
}

// Shared replaces the checkout's folder by a marker in the paths of an action.
// It reports false if that folder could reach an output in a way the key does
// not show. Everything that is not a known path stays literal in the key.
func (a Action) Shared(workspace string) (Shared, bool) {
	p, err := Parse(a.Args)
	if err != nil || p.Incremental() || p.isNativeLink() || !a.Local() {
		return Shared{}, false
	}
	root := ""
	remaps := make([]string, len(p.remaps))
	for i, from := range p.remaps {
		from = strings.TrimRight(from, "/")
		if !absolute(from) {
			return Shared{}, false
		}
		if (from == workspace || below(workspace, from)) && len(from) > len(root) {
			root = from
		}
		remaps[i] = from
	}
	if root == "" {
		root = workspace
	}
	if !absolute(root) || !plainFolder.MatchString(root) {
		return Shared{}, false
	}
	inside := func(path string) bool { return path == root || below(path, root) }
	// rustc applies the last matching remap. One for a folder above the checkout
	// would show the checkout's own name.
	named := func(path string) bool {
		last := ""
		for _, from := range remaps {
			if path == from || below(path, from) {
				last = from
			}
		}
		return inside(last)
	}
	for _, path := range slices.Concat([]string{a.Dir}, a.SourceFiles, a.PathDirs) {
		if inside(path) && !named(path) {
			return Shared{}, false
		}
	}

	hide := func(path string) string {
		if inside(path) {
			return folder + path[len(root):]
		}
		return path
	}
	hideAll := func(paths []string) []string {
		hidden := make([]string, len(paths))
		for i, path := range paths {
			hidden[i] = hide(path)
		}
		// The checkout's name must not decide the order.
		slices.Sort(hidden)
		return hidden
	}
	b := a
	b.Dir, b.PackageDir, b.GeneratedDir, b.WorkspaceDir = hide(a.Dir), hide(a.PackageDir), hide(a.GeneratedDir), hide(a.WorkspaceDir)
	b.SourceFiles, b.PathDirs = hideAll(a.SourceFiles), hideAll(a.PathDirs)
	b.Args = slices.Clone(a.Args)
	for _, at := range p.paths {
		arg := a.Args[at.arg]
		b.Args[at.arg] = arg[:at.start] + hide(arg[at.start:at.end]) + arg[at.end:]
	}
	b.Files = slices.Clone(a.Files)
	for i := range b.Files {
		b.Files[i].Path = hide("/" + b.Files[i].Path)
	}
	slices.SortFunc(b.Files, func(x, y store.File) int { return strings.Compare(x.Path, y.Path) })
	data, _ := json.Marshal(b)
	return Shared{Key: store.Sum(append([]byte("gust-rust-shared-v1\x00"), data...)), action: a, root: root}, true
}

// Pack prepares a verified result for the shared key. It fails if the folder
// appears anywhere except in the dependency file and the artifact messages.
func (s Shared) Pack(c *store.Store, result store.Result) (store.Result, error) {
	var reply Reply
	if err := json.Unmarshal(result.Reply, &reply); err != nil {
		return result, err
	}
	const artifact = `"artifact":"`
	stderr := bytes.ReplaceAll(reply.Stderr, []byte(artifact+s.root+"/"), []byte(artifact+folder+"/"))
	if bytes.Contains(reply.Stderr, []byte(folder)) || bytes.Contains(stderr, []byte(s.root)) ||
		bytes.Contains(reply.Stdout, []byte(folder)) || bytes.Contains(reply.Stdout, []byte(s.root)) {
		return result, errFolder
	}
	reply.Stderr = stderr
	var err error
	if result.Reply, err = json.Marshal(reply); err != nil {
		return result, err
	}
	result.Files = slices.Clone(result.Files)
	for i, f := range result.Files {
		// ponytail: reads whole libraries, search in chunks if their size matters
		data, err := os.ReadFile(c.Blob(f.Hash))
		if err != nil {
			return result, err
		}
		if !strings.HasSuffix(f.Path, ".d") {
			if bytes.Contains(data, []byte(s.root)) {
				return result, errFolder
			}
			continue
		}
		text, err := s.hideRules(string(data))
		if err != nil {
			return result, err
		}
		if result.Files[i], err = putText(c, f.Path, text); err != nil {
			return result, err
		}
	}
	return result, nil
}

// hideRules edits only paths. The values of variables are part of the key and
// stay as they are.
func (s Shared) hideRules(text string) (string, error) {
	if strings.Contains(text, folder) {
		return "", errFolder
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if strings.HasPrefix(line, "#") {
			continue
		}
		words := strings.Split(line, " ")
		for j, word := range words {
			if below(word, s.root) {
				words[j] = folder + word[len(s.root):]
			}
		}
		lines[i] = strings.Join(words, " ")
		if strings.Contains(lines[i], s.root) {
			return "", errFolder
		}
	}
	return strings.Join(lines, "\n"), nil
}

// Unpack gives the result as rustc would have named it in this checkout. The
// caller still checks it like any other result of the action.
func (s Shared) Unpack(c *store.Store, result store.Result) (store.Result, error) {
	var reply Reply
	if err := json.Unmarshal(result.Reply, &reply); err != nil {
		return result, err
	}
	reply.Stderr = bytes.ReplaceAll(reply.Stderr, []byte(folder), []byte(s.root))
	var err error
	if result.Reply, err = json.Marshal(reply); err != nil {
		return result, err
	}
	for i, f := range result.Files {
		if !strings.HasSuffix(f.Path, ".d") {
			continue
		}
		data, err := os.ReadFile(c.Blob(f.Hash))
		if err != nil {
			return result, err
		}
		if store.Sum(data) != f.Hash {
			return result, store.ErrContent
		}
		f, err := putText(c, f.Path, strings.ReplaceAll(string(data), folder, s.root))
		if err != nil {
			return result, err
		}
		if err := s.action.checkDependencies(c.Blob(f.Hash)); err != nil {
			return result, err
		}
		result.Files[i] = f
	}
	return result, nil
}

func putText(c *store.Store, name, text string) (store.File, error) {
	f := store.File{Path: name, Hash: store.Sum([]byte(text)), Size: int64(len(text))}
	return f, c.Put(f, strings.NewReader(text))
}
