package cosmo

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"gust/internal/store"
)

const (
	keyVersion = "gust-cosmo-v1"
)

// Reply holds the captured compiler streams replayed on a cache hit.
type Reply struct {
	Stdout []byte `json:"stdout,omitempty"`
	Stderr []byte `json:"stderr,omitempty"`
}

// Outcome describes what Gust did for one Cosmopolitan compiler invocation.
type Outcome struct {
	Event    string
	Key      string
	Name     string
	Duration time.Duration
	Reason   string
	CacheMsg string
}

type inputDigest struct {
	path  string
	hash  string
	size  int64
	stamp store.Stamp
}

// Run caches or replays one Cosmopolitan compile via s (unsupported/failed calls pass through verbatim).
func Run(ctx context.Context, s *store.Store, dir, exe string, args, env []string, stdin io.Reader, stdout, stderr io.Writer) (int, Outcome) {
	start := time.Now()
	driver, ok := Identify(exe)
	if !ok {
		code := passthrough(ctx, dir, exe, args, env, stdin, stdout, stderr)
		return code, Outcome{Event: "pass", Name: filepath.Base(exe), Duration: time.Since(start), Reason: "not a Cosmopolitan compiler"}
	}
	inv, err := Parse(driver, dir, args, env)
	if err != nil {
		code := passthrough(ctx, dir, exe, args, env, stdin, stdout, stderr)
		return code, Outcome{Event: "pass", Name: driver.Name, Duration: time.Since(start), Reason: err.Error()}
	}
	name := filepath.Base(inv.SourceArg)
	if color := colorFlag(args, env, stderr); color != "" {
		args = append(slices.Clone(args), color)
		if inv, err = Parse(driver, dir, args, env); err != nil {
			return passthrough(ctx, dir, exe, args, env, stdin, stdout, stderr), Outcome{Event: "pass", Name: name, Duration: time.Since(start), Reason: err.Error()}
		}
	}
	if err := checkOutputDestinations(inv); err != nil {
		code := passthrough(ctx, dir, exe, args, env, stdin, stdout, stderr)
		return code, Outcome{Event: "pass", Name: name, Duration: time.Since(start), Reason: err.Error()}
	}

	toolID, err := Fingerprint(s.Dir, exe, driver, inv.CXX, inv.UseClang)
	if err != nil {
		code := passthrough(ctx, dir, exe, args, env, stdin, stdout, stderr)
		return code, Outcome{Event: "pass", Name: name, Duration: time.Since(start), Reason: err.Error()}
	}
	deps, err := Discover(ctx, exe, inv, env)
	if err != nil {
		code := passthrough(ctx, dir, exe, args, env, stdin, stdout, stderr)
		return code, Outcome{Event: "pass", Name: name, Duration: time.Since(start), Reason: err.Error()}
	}
	// A project can live beside the toolchain, so exempt only its headers.
	ownHeaders := filepath.Join(filepath.Dir(filepath.Dir(exe)), "include") + string(filepath.Separator)
	inputs, err := hashInputs(deps, ownHeaders)
	if err != nil {
		code := passthrough(ctx, dir, exe, args, env, stdin, stdout, stderr)
		return code, Outcome{Event: "pass", Name: name, Duration: time.Since(start), Reason: err.Error()}
	}

	key := actionKey(inv, toolID, inputs)
	var cacheMsg string
	if hit, ok := s.Lookup(key); ok {
		if reply, err := restoreOutputs(s, inv, hit); err == nil {
			s.Touch(key)
			if _, err := stdout.Write(reply.Stdout); err != nil {
				return 1, Outcome{Event: "hit", Key: key, Name: name, Duration: time.Since(start), Reason: err.Error()}
			}
			if _, err := stderr.Write(reply.Stderr); err != nil {
				return 1, Outcome{Event: "hit", Key: key, Name: name, Duration: time.Since(start), Reason: err.Error()}
			}
			return 0, Outcome{Event: "hit", Key: key, Name: name, Duration: time.Since(start)}
		} else {
			cacheMsg = fmt.Sprintf("discard %.12s: %v", key, err)
		}
	}

	// Cache miss: run the real Cosmopolitan compiler while streaming stdio live.
	var capOut, capErr bytes.Buffer
	code := passthrough(ctx, dir, exe, args, env, stdin, io.MultiWriter(stdout, &capOut), io.MultiWriter(stderr, &capErr))
	if code != 0 {
		return code, Outcome{Event: "local", Key: key, Name: name, Duration: time.Since(start), Reason: fmt.Sprintf("compiler exited %d", code), CacheMsg: cacheMsg}
	}
	err = verifyInputs(inputs)
	if err == nil {
		// A header can appear in an earlier directory while the compiler runs.
		var again []string
		if again, err = Discover(ctx, exe, inv, env); err == nil && !slices.Equal(again, deps) {
			err = errors.New("inputs changed during compilation")
		}
	}
	if err != nil {
		return 0, Outcome{Event: "local", Key: key, Name: name, Duration: time.Since(start), Reason: "not cached: " + err.Error(), CacheMsg: cacheMsg}
	}
	if err := saveOutputs(s, key, inv, Reply{Stdout: capOut.Bytes(), Stderr: capErr.Bytes()}); err != nil {
		cacheMsg = fmt.Sprintf("cache write failed: %v", err)
	}
	return 0, Outcome{Event: "local", Key: key, Name: name, Duration: time.Since(start), CacheMsg: cacheMsg}
}

