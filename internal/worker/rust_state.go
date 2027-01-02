package worker

import (
	"context"
	"errors"
	"time"

	"gust/internal/rustcompile"
	"gust/internal/store"
)

// RustState asks the worker to continue a crate's incremental compilation and
// to keep its state for the next edit.
type RustState struct {
	Client string // a random number, so that clients never share state
	Wait   bool   // for a compiler slot, however long it takes
}

// RustStateReport says whether rustc started from earlier state. An output that
// did is for this build only.
type RustStateReport struct {
	Reused bool
	Bytes  int64  // kept for the next edit
	Reason string `json:",omitempty"` // why existing state was not used
}

// rustRequest is an action as before, with an optional RustState.
type rustRequest struct {
	rustcompile.Action
	State *RustState `json:",omitempty"`
}

const (
	failureBusy = "state-busy"
	stateWait   = time.Second
)

// ErrBusy means that the worker with the compiler's state has no free slot.
var ErrBusy = errors.New("the worker with the compiler state is busy")

func (c *Conn) processRustState(ctx context.Context, s *store.Store, t rustcompile.Tool, a rustcompile.Action, p rustcompile.Invocation, state RustState) error {
	if !store.ValidHash(state.Client) {
		return c.send(answer{Error: "invalid owner of Rust state"})
	}
	key := a.Key()
	if result, hit := s.Lookup(key); hit {
		if _, err := a.CheckResult(result); err == nil {
			if snapshots, ok := verifyOutputs(s, result.Files); ok {
				return c.sendResult(s, answer{Result: result, Hit: true}, snapshots)
			}
		}
	}
	if err := c.receiveInputs(ctx, s, t.Inputs(a.Files)); err != nil {
		return err
	}
	// Another worker can compile in full sooner than a busy one continues.
	slots, cancel := context.WithCancel(ctx)
	defer cancel()
	if !state.Wait && rustcompile.HasKept(s, state.Client, a) {
		defer time.AfterFunc(stateWait, cancel).Stop()
	}
	var reply answer
	var report RustStateReport
	started := false
	queued := time.Now()
	result, err := withCompileSlots(slots, s, p.WorkerSlots(), func() (store.Result, error) {
		started = true
		start := time.Now()
		reply.Queue = start.Sub(queued)
		st, err := rustcompile.TakeState(s, state.Client, a)
		if err != nil {
			return store.Result{}, err
		}
		defer st.Close()
		result, err := a.Compile(ctx, t, s, st.Dir, &reply.Compile)
		if err == nil || st.Reused && errors.Is(err, rustcompile.ErrCompile) {
			_ = st.Keep() // Without it, Bytes stays zero and the next edit compiles in full.
		}
		report = RustStateReport{Reused: st.Reused, Bytes: st.Bytes, Reason: st.Reason}
		reply.Stage = time.Since(start) - reply.Compile
		return result, err
	})
	_ = rustcompile.SweepStates(s, time.Now())
	if err != nil {
		failure := ""
		if !started && ctx.Err() == nil && slots.Err() != nil {
			failure, err = failureBusy, ErrBusy
		} else if errors.Is(err, rustcompile.ErrCPU) {
			failure = failureRustCPU
		}
		return c.send(answer{Error: err.Error(), Failure: failure})
	}
	if !report.Reused {
		if err := s.Save(key, result); err != nil {
			return c.send(answer{Error: err.Error()})
		}
	}
	reply.Result, reply.RustState = result, &report
	return c.sendResult(s, reply, nil)
}
