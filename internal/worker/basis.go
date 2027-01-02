package worker

import (
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"gust/internal/rustcompile"
	"gust/internal/store"
	"gust/internal/zig"
)

const (
	maxBasisEntries = 256
	maxBasisHints   = 40
	maxReplyHints   = 8
	prefixBytes     = 8
	replyBasisExt   = ".reply"
)

type basisEntry struct {
	Hash    string `json:"h"`
	Size    int64  `json:"s"`
	Command string `json:"c"`
	Name    string `json:"n"`
	Target  string `json:"t"`
	Opt     string `json:"o"`
	Ext     string `json:"e"`
}

type actionMeta struct {
	Command string
	Name    string
	Target  string
	Opt     string
}

func extractActionMeta(action any) actionMeta {
	switch a := action.(type) {
	case resultRequest:
		return extractZigMeta(a.action)
	case zig.Action:
		return extractZigMeta(a)
	case zigRequest:
		return extractZigMeta(a.Action)
	case rustcompile.Action:
		return extractRustMeta(a)
	default:
		return actionMeta{}
	}
}

func extractZigMeta(a zig.Action) actionMeta {
	var m actionMeta
	if len(a.Args) > 0 {
		m.Command = a.Args[0]
	}
	for i := 1; i < len(a.Args); i++ {
		arg := a.Args[i]
		switch arg {
		case "--name":
			if i+1 < len(a.Args) {
				m.Name = a.Args[i+1]
				i++
			}
		case "-target":
			if i+1 < len(a.Args) {
				m.Target = a.Args[i+1]
				i++
			}
		case "-O":
			if i+1 < len(a.Args) {
				m.Opt = a.Args[i+1]
				i++
			}
		default:
			if opt, ok := strings.CutPrefix(arg, "-O"); ok && opt != "" {
				m.Opt = strings.ToLower(opt)
			} else if strings.HasPrefix(arg, "-M") && m.Name == "" {
				if name, _, ok := strings.Cut(strings.TrimPrefix(arg, "-M"), "="); ok {
					m.Name = name
				}
			} else if !strings.HasPrefix(arg, "-") && strings.HasSuffix(arg, ".zig") && m.Name == "" {
				m.Name = strings.TrimSuffix(filepath.Base(arg), ".zig")
			}
		}
	}
	return m
}

func extractRustMeta(a rustcompile.Action) actionMeta {
	m := actionMeta{Command: "rustc"}
	for i := 0; i < len(a.Args); i++ {
		arg := a.Args[i]
		switch arg {
		case "--crate-name":
			if i+1 < len(a.Args) {
				m.Name = a.Args[i+1]
				i++
			}
		case "--target":
			if i+1 < len(a.Args) {
				m.Target = a.Args[i+1]
				i++
			}
		case "-C":
			if i+1 < len(a.Args) {
				if opt, ok := strings.CutPrefix(a.Args[i+1], "opt-level="); ok {
					m.Opt = opt
				}
				i++
			}
		default:
			if opt, ok := strings.CutPrefix(arg, "-Copt-level="); ok {
				m.Opt = opt
			}
		}
	}
	return m
}

type basisStore struct {
	mu      sync.Mutex
	path    string
	loaded  bool
	entries []basisEntry // most recent first
}

var basisStores sync.Map // map[string]*basisStore

func basisFor(s *store.Store) *basisStore {
	if v, ok := basisStores.Load(s.Dir); ok {
		return v.(*basisStore)
	}
	bs := &basisStore{path: filepath.Join(s.Dir, "basis.json")}
	actual, _ := basisStores.LoadOrStore(s.Dir, bs)
	return actual.(*basisStore)
}

func (b *basisStore) loadLocked() {
	if b.loaded {
		return
	}
	b.loaded = true
	data, err := os.ReadFile(b.path)
	if err != nil {
		return
	}
	var entries []basisEntry
	if json.Unmarshal(data, &entries) != nil {
		return
	}
	for _, e := range entries {
		if store.ValidHash(e.Hash) && e.Size > 0 {
			b.entries = append(b.entries, e)
		}
		if len(b.entries) >= maxBasisEntries {
			break
		}
	}
}