// colorFlag preserves TTY diagnostics colors when capturing compiler stderr via pipe.
func colorFlag(args, env []string, stderr io.Writer) string {
	f, ok := stderr.(*os.File)
	if !ok {
		return ""
	}
	info, err := f.Stat()
	term := envMap(env)["TERM"]
	if err != nil || info.Mode()&os.ModeCharDevice == 0 || term == "" || term == "dumb" ||
		slices.ContainsFunc(args, func(a string) bool { return strings.HasPrefix(a, "-f") && strings.Contains(a, "color") }) {
		return ""
	}
	return "-fdiagnostics-color=always"
}

func passthrough(ctx context.Context, dir, exe string, args, env []string, stdin io.Reader, stdout, stderr io.Writer) int {
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() {
				return 128 + int(status.Signal())
			}
			return exit.ExitCode()
		}
		if ctx.Err() != nil {
			return 130
		}
		fmt.Fprintln(stderr, "gust:", err)
		return 126
	}
	return 0
}

func checkOutputDestinations(inv Invocation) error {
	if inv.PrimaryDep != "" && !inv.DepRequired {
		return errors.New("the driver may leave out the dependency file")
	}
	for _, dst := range []string{inv.PrimaryObj, inv.PrimaryDep} {
		if dst == "" {
			continue
		}
		// The compiler reports a missing directory. A hit must not hide that.
		if st, err := os.Stat(filepath.Dir(dst)); err != nil || !st.IsDir() {
			return fmt.Errorf("no directory for %s", filepath.Base(dst))
		}
	}
	for _, dst := range []string{inv.PrimaryObj, inv.CompanionObj, inv.PrimaryDep, inv.CompanionDep} {
		if dst == "" {
			continue
		}
		st, err := os.Lstat(dst)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("cannot inspect output %s: %w", filepath.Base(dst), err)
		}
		if !st.Mode().IsRegular() {
			return fmt.Errorf("non-regular output destination %s", filepath.Base(dst))
		}
	}
	return nil
}

