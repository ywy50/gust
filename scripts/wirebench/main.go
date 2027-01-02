// Command wirebench verifies Protocol v9 wire reduction against an estimated
// earlier baseline (uncompressed JSON control, per-file gzip.BestSpeed, intermediate _zcu.o)
// on real Zig builds.
package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"debug/elf"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"gust/internal/delta"
	"gust/internal/fleet"
	"gust/internal/store"
	"gust/internal/worker"
	"gust/internal/zig"
)

const usage = `USAGE
  scripts/headless.sh go run ./scripts/wirebench [options]

OPTIONS
  --gust PATH        Packaged Gust executable (default bin/gust)
  --save-pairs DIR   Save verified debug and small outputs in a new directory
  --timeout TIME     Bound the entire run (default 10m)
  --json             Emit machine-readable JSON results

ENVIRONMENT
  GUST_ZIG           Select the installed Zig 0.17 or 0.16 compiler

EXAMPLES
  scripts/headless.sh go run ./scripts/wirebench
  scripts/headless.sh go run ./scripts/wirebench --json
`

type traceEvent struct {
	Event        string `json:"event"`
	Key          string `json:"key"`
	Command      string `json:"command"`
	Name         string `json:"name"`
	Worker       string `json:"worker"`
	Cached       bool   `json:"cached"`
	Sent         int64  `json:"sent_bytes"`
	Received     int64  `json:"received_bytes"`
	WireSent     int64  `json:"wire_sent_bytes"`
	WireReceived int64  `json:"wire_received_bytes"`
	Remote       int    `json:"remote"`
	Hits         int    `json:"hits"`
	Local        int    `json:"local"`
	Pass         int    `json:"pass"`
}

type scenario struct {
	Name         string  `json:"name"`
	RawBytes     int64   `json:"raw_bytes"`
	V1WireBytes  int64   `json:"v1_wire_bytes"`
	V2WireBytes  int64   `json:"v2_wire_bytes"`
	ReductionV1  float64 `json:"reduction_vs_v1_pct"`
	ReductionRaw float64 `json:"reduction_vs_raw_pct"`
	MinTarget    float64 `json:"min_target_pct"`
	Passed       bool    `json:"passed"`
}

func (s *scenario) finalize() {
	if s.V1WireBytes > 0 {
		s.ReductionV1 = 100 * (1 - float64(s.V2WireBytes)/float64(s.V1WireBytes))
	}
	if s.RawBytes > 0 {
		s.ReductionRaw = 100 * (1 - float64(s.V2WireBytes)/float64(s.RawBytes))
	}
	s.Passed = s.V2WireBytes > 0 && s.ReductionV1 >= s.MinTarget
}

const fakeSortie = `#!/bin/sh
set -eu
test "$#" = 4 && test "$1" = exec && test "$3" = -- || exit 64
case "$2" in gust-*) ;; *) exit 64 ;; esac
home="$WIRE_ROOT/homes/$2"
mkdir -p "$home"
cd "$home"
exec env -i HOME="$home" PATH="$PATH" LC_ALL=C sh -c "$4"
`

func gzipSpeedSize(data []byte) int64 {
	var buf bytes.Buffer
	w, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	_, _ = w.Write(data)
	_ = w.Close()
	return int64(buf.Len())
}

func gzipSpeedFile(path string) (raw, gz int64, err error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, err
	}
	return int64(len(b)), gzipSpeedSize(b), nil
}

// v1ActionControlBytes estimates Protocol v1 uncompressed JSON control bytes (Action + answer + headers).
func v1ActionControlBytes(numInputs, numOutputs int) int64 {
	// Protocol v1 Action JSON: ToolID(64) + Version + Args(~120) + ~120B per file,
	// plus Protocol v1 answer JSON (~140B + ~120B per output file).
	return int64(220 + numInputs*120 + 180 + numOutputs*120)
}

type env struct {
	root, project, gust, zig, cfgPath, clientCache, globalZig string
}

