---
kind: design
topic: incremental compilation of Rust crates on workers
audience: contributors
status: in progress
---

# Recompile only the changed code of a Rust crate on a worker

## Goal

After an edit, the worker that compiled a crate before redoes only the changed code inside it. `rustc` does this with the state it kept from its last run. The state stays on that worker.

## Current behavior

**With `GUST_ROUTE=remote`, workers compile incrementally as described here.** On every other route they [compile each crate in full](incremental-builds.md#6-rust-incremental-compilation). They give rustc a new empty incremental directory and delete it with the job.

What rustc 1.101.0 does, **tested** on 2027-01-03 with a library of six modules:

| Question | Result |
| --- | --- |
| Does state survive moving its directory? | Yes. rustc accepted it after a rename |
| What does a one-line edit recompile? | 2 of 8 objects. rustc [hard-links the others](../research/incremental-builds.md#rust) from the last run |
| Does a compile error damage the state? | No. The finished state stays, and the next correct build loads it |
| Are the outputs equal to a clean build of the same source? | `.rmeta` yes. The `.rlib` **no**, even without its [random characters](../research/incremental-builds.md#rust) |

The last row is why such an output must never be stored as the result of a clean build.

## Design

### Where the state lives

Each worker keeps one directory per crate.

```text
~/.cache/gust/worker/rust-state/CLIENT/CRATE/
```

- **`CLIENT`** is a random number that Gust creates once in the client's cache directory. It contains no name or address. Two clients never use the same one.
- **`CRATE`** is a hash of the compiler's identity, the working directory and all compiler arguments. The arguments name the source file, the target directory, the target, the profile, features, options and dependencies. Another project, target, profile, feature set or compiler therefore gets another directory. Changed source code keeps the same one.

The worker computes `CRATE` from the job itself, so a client cannot name another crate's state.

### One compile

1. **Take the state.** The worker renames the crate's directory to a private name. Only one job can do that. Another job that wants it at the same time finds nothing and compiles in full.
2. **Compile** in the usual sandbox with that directory in place of `-C incremental`.
3. **Put it back** with a rename after success, and after an ordinary compile error, which leaves rustc's finished state unchanged.
4. **Throw it away on any doubt:** a crash, a signal, a cancelled build, a failed output check or a restarted machine. The next compile starts with an empty directory.

If a worker dies in the middle, the private directory stays behind. Nothing ever reads it again, and the limits below delete it.

### Which worker to ask

The client remembers the worker that last kept the state of each crate, in a small file in its own cache directory. It is only a hint. The worker decides whether the state is there.

With `GUST_ROUTE=remote`, for each crate that Cargo compiles incrementally:

1. Look for a clean result in the client's cache, as today. An undone edit is a `hit`.
2. Otherwise ask the worker that has the state.
3. If it has no free place within one second, cannot be reached or dropped the state, compile in full, on another worker if needed. That worker keeps its state and is asked next time.
4. If no worker can compile the crate, the client does, as today.

A crate whose state is on the client [stays there](incremental-builds.md#6-rust-incremental-compilation). So does one with an explicit `incremental = true`. The `auto` and `local` routes do not change yet.

### What may be stored

| Output | Client and worker caches | This build |
| --- | --- | --- |
| Compiled from an empty directory | Stored, as today | Used |
| Compiled from earlier state, even if rustc rejected that state | **Never stored** | Used |
| Of a crate that depends on such an output, compiled from an empty directory | Stored under a key with the exact bytes of that output | Used |

**Dependent crates are safe to store.** Their key contains the hash of every input file. Only a build that holds the same bytes can ask for the entry, and for those bytes it is the right answer. An incremental `.rlib` contains random characters, so in practice only the same target directory can ask. A crate that needs only the `.rmeta` shares its entry with clean builds, because those bytes are equal.

Transferred files still land in the content-addressed file store of both machines, without a result that points to them. They can only be found by someone who already knows their hash.

**Cargo's freshness check does not change.** Gust writes the files to the same places as for any other worker result.

### Protocol

The Rust request gets two optional values: the client's number, which asks the worker to keep state, and whether to wait for a busy worker. The answer gets one: whether state was used, and how many bytes the worker keeps. Requests without the number behave as before. `gust workers clear` uses the worker's cache request with a new operation. These messages are new in protocol 11. A worker refuses any other number, and the client starts its own copy of Gust there.

[Small files travel with the request and the answer](hot-path.md#round-trips-per-job) as for every other job.

### Limits

All limits apply to each worker, across all clients. The oldest states go first.

| Limit | Value |
| --- | --- |
| Disk space | 8 GiB, or a quarter of the free space if that is less |
| Number of crates | 256 |
| Age since last use | 7 days |

The worker checks them when a Rust connection opens and after each job. A machine that Gust never contacts again cannot clean up by itself.

`gust workers clear` asks each worker that holds state of this client to delete it, then forgets the workers. A worker that cannot be reached is named in a warning.

## Settings

None. `GUST_ROUTE=remote` turns this on for crates that Cargo compiles incrementally.

## Traces

A `remote` event for such a crate says whether the worker used earlier state, how many bytes it keeps and, if it compiled in full although the client expected state, why.

## Failure handling

| Problem | Result |
| --- | --- |
| The worker with the state is busy for more than one second, with this build or another client's | Another worker compiles, from older state if it has some. If there is no other worker, the job waits |
| The worker is lost before or during the job | Another worker compiles in full. Without one, the client compiles |
| The worker dropped the state | It compiles in full and keeps the new state |
| The worker restarts | The state is not used again |
| Two jobs want the same state | The first one uses it. The second compiles in full |
| Compile error | The client shows its own compiler's messages, as today. The state is kept |
| Build cancelled during a compile | The worker deletes the state |
| The client's number is damaged, for example after a full disk | The next build creates a new number, and crates compile in full once. Workers delete the old state because of its age |
| Kept state on a worker is damaged | The worker deletes it at the next check of the limits, or when a job asks for it |
| `gust workers clear` cannot delete state | It prints a warning and still forgets the workers |
| Source edited during a compile | The result is discarded, as today. The state stays valid, because rustc compares it with the source each time |

## Implementation steps

1. This design.
2. `GUST_ROUTE=remote`, with limits, cleanup, traces and tests. Done.
3. The choice in `auto` and the cache-only route. The scheduler then needs to know which machine has state for a crate, and how long the crate takes with and without it.

## Checks

**These pass with Rust 1.101.0 on simulated workers.**

| Check | What it shows |
| --- | --- |
| [rustc's own report](../../internal/rustcompile/state_rustc_test.go) | In the worker's sandbox, rustc loads the state, reuses the object of the unchanged module and recompiles the changed one. The test uses assertions built into rustc, which fail the compile otherwise. A wrong expectation does fail |
| [The same edits with plain Cargo](../../scripts/rustcheck/state_test.go) | Edit, undone edit, error, fix, changed feature, explicit target, lost worker and busy worker. Every output equals what plain Cargo's own incremental compilation gives, except for the random characters. After an undone edit only messages, exit status and the program's result are compared, because Gust restores the clean result |
| [Who gets a state](../../internal/rustcompile/state_test.go) | Another client, project, target, feature set, option, dependency or compiler never does. Two jobs at once, a restarted worker, damaged records and every limit lead to a full compile or a deletion |
| Nothing is stored | The same edited source compiles again after a clean, for this client and for another one |

**On four enrolled Sortie workers** (2027-01-03), a first build and one edit matched plain Cargo. Each of the three recompiled crates went back to the worker that had compiled it and reused its state. `gust workers clear` then deleted it. This shows placement and reuse, not speed.

Only errors that need type checking reach a worker. The dependency scan on the client already stops at a missing name.

## Measurement

**Committed on 2027-01-03, before any timed run.** Nothing has been measured yet.

**Question.** How long does `gust cargo build` take after a one-line edit in one large crate, depending on where the crate compiles and whether rustc has state there?

| Case | Where the crate compiles | State from the last run |
| --- | --- | --- |
| A | Client, with plain Cargo | Yes |
| B | Worker, with `GUST_ROUTE=remote` | Yes |
| C | Worker, with `GUST_ROUTE=remote` | No. The worker's state is deleted before each edit |
| D | Client, with plain Cargo | No. The client's state is deleted before each edit |

**Prediction.** B takes less time than C. The median saving is at least half of the difference in compile time between D and A.

**Competing explanation.** Sending inputs, returning the library and preparing the sandbox cost as much as the state saves. B and C then differ by less than their spread.

**What stays fixed.** One generated library with 400 modules of 50 functions each, plus a program that prints one value from it. Development profile, one Cargo job for the crate, the same Rust version on all machines and a warm connection with the compiler already on the worker. Each edit changes one number in one function, and the program prints it. The generator uses a fixed seed. Record the source size in bytes and lines, the Gust commit, the CPU models and the round-trip time to the worker.

**Runs.** One unrecorded build per case creates the state. Then 20 edits per case. Each round runs all four cases on the same edit, in an order shuffled with a fixed seed. Runs hold the machine exclusively.

**Measured per run, before any check:** elapsed time of the whole command in milliseconds, CPU time of the client's processes, exit status, and from the trace the compile, queue, transfer and dependency scan times and bytes. For A and D take rustc's elapsed time from Cargo's `--timings` data.

**Each run counts only if** the program prints the new value, the trace shows the intended machine, and it shows reused state for B and none for C. Keep runs that miss this in the published data, marked as failed. If more than 2 of 20 fail for one case, the result is inconclusive.

**Analysis.** Report the median and all values per case. Compare B with C, and A with B, by the median of the 20 paired differences with a 95% bootstrap interval. The prediction is wrong if the interval for C minus B includes zero or the saving is below the stated half. Publish it either way.

**Limits.** One crate shape, one Rust version and one worker. It says nothing about builds with many edited crates.

## Out of scope

- Moving state between machines. Two large crates [needed several GB](../research/incremental-builds.md#rust).
- Crates that Cargo does not compile incrementally, such as release builds and packages from a registry.
- Test programs. Gust compiles them on the client today.

## Open questions

- When is a worker with state faster than a client without? The measurement answers this for the scheduler.
- Is 8 GiB enough for large workspaces? Traces report the bytes kept.
- Is copying reused objects a noticeable cost? rustc hard-links them on the client. In the sandbox the output and the state are separate mounts, so it copies them twice.