func hashInputs(paths []string, ownHeaders string) ([]inputDigest, error) {
	digests := make([]inputDigest, 0, len(paths))
	for _, p := range paths {
		st, err := os.Stat(p)
		if err != nil {
			return nil, fmt.Errorf("missing input %s", filepath.Base(p))
		}
		if !st.Mode().IsRegular() {
			return nil, fmt.Errorf("non-regular input %s", filepath.Base(p))
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		if int64(len(data)) != st.Size() {
			return nil, errors.New("input changed while hashing")
		}
		if !strings.HasPrefix(p, ownHeaders) {
			if err := traceable(data); err != nil {
				return nil, err
			}
		}
		sum := sha256.Sum256(data)
		digests = append(digests, inputDigest{
			path:  p,
			hash:  hex.EncodeToString(sum[:]),
			size:  int64(len(data)),
			stamp: store.StampOf(st),
		})
	}
	return digests, nil
}

func verifyInputs(inputs []inputDigest) error {
	for _, in := range inputs {
		st, err := os.Stat(in.path)
		if err != nil {
			return errors.New("input removed during compilation")
		}
		if store.StampOf(st) != in.stamp {
			return errors.New("input modified during compilation")
		}
		f, err := store.Describe(in.path, filepath.Base(in.path))
		if err != nil {
			return errors.New("input removed during compilation")
		}
		if f.Hash != in.hash || f.Size != in.size {
			return errors.New("input changed during compilation")
		}
	}
	return nil
}

func actionKey(inv Invocation, toolID string, inputs []inputDigest) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%t\x00%s\x00%t\x00%t\x00%s\x00%s\x00",
		keyVersion, inv.Driver.Name, inv.Driver.Fat, inv.Driver.Arch, inv.CXX, inv.UseClang, toolID, inv.Dir)
	fmt.Fprintf(h, "args:%d\x00", len(inv.Args))
	for _, a := range inv.Args {
		fmt.Fprintf(h, "%d:%s\x00", len(a), a)
	}
	envKeys := make([]string, 0, len(inv.Env))
	for k := range inv.Env {
		envKeys = append(envKeys, k)
	}
	slices.Sort(envKeys)
	fmt.Fprintf(h, "env:%d\x00", len(envKeys))
	for _, k := range envKeys {
		fmt.Fprintf(h, "%s=%s\x00", k, inv.Env[k])
	}
	fmt.Fprintf(h, "inputs:%d\x00", len(inputs))
	for _, in := range inputs {
		fmt.Fprintf(h, "%s\x00%s\x00", in.path, in.hash)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func outputSlots(inv Invocation) map[string]string {
	slots := map[string]string{"obj": inv.PrimaryObj}
	if inv.CompanionObj != "" {
		slots["obj-aarch64"] = inv.CompanionObj
	}
	if inv.PrimaryDep != "" {
		slots["dep"] = inv.PrimaryDep
	}
	if inv.CompanionDep != "" {
		slots["dep-aarch64"] = inv.CompanionDep
	}
	return slots
}

func saveOutputs(s *store.Store, key string, inv Invocation, reply Reply) error {
	replyBytes, err := json.Marshal(reply)
	if err != nil {
		return err
	}
	type slot struct {
		name     string
		path     string
		required bool
	}
	wanted := []slot{
		{name: "obj", path: inv.PrimaryObj, required: true},
		{name: "obj-aarch64", path: inv.CompanionObj, required: inv.CompanionObj != ""},
		{name: "dep", path: inv.PrimaryDep, required: inv.PrimaryDep != "" && inv.DepRequired},
		{name: "dep-aarch64", path: inv.CompanionDep, required: inv.CompanionDep != "" && inv.DepRequired},
	}
	var files []store.File
	for _, w := range wanted {
		if w.path == "" {
			continue
		}
		f, err := store.Describe(w.path, w.name)
		if err != nil {
			if !w.required && errors.Is(err, os.ErrNotExist) {
				continue
			}
			return fmt.Errorf("expected output %s: %w", w.name, err)
		}
		if err := s.Import(f, w.path); err != nil {
			return err
		}
		files = append(files, f)
	}
	return s.Save(key, store.Result{Reply: replyBytes, Files: files})
}

func restoreOutputs(s *store.Store, inv Invocation, res store.Result) (Reply, error) {
	if err := store.Validate(res.Files); err != nil {
		return Reply{}, err
	}
	var reply Reply
	if len(res.Reply) > 0 {
		if err := json.Unmarshal(res.Reply, &reply); err != nil {
			return Reply{}, err
		}
	}
	slots := outputSlots(inv)
	seen := make(map[string]bool, len(res.Files))
	for _, f := range res.Files {
		dst, ok := slots[f.Path]
		if !ok || dst == "" {
			return Reply{}, fmt.Errorf("unexpected output slot %q", f.Path)
		}
		seen[f.Path] = true
	}
	if !seen["obj"] {
		return Reply{}, errors.New("missing primary object in cache entry")
	}
	if inv.CompanionObj != "" && !seen["obj-aarch64"] {
		return Reply{}, errors.New("missing aarch64 companion object in cache entry")
	}
	if inv.PrimaryDep != "" && inv.DepRequired && !seen["dep"] {
		return Reply{}, errors.New("missing dependency file in cache entry")
	}
	if inv.CompanionDep != "" && inv.DepRequired && !seen["dep-aarch64"] {
		return Reply{}, errors.New("missing aarch64 dependency file in cache entry")
	}
	for _, f := range res.Files {
		dst := slots[f.Path]
		if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
			return Reply{}, err
		}
		if err := s.Install(f, dst); err != nil {
			return Reply{}, err
		}
	}
	return reply, nil
}