func (e *env) runGust(ctx context.Context, args ...string) ([]traceEvent, string, error) {
	cmd := exec.CommandContext(ctx, e.gust, append([]string{"--trace=json", "zig"}, args...)...)
	cmd.Dir = e.project
	cmd.Env = []string{
		"LC_ALL=C",
		"NO_COLOR=1",
		"HOME=" + filepath.Join(e.root, "home"),
		"PATH=" + strings.Join([]string{filepath.Join(e.root, "bin"), filepath.Dir(e.zig), "/usr/bin", "/bin"}, ":"),
		"WIRE_ROOT=" + e.root,
		"GUST_ZIG=" + e.zig,
		"GUST_CONFIG=" + e.cfgPath,
		"GUST_CACHE_DIR=" + e.clientCache,
		"GUST_ROUTE=remote",
		"GUST_KEEPALIVE=off",
		"ZIG_GLOBAL_CACHE_DIR=" + e.globalZig,
	}
	var out, diag bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &diag
	if err := cmd.Run(); err != nil {
		return nil, diag.String(), fmt.Errorf("gust %v: %w\n%s%s", args, err, out.String(), diag.String())
	}
	var events []traceEvent
	for line := range bytes.SplitSeq(diag.Bytes(), []byte{'\n'}) {
		line = bytes.TrimSpace(line)
		if !bytes.HasPrefix(line, []byte("{")) {
			continue
		}
		var ev traceEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			continue
		}
		if ev.Event != "" {
			events = append(events, ev)
		}
	}
	return events, diag.String(), nil
}

func (e *env) cleanProject() error {
	for _, p := range []string{".zig-cache", "zig-out"} {
		if err := os.RemoveAll(filepath.Join(e.project, p)); err != nil {
			return err
		}
	}
	return nil
}

func (e *env) measureNativeDigestDir(ctx context.Context, args ...string) (rawBytes, v1GzBytes int64, fileCount int, err error) {
	dir, err := os.MkdirTemp(e.root, "native-ref-")
	if err != nil {
		return 0, 0, 0, err
	}
	defer os.RemoveAll(dir)
	if err := os.CopyFS(filepath.Join(dir, "src"), os.DirFS(filepath.Join(e.project, "src"))); err != nil {
		return 0, 0, 0, err
	}
	cacheDir := filepath.Join(dir, "cache")
	fullArgs := append(append([]string(nil), args...), "--cache-dir", cacheDir, "--global-cache-dir", e.globalZig, "--listen=-")
	cmd := exec.CommandContext(ctx, e.zig, fullArgs...)
	cmd.Dir = dir
	cmd.Stdin = bytes.NewReader(zig.UpdateExit[:])
	cmd.Env = []string{"LC_ALL=C", "HOME=" + filepath.Join(e.root, "home"), "PATH=" + strings.Join([]string{filepath.Dir(e.zig), "/usr/bin", "/bin"}, ":")}
	if out, err := cmd.CombinedOutput(); err != nil {
		return 0, 0, 0, fmt.Errorf("native zig %v: %w\n%s", args, err, out)
	}
	oDir := filepath.Join(cacheDir, "o")
	entries, err := os.ReadDir(oDir)
	if err != nil || len(entries) == 0 {
		return 0, 0, 0, fmt.Errorf("missing native digest output in %s: %v", oDir, err)
	}
	// Protocol v1 transferred every file in cache/o/<digest> (including *_zcu.o).
	err = filepath.WalkDir(filepath.Join(oDir, entries[0].Name()), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		r, g, err := gzipSpeedFile(path)
		if err != nil {
			return err
		}
		rawBytes += r
		v1GzBytes += g
		fileCount++
		return nil
	})
	return rawBytes, v1GzBytes, fileCount, err
}

func remoteTotals(events []traceEvent) (count int, wireTotal, logicalRecv int64) {
	for _, ev := range events {
		if ev.Event == "remote" {
			count++
			wireTotal += ev.WireSent + ev.WireReceived
			logicalRecv += ev.Received
		}
	}
	return count, wireTotal, logicalRecv
}

