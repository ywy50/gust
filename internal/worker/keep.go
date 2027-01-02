package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"gust/internal/kept"
	"gust/internal/store"
	"gust/internal/zig"
)

// State asks for incremental compilation. The compiler for Key stays running
// on the worker until the next edit. Programs from it depend on earlier edits,
// so they stay out of the worker's store and its action records.
type State struct {
	Key   string        // of the client, project, command and compiler
	Idle  time.Duration // how long to wait for the next edit
	Age   time.Duration // of the client's build. Its compilers are not evicted for it
	Fresh bool          // the last answer was wrong, so start over
}

// StateReport says what the kept compiler did.
type StateReport struct {
	Started bool
	Reason  string `json:",omitempty"`
	PID     int
	Updates int
	Read    int64
}

// zigRequest is an action as before, with an optional State.
type zigRequest struct {
	zig.Action
	State *State `json:",omitempty"`
}

const (
	failureBusy    = "state-busy"
	failureCompile = "state-compile"
	stateWait      = time.Second
)

// ErrBusy means that another job is using the kept compiler.
var ErrBusy = errors.New("the kept compiler is busy")

var keepers sync.Map // map[store directory]*kept.Keeper

func keeperFor(s *store.Store) (*kept.Keeper, error) {
	if k, ok := keepers.Load(s.Dir); ok {
		return k.(*kept.Keeper), nil
	}
	dir := filepath.Join(s.Dir, "compilers")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	k, _ := keepers.LoadOrStore(s.Dir, kept.New(dir))
	return k.(*kept.Keeper), nil
}

// StopCompilers ends every compiler this process keeps for s.
func StopCompilers(s *store.Store) {
	if k, ok := keepers.LoadAndDelete(s.Dir); ok {
		k.(*kept.Keeper).Stop()
	}
}

func (c *Conn) processState(ctx context.Context, s *store.Store, h Hello, t zig.Tool, a zig.Action, state State) error {
	refuse := func(failure string, err error) error {
		return c.send(answer{Error: err.Error(), Failure: failure})
	}
	p := zig.Plan{Action: a, Listen: true}
	if a.ToolID != h.ToolID || a.Version != h.Version || !zig.IsCompile(a.Args) || store.Validate(a.Files) != nil || !store.ValidHash(state.Key) {
		return refuse("", errors.New("invalid compile request"))
	}
	if reason := p.KeepReason(); reason != "" {
		return refuse("", errors.New(reason))
	}
	k, err := keeperFor(s)
	if err != nil {
		return refuse("", err)
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	if err := c.receiveInputs(ctx, s, a.Files); err != nil {
		return err
	}
	command, env := p.KeepCommand(t)
	identity, err := json.Marshal([]any{state.Key, a.ToolID, command, env})
	if err != nil {
		return refuse("", err)
	}
	files := make(map[string]store.File, len(a.Files))
	r := kept.Request{
		Key: store.Sum(identity), Args: command, Env: env, Idle: state.Idle, Since: time.Now().Add(-max(0, state.Age)), Fresh: state.Fresh,
		Stage: func(dir string, paths []string) error {
			for _, path := range paths {
				if err := s.Install(files[path], filepath.Join(dir, path)); err != nil {
					return err
				}
			}
			var err error
			p, err = validate(t, a, dir, new(zig.Sources))
			return err
		},
	}
	for _, f := range a.Files {
		files[f.Path] = f
		r.Inputs = append(r.Inputs, kept.Input{Path: f.Path, Hash: f.Hash, Zig: filepath.Ext(f.Path) == ".zig"})
	}
	var held *kept.Held
	for deadline := time.Now().Add(stateWait); ; time.Sleep(10 * time.Millisecond) {
		_, err = withCompileSlot(ctx, s, func() (_ store.Result, err error) {
			held, err = k.Lease(ctx, r)
			return store.Result{}, err
		})
		if !errors.Is(err, kept.ErrBusy) {
			break
		}
		if time.Now().After(deadline) {
			return refuse(failureBusy, ErrBusy)
		}
	}
	if err != nil {
		return refuse("", err)
	}
	defer held.Close()
	result, programs, err := c.stateResult(s, t, p, held)
	if errors.Is(err, zig.ErrCompile) {
		held.Accept() // The next edit can fix it.
		return refuse(failureCompile, err)
	}
	if err != nil {
		return refuse("", err)
	}
	u := held.Update
	report := &StateReport{Started: u.Started, Reason: u.Reason, PID: u.PID, Updates: u.Updates, Read: u.Read}
	if err := c.sendResult(programs, answer{Result: result, State: report}, nil); err != nil {
		return err
	}
	// The next patch needs only this program.
	if err := programs.KeepOnly(result.Files); err != nil {
		return nil // Accepting it could fill the disk.
	}
	held.Accept()
	return nil
}

// stateResult checks an update as strictly as an ordinary compile and copies
// the program, which the next update changes in place.
func (c *Conn) stateResult(s *store.Store, t zig.Tool, p zig.Plan, held *kept.Held) (store.Result, *store.Store, error) {
	fail := func(err error) (store.Result, *store.Store, error) { return store.Result{}, nil, err }
	if held.Log != "" {
		return fail(fmt.Errorf("compiler diagnostics: %.300s", held.Log))
	}
	report, err := zig.Parse(held.Reply, p.Version)
	if err != nil {
		return fail(err)
	}
	if err := p.CheckInputs(report, held.Sources, held.Dir); err != nil {
		return fail(err)
	}
	if err := p.VerifySources(held.Sources); err != nil {
		return fail(err)
	}
	// The compiler can outlive a change to the toolchain it was started from.
	if id, err := t.Fingerprint(s.Dir); err != nil || id != p.ToolID {
		return fail(errors.Join(errors.New("Zig or its library changed"), err))
	}
	dir := filepath.Join(held.Dir, "o", report.Digest)
	program, err := p.Program(dir)
	if err != nil {
		return fail(err)
	}
	programs, err := store.Open(filepath.Join(held.Dir, "programs"))
	if err != nil {
		return fail(err)
	}
	files, err := programs.CaptureFiltered(dir, func(name string) bool { return name != program })
	return store.Result{Reply: held.Reply, Files: files}, programs, err
}

// SubmitState sends an edit to the worker's kept compiler. programs is a store
// of its own for this program, because nobody else may use the result.
func (c *Conn) SubmitState(programs *store.Store, p zig.Plan, state State) (Outcome, error) {
	out, err := c.exchange(programs, zigRequest{p.Action, &state}, p.Dir, p.Files, func(result store.Result) error {
		return checkReply(p.Action, result.Reply)
	})
	if err == nil && out.State == nil {
		err = errors.New("the worker did not report its kept compiler")
	}
	return out, err
}