func (b *basisStore) record(meta actionMeta, files []store.File) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.loadLocked()
	changed := false
	for _, f := range files {
		if f.Size <= 0 || !store.ValidHash(f.Hash) {
			continue
		}
		entry := basisEntry{
			Hash:    f.Hash,
			Size:    f.Size,
			Command: meta.Command,
			Name:    meta.Name,
			Target:  meta.Target,
			Opt:     meta.Opt,
			Ext:     filepath.Ext(f.Path),
		}
		b.entries = slices.DeleteFunc(b.entries, func(e basisEntry) bool { return e.Hash == f.Hash })
		b.entries = append([]basisEntry{entry}, b.entries...)
		changed = true
	}
	if !changed {
		return
	}
	if len(b.entries) > maxBasisEntries {
		b.entries = b.entries[:maxBasisEntries]
	}
	payload, err := json.Marshal(b.entries)
	if err != nil {
		return
	}
	_ = store.Atomic(b.path, 0600, func(w io.Writer) error {
		_, err := w.Write(payload)
		return err
	})
}

func (b *basisStore) candidates(s *store.Store, meta actionMeta, want []store.File, limit int) ([]byte, map[string]store.File) {
	wantExts := make(map[string]bool, len(want))
	var maxWantSize int64
	for _, f := range want {
		wantExts[filepath.Ext(f.Path)] = true
		if f.Size > maxWantSize {
			maxWantSize = f.Size
		}
	}

	b.mu.Lock()
	b.loadLocked()
	snapshot := slices.Clone(b.entries)
	b.mu.Unlock()

	type scored struct {
		entry basisEntry
		score int
		rec   int
	}
	var list []scored
	for i, e := range snapshot {
		if wantExts[replyBasisExt] != (e.Ext == replyBasisExt) {
			continue
		}
		f := store.File{Path: "basis", Hash: e.Hash, Size: e.Size}
		if !s.Has(f) {
			continue
		}
		sc := 0
		if wantExts[e.Ext] {
			sc += 40
		}
		if e.Target != "" && e.Target == meta.Target {
			sc += 120
		}
		if e.Opt != "" && e.Opt == meta.Opt {
			sc += 80
		}
		if e.Command != "" && e.Command == meta.Command {
			sc += 160
		}
		if e.Name != "" && e.Name == meta.Name && e.Command == meta.Command && e.Target == meta.Target {
			sc += 600
		}
		if maxWantSize > 0 && e.Size*4 >= maxWantSize && e.Size <= maxWantSize*4 {
			sc += 30
		}
		list = append(list, scored{entry: e, score: sc, rec: i})
	}
	slices.SortFunc(list, func(x, y scored) int {
		if x.score != y.score {
			return y.score - x.score
		}
		return x.rec - y.rec
	})
	if len(list) > limit {
		list = list[:limit]
	}

	packed := make([]byte, 0, len(list)*prefixBytes)
	allowed := make(map[string]store.File, len(list))
	for _, item := range list {
		raw, err := hex.DecodeString(item.entry.Hash[:prefixBytes*2])
		if err != nil || len(raw) != prefixBytes {
			continue
		}
		packed = append(packed, raw...)
		allowed[item.entry.Hash] = store.File{Path: "basis", Hash: item.entry.Hash, Size: item.entry.Size}
	}
	return packed, allowed
}

// resolvePrefix finds a blob in store s whose 64-hex SHA-256 begins with the
// given 8-byte prefix, using the store's two-hex-character shard directory.
func resolvePrefix(s *store.Store, prefix []byte) (string, int64, bool) {
	if len(prefix) != prefixBytes {
		return "", 0, false
	}
	hexPrefix := hex.EncodeToString(prefix)
	dir := filepath.Join(s.Dir, "blobs", hexPrefix[:2])
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", 0, false
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, hexPrefix) || !store.ValidHash(name) {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		return name, info.Size(), true
	}
	return "", 0, false
}