func checkOutput(ctx context.Context, path, want string) error {
	cmd := exec.CommandContext(ctx, path)
	cmd.Env = []string{"LC_ALL=C"}
	out, err := cmd.CombinedOutput()
	if err != nil || string(out) != want+"\n" {
		return fmt.Errorf("%s output = %q (%v), want %q", filepath.Base(path), out, err, want)
	}
	return nil
}

func checkAArch64(path string) error {
	f, err := elf.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if f.Machine != elf.EM_AARCH64 || f.Class != elf.ELFCLASS64 {
		return fmt.Errorf("unexpected ELF %s: %s %s", path, f.Machine, f.Class)
	}
	return nil
}

func measureManifestDict() (scenario, error) {
	var files []store.File
	for i := range 200 {
		name := fmt.Sprintf("src/pkg_%02d/unit_%03d.zig", i/20, i)
		files = append(files, store.File{Path: name, Hash: store.Sum([]byte(name)), Size: int64(2048 + i)})
	}
	act1 := zig.Action{
		ToolID:  store.Sum([]byte("toolchain")),
		Version: "0.17.1",
		Args:    []string{"build-obj", "-target", "x86_64-linux-musl", "-mcpu", "baseline", "-Odebug", "-Mroot=src/pkg_00/unit_000.zig"},
		Files:   files,
	}
	act2 := act1
	act2.Files = append([]store.File(nil), files...)
	act2.Files[0].Hash = store.Sum([]byte("edited-unit-000"))

	// Protocol v1 sent raw uncompressed JSON Action with 4-byte length prefix.
	v1Raw, err := json.Marshal(act2)
	if err != nil {
		return scenario{}, err
	}
	v1Wire := int64(len(v1Raw) + 4)

	v2Wire, err := measureControlPair(act1, act2)
	if err != nil {
		return scenario{}, err
	}
	sc := scenario{
		Name:        "manifest-dict",
		RawBytes:    int64(len(v1Raw)),
		V1WireBytes: v1Wire,
		V2WireBytes: v2Wire,
		MinTarget:   95.0,
	}
	sc.finalize()
	return sc, nil
}

func measureControlPair(act1, act2 zig.Action) (int64, error) {
	dir, err := os.MkdirTemp("", "gust-wire-ctrl-")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(dir)
	cStore, err := store.Open(filepath.Join(dir, "c"))
	if err != nil {
		return 0, err
	}
	sStore, err := store.Open(filepath.Join(dir, "s"))
	if err != nil {
		return 0, err
	}
	// Fake zig rejecting compiles immediately to isolate control-frame wire cost.
	base := filepath.Join(sStore.Dir, "tools", "0.17.1")
	if err := os.MkdirAll(filepath.Join(base, "lib"), 0700); err != nil {
		return 0, err
	}
	exe := filepath.Join(base, "zig")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\nif test \"$1\" = version; then echo 0.17.1; exit 0; fi\nexit 1\n"), 0700); err != nil {
		return 0, err
	}
	tool := zig.Tool{Exe: exe, Lib: filepath.Join(base, "lib"), Version: "0.17.1"}
	id, err := tool.Fingerprint(sStore.Dir)
	if err != nil {
		return 0, err
	}
	act1.ToolID, act2.ToolID = id, id
	// Pre-populate server blobs so worker skips input upload and goes straight to reject.
	for _, f := range append(append([]store.File(nil), act1.Files...), act2.Files[0]) {
		body := bytes.Repeat([]byte("x"), int(f.Size))
		f.Hash = store.Sum(body)
		_ = sStore.Put(f, bytes.NewReader(body))
	}
	for i := range act1.Files {
		body := bytes.Repeat([]byte("x"), int(act1.Files[i].Size))
		act1.Files[i].Hash = store.Sum(body)
		act2.Files[i].Hash = act1.Files[i].Hash
	}
	editedBody := bytes.Repeat([]byte("y"), int(act2.Files[0].Size))
	act2.Files[0].Hash = store.Sum(editedBody)
	if err := sStore.Put(act2.Files[0], bytes.NewReader(editedBody)); err != nil {
		return 0, err
	}

	r1, w1, err := os.Pipe()
	if err != nil {
		return 0, err
	}
	r2, w2, err := os.Pipe()
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		defer r1.Close()
		defer w2.Close()
		done <- worker.Serve(ctx, sStore, r1, w2)
	}()
	conn := worker.NewConn(r2, w1)
	h := worker.Hello{Protocol: worker.Protocol, Version: "0.17.1", ToolID: id}
	if err := conn.Start(h); err != nil {
		return 0, err
	}
	_, _ = conn.Submit(cStore, zig.Plan{Dir: dir, Action: act1})
	out2, err := conn.Submit(cStore, zig.Plan{Dir: dir, Action: act2})
	_ = w1.Close()
	_ = r2.Close()
	<-done
	if err != nil && !errors.Is(err, worker.ErrAction) {
		return 0, err
	}
	return out2.WireSent, nil
}

func measureBootstrapUpgrade(ctx context.Context, gustPath, tmpRoot string) (scenario, error) {
	v1Bytes, err := os.ReadFile(gustPath)
	if err != nil {
		return scenario{}, err
	}
	v2Path := filepath.Join(tmpRoot, "gust-v2")
	goArgs := []string{"build", "-trimpath"}
	if _, err := os.Stat("internal/shim/generated/linux_amd64"); err == nil {
		goArgs = append(goArgs, "-tags=gustshim")
	}
	goArgs = append(goArgs, "-ldflags", "-s -w -X main.version=dev -X main.revision=wirebench-v2", "-o", v2Path, "./cmd/gust")
	cmd := exec.CommandContext(ctx, "go", goArgs...)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOEXPERIMENT=simd", "LC_ALL=C", "TZ=UTC")
	if out, err := cmd.CombinedOutput(); err != nil {
		return scenario{}, fmt.Errorf("build v2 binary: %w\n%s", err, out)
	}
	v2Bytes, err := os.ReadFile(v2Path)
	if err != nil {
		return scenario{}, err
	}
	v1Wire := gzipSpeedSize(v2Bytes)
	patch, err := delta.Encode(v1Bytes, v2Bytes)
	if err != nil {
		return scenario{}, err
	}
	// Verify real `gust __patch` reconstructs the exact v2 executable byte-for-byte.
	reconstructed := filepath.Join(tmpRoot, "gust-v2-reconstructed")
	patchCmd := exec.CommandContext(ctx, gustPath, "__patch", gustPath, reconstructed)
	patchCmd.Stdin = bytes.NewReader(patch)
	if out, err := patchCmd.CombinedOutput(); err != nil {
		return scenario{}, fmt.Errorf("gust __patch failed: %w\n%s", err, out)
	}
	got, err := os.ReadFile(reconstructed)
	if err != nil || !bytes.Equal(got, v2Bytes) {
		return scenario{}, errors.New("gust __patch output did not match v2 binary byte-for-byte")
	}
	sc := scenario{
		Name:        "bootstrap-upgrade",
		RawBytes:    int64(len(v2Bytes)),
		V1WireBytes: v1Wire,
		V2WireBytes: int64(len(patch)),
		MinTarget:   90.0, // The shim and build settings can differ too.
	}
	sc.finalize()
	return sc, nil
}

func run(args []string, out io.Writer) error {
	var gustPath, pairs string
	var limit time.Duration
	var asJSON bool
	fs := flag.NewFlagSet("wirebench", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(out, usage) }
	fs.StringVar(&gustPath, "gust", "bin/gust", "Gust binary")
	fs.StringVar(&pairs, "save-pairs", "", "directory for round-trip inputs")
	fs.DurationVar(&limit, "timeout", 10*time.Minute, "time limit")
	fs.BoolVar(&asJSON, "json", false, "JSON output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || limit <= 0 {
		return errors.New("invalid arguments (see --help)")
	}
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		return errors.New("wirebench requires Linux x86-64")
	}
	if os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "" {
		return errors.New("use scripts/headless.sh to run wirebench")
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()

	gustAbs, err := filepath.Abs(gustPath)
	if err != nil {
		return err
	}
	zigName := os.Getenv("GUST_ZIG")
	if zigName == "" {
		zigName = "zig"
	}
	zigExe, err := exec.LookPath(zigName)
	if err != nil {
		return err
	}
	zigExe, err = filepath.EvalSymlinks(zigExe)
	if err != nil {
		return err
	}

	root, err := os.MkdirTemp("", "gust-wirebench-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)
	for _, d := range []string{"bin", "home", "project"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0700); err != nil {
			return err
		}
	}
	bzig, err := os.ReadFile("examples/zig/build.zig")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(root, "project", "build.zig"), bzig, 0600); err != nil {
		return err
	}
	if err := os.CopyFS(filepath.Join(root, "project", "src"), os.DirFS("examples/zig/src")); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(root, "bin", "sortie"), []byte(fakeSortie), 0700); err != nil {
		return err
	}
	if err := os.Symlink(zigExe, filepath.Join(root, "bin", "zig")); err != nil {
		return err
	}

	cfg := fleet.Config{Workers: []string{"gust-1"}, Sortie: "sortie"}
	cfgBytes, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	cfgPath := filepath.Join(root, "workers.json")
	if err := os.WriteFile(cfgPath, cfgBytes, 0600); err != nil {
		return err
	}
	globalZig := filepath.Join(root, "zig-global")
	if base, err := os.UserCacheDir(); err == nil {
		globalZig = filepath.Join(base, "zig")
	}
	if d := os.Getenv("ZIG_GLOBAL_CACHE_DIR"); filepath.IsAbs(d) {
		globalZig = d
	}

	e := &env{
		root:        root,
		project:     filepath.Join(root, "project"),
		gust:        gustAbs,
		zig:         zigExe,
		cfgPath:     cfgPath,
		clientCache: filepath.Join(root, "client-cache"),
		globalZig:   globalZig,
	}

	var results []scenario

	if pairs != "" {
		if err := os.Mkdir(pairs, 0700); err != nil {
			return fmt.Errorf("create a new directory for output pairs: %w", err)
		}
	}
	checkPair := func(exe, mode, want string) error {
		path := filepath.Join(e.project, exe)
		if err := checkOutput(ctx, path, want); err != nil {
			return err
		}
		if pairs == "" {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(pairs, mode+"-"+want), data, 0600)
	}

	// 1. Incremental -Odebug edit (~10.5 MB binary).
	if err := e.cleanProject(); err != nil {
		return err
	}
	if _, _, err := e.runGust(ctx, "build-exe", "src/east.zig", "-Odebug", "-femit-bin=east-dbg"); err != nil {
		return err
	}
	if err := checkPair("east-dbg", "debug", "east"); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(e.project, "src", "east.txt"), []byte("sunrise\n"), 0600); err != nil {
		return err
	}
	if err := e.cleanProject(); err != nil {
		return err
	}
	dbgRaw, dbgV1Gz, dbgFiles, err := e.measureNativeDigestDir(ctx, "build-exe", "src/east.zig", "-Odebug")
	if err != nil {
		return err
	}
	events, _, err := e.runGust(ctx, "build-exe", "src/east.zig", "-Odebug", "-femit-bin=east-dbg")
	if err != nil {
		return err
	}
	if err := checkPair("east-dbg", "debug", "sunrise"); err != nil {
		return err
	}
	nRemote, v2Wire, _ := remoteTotals(events)
	if nRemote != 1 {
		return fmt.Errorf("debug-edit: expected 1 remote action, got %d", nRemote)
	}
	scDbg := scenario{
		Name:        "debug-edit",
		RawBytes:    dbgRaw + 8,
		V1WireBytes: dbgV1Gz + gzipSpeedSize([]byte("sunrise\n")) + v1ActionControlBytes(3, dbgFiles),
		V2WireBytes: v2Wire,
		MinTarget:   90.0, // Zig numbers symbols in parallel, so two debug builds always differ.
	}
	scDbg.finalize()
	results = append(results, scDbg)

	// Restore east.txt for clean -Osmall tests.
	if err := os.WriteFile(filepath.Join(e.project, "src", "east.txt"), []byte("east\n"), 0600); err != nil {
		return err
	}

	// 2. Incremental -Osmall edit (includes _zcu.o elimination + delta transfer).
	if err := e.cleanProject(); err != nil {
		return err
	}
	if _, _, err := e.runGust(ctx, "build-exe", "src/east.zig", "-Osmall", "-femit-bin=east-sm"); err != nil {
		return err
	}
	if err := checkPair("east-sm", "small", "east"); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(e.project, "src", "east.txt"), []byte("sunrise\n"), 0600); err != nil {
		return err
	}
	if err := e.cleanProject(); err != nil {
		return err
	}
	smRaw, smV1Gz, smFiles, err := e.measureNativeDigestDir(ctx, "build-exe", "src/east.zig", "-Osmall")
	if err != nil {
		return err
	}
	events, _, err = e.runGust(ctx, "build-exe", "src/east.zig", "-Osmall", "-femit-bin=east-sm")
	if err != nil {
		return err
	}
	if err := checkPair("east-sm", "small", "sunrise"); err != nil {
		return err
	}
	nRemote, v2Wire, _ = remoteTotals(events)
	if nRemote != 1 {
		return fmt.Errorf("small-edit: expected 1 remote action, got %d", nRemote)
	}
	scSmallEdit := scenario{
		Name:        "small-edit",
		RawBytes:    smRaw + 8,
		V1WireBytes: smV1Gz + gzipSpeedSize([]byte("sunrise\n")) + v1ActionControlBytes(3, smFiles),
		V2WireBytes: v2Wire,
		MinTarget:   99.0,
	}
	scSmallEdit.finalize()
	results = append(results, scSmallEdit)

	// 3. Multi-target -Osmall siblings (north, south, west after east is warm on worker).
	if err := os.WriteFile(filepath.Join(e.project, "src", "east.txt"), []byte("east\n"), 0600); err != nil {
		return err
	}
	if err := e.cleanProject(); err != nil {
		return err
	}
	var sibRaw, sibV1, sibV2 int64
	for _, dir := range []string{"north", "south", "west"} {
		r, g, nf, err := e.measureNativeDigestDir(ctx, "build-exe", "src/"+dir+".zig", "-Osmall")
		if err != nil {
			return err
		}
		evs, _, err := e.runGust(ctx, "build-exe", "src/"+dir+".zig", "-Osmall", "-femit-bin="+dir+"-sm")
		if err != nil {
			return err
		}
		if err := checkOutput(ctx, filepath.Join(e.project, dir+"-sm"), dir); err != nil {
			return err
		}
		nr, w2, _ := remoteTotals(evs)
		if nr != 1 {
			return fmt.Errorf("small-siblings %s: expected 1 remote action, got %d", dir, nr)
		}
		sibRaw += r
		sibV1 += g + v1ActionControlBytes(3, nf)
		sibV2 += w2
	}
	scSmallSib := scenario{
		Name:        "small-siblings",
		RawBytes:    sibRaw,
		V1WireBytes: sibV1,
		V2WireBytes: sibV2,
		MinTarget:   99.0,
	}
	scSmallSib.finalize()
	results = append(results, scSmallSib)

	// 4. Multi-target AArch64 cross-compile siblings (north primes, then east/south/west).
	if err := e.cleanProject(); err != nil {
		return err
	}
	if _, _, err := e.runGust(ctx, "build-exe", "src/north.zig", "-Osmall", "-target", "aarch64-linux-musl", "-femit-bin=north-arm"); err != nil {
		return err
	}
	if err := checkAArch64(filepath.Join(e.project, "north-arm")); err != nil {
		return err
	}
	var crossRaw, crossV1, crossV2 int64
	for _, dir := range []string{"east", "south", "west"} {
		r, g, nf, err := e.measureNativeDigestDir(ctx, "build-exe", "src/"+dir+".zig", "-Osmall", "-target", "aarch64-linux-musl")
		if err != nil {
			return err
		}
		evs, _, err := e.runGust(ctx, "build-exe", "src/"+dir+".zig", "-Osmall", "-target", "aarch64-linux-musl", "-femit-bin="+dir+"-arm")
		if err != nil {
			return err
		}
		if err := checkAArch64(filepath.Join(e.project, dir+"-arm")); err != nil {
			return err
		}
		nr, w2, _ := remoteTotals(evs)
		if nr != 1 {
			return fmt.Errorf("cross-siblings %s: expected 1 remote action, got %d", dir, nr)
		}
		crossRaw += r
		crossV1 += g + v1ActionControlBytes(3, nf)
		crossV2 += w2
	}
	scCrossSib := scenario{
		Name:        "cross-siblings",
		RawBytes:    crossRaw,
		V1WireBytes: crossV1,
		V2WireBytes: crossV2,
		MinTarget:   99.0,
	}
	scCrossSib.finalize()
	results = append(results, scCrossSib)

	// 5. Exact output dedup (drop client action, keep blobs -> worker hit, zero blob transfer).
	if err := os.RemoveAll(filepath.Join(e.clientCache, "actions")); err != nil {
		return err
	}
	if err := e.cleanProject(); err != nil {
		return err
	}
	evs, _, err := e.runGust(ctx, "build-exe", "src/east.zig", "-Odebug", "-femit-bin=east-dedup")
	if err != nil {
		return err
	}
	if err := checkOutput(ctx, filepath.Join(e.project, "east-dedup"), "east"); err != nil {
		return err
	}
	nr, w2, _ := remoteTotals(evs)
	if nr != 1 {
		return fmt.Errorf("exact-dedup: expected 1 remote action, got %d", nr)
	}
	scDedup := scenario{
		Name:        "exact-dedup",
		RawBytes:    dbgRaw,
		V1WireBytes: dbgV1Gz + v1ActionControlBytes(3, dbgFiles),
		V2WireBytes: w2,
		MinTarget:   99.9,
	}
	scDedup.finalize()
	results = append(results, scDedup)

	// 6. Control-frame dictionary compression (200-file manifest).
	scDict, err := measureManifestDict()
	if err != nil {
		return err
	}
	results = append(results, scDict)

	// 7. Worker binary bootstrap delta upgrade (real gust v1 -> v2).
	scBoot, err := measureBootstrapUpgrade(ctx, gustAbs, root)
	if err != nil {
		return err
	}
	results = append(results, scBoot)

	var sumRaw, sumV1, sumV2 int64
	allPass := true
	for _, r := range results {
		sumRaw += r.RawBytes
		sumV1 += r.V1WireBytes
		sumV2 += r.V2WireBytes
		if !r.Passed {
			allPass = false
		}
	}
	total := scenario{
		Name:        "TOTAL",
		RawBytes:    sumRaw,
		V1WireBytes: sumV1,
		V2WireBytes: sumV2,
		MinTarget:   95.0,
	}
	total.finalize()
	if !total.Passed {
		allPass = false
	}

	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(struct {
			Scenarios []scenario `json:"scenarios"`
			Total     scenario   `json:"total"`
			Passed    bool       `json:"passed"`
		}{results, total, allPass}); err != nil {
			return err
		}
	} else {
		fmt.Fprintln(out, "Wire byte verification (Protocol v9 vs baseline)")
		fmt.Fprintln(out)
		fmt.Fprintf(out, "%-18s %10s %10s %10s %9s %9s  %s\n", "SCENARIO", "RAW", "BASE WIRE", "V9 WIRE", "VS BASE", "VS RAW", "STATUS")
		for _, r := range append(results, total) {
			status := "PASS"
			if !r.Passed {
				status = fmt.Sprintf("FAIL (<%.1f%%)", r.MinTarget)
			}
			fmt.Fprintf(out, "%-18s %10d %10d %10d %8.2f%% %8.2f%%  %s\n",
				r.Name, r.RawBytes, r.V1WireBytes, r.V2WireBytes, r.ReductionV1, r.ReductionRaw, status)
		}
	}
	if !allPass {
		return errors.New("one or more wire reduction targets were not met")
	}
	return nil
}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "wirebench:", err)
		os.Exit(1)
	}
}
