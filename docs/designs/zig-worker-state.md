---
kind: design
topic: Zig's incremental compilation on workers
audience: contributors
status: in progress
---

# Incremental compilation of Zig programs on workers

## Goal

After an edit, a worker that still runs the compiler of a program redoes only the changed code and returns the new program. The [parent design](incremental-builds.md#8-incremental-compilation-on-workers) requires this for every route that uses workers. This page covers `GUST_ROUTE=remote` with `GUST_ZIG_KEEP=on`.

## Current behavior

With the routes `auto` and `local`, [kept compilers](zig-fast-edits.md) run on the client only. Without `GUST_ZIG_KEEP`, a worker compiles every edit in full, in a new directory that it deletes afterwards.

Three existing parts make the worker version small:

- **One worker process serves all jobs of a client on a machine.** It stays for 10 idle minutes after a build, as part of the [kept session](sessions.md).
- **Inputs travel by digest.** The worker asks only for files it does not have.
- **Outputs travel as a patch** against a file that both sides have.

## Design

### One edit

```mermaid
sequenceDiagram
    accTitle: An edit returns to the worker that keeps the compiler
    participant C as Client
    participant W as Worker process
    participant Z as Zig compiler
    C->>W: Action, state key
    W-->>C: Digest of the changed file
    C->>W: Changed file
    W->>W: Replace it in the program's source directory
    W->>Z: update
    Z-->>W: Program, changed in place
    W->>W: Check the answer, copy the program
    W-->>C: Patch against the previous program
    C->>C: Check its own sources again, install the program
```

### Where things live on the worker

| Item | Place | Lifetime |
| --- | --- | --- |
| Zig compiler | Child of the worker process, started by [`internal/kept`](../../internal/kept) inside that process | Until a limit, an unexpected result or the end of the worker process |
| Sources | `compilers/N/src`. A changed file is replaced with a rename, which gives it a new inode. All other files stay untouched, so Zig skips them | The compiler's |
| Zig's own output | `compilers/N/o`, which Zig changes in place | The compiler's |
| Last program sent | `compilers/N/programs`, outside the worker's cache | Until the next program replaces it |

The client keeps the last program it received in `remote-programs` in its cache directory, also outside the cache of results. Both copies exist only as the base for the next patch.

`internal/kept` has one keeper type with two users: the background process on the client and the worker process.

### Who owns a compiler

The client computes the key from a random identifier of its cache directory, the project directory, the complete Zig command, the environment and the toolchain fingerprint. It sends only the digest, so no path leaves the client. The worker adds its own view of the command and toolchain. Two projects, two clients or two sets of options therefore never share a compiler. Two clients also have separate worker processes.

### Which worker gets the edit

The client remembers the worker of each step beside the note that the step was built before, in the project's `.zig-cache`.

1. Send the edit to that worker. If it has no free stream, wait up to one second.
2. If the worker is lost, or has no free stream after that second, take any other worker. It compiles in full and keeps its own compiler.
3. If the worker lost the compiler but still answers, it compiles in full and keeps a new one.
4. If no worker can do it, build the step as usual.

Two builds at the same time have separate sessions and therefore separate worker processes. The second one starts its own compiler, even on the same machine, and does not wait for the first.

The preference is one function in `internal/fleet`: reserve a stream on a named worker, or give up after a bound. It contains nothing about Zig, so Rust's state can use it too.

### Limits on each worker

One client can have several worker processes on a machine, and several clients can use it. The limits therefore hold for all worker processes that share a worker directory. Each compiler needs one of four lock files, which also record its memory.

| Limit | Value | At the limit |
| --- | --- | --- |
| Compilers | 4 | The worker process stops its own compiler that was unused for longest. If it has none to spare, it compiles as usual |
| Memory of all kept compilers, measured after each update | 4 GiB, and at most half of the machine's memory | The worker process stops its unused compilers, then the one just used |
| Idle time | `GUST_ZIG_KEEP`, and never longer than the session (`GUST_KEEPALIVE`) | Stop the compiler |

An update also takes one of the worker's ordinary compile slots.

### When it ends

| Event | Result |
| --- | --- |
| The worker process ends, for any reason | Its compilers end. Linux kills them even after `SIGKILL` of the worker process |
| `gust workers clear` or `gust workers disconnect` | The session closes, the worker process ends and deletes its compiler directories. `clear` also deletes `remote-programs` on the client |
| A killed worker process left a directory behind | The next compiler that takes the same lock file deletes it |
| Idle session with `GUST_KEEPALIVE=off` | The session ends with the build, so nothing is kept. Every edit compiles in full |
| The client disconnects during an update | The worker stops that compiler |

### Isolation

Workers run Zig without a file system sandbox today, with a clean environment and a private directory. A kept compiler runs in the same way, so it needs no exception. It can read no more than an ordinary Zig compile on that worker.

### Protocol

The request is today's Zig action with one optional field: the state key and the idle limit. The answer gets one optional field: what the kept compiler did. There is no new frame.

**With fewer round trips ([PR 163](https://github.com/ywy50/gust/pull/163)).** That change sends small files along with the action and small patches along with the answer. Both take the store as a parameter. The worker passes the compiler's own store for programs, as it does here. A one-line edit then needs one round trip instead of three. The two changes touch the same functions but not the same messages.

## Settings

None. `GUST_ZIG_KEEP=on` turns on kept compilers and `GUST_ROUTE=remote` sends the work to workers. `auto` and `local` keep compilers on the client, as before.

## Failure handling

Every rule for [kept compilers on the client](zig-fast-edits.md#failure-handling) also holds on the worker.

| Problem | Compiler on the worker | The step |
| --- | --- | --- |
| The set of inputs, or an input other than Zig source, changed | Restarted | Compiles in full on that worker |
| The toolchain changed during the update | Stopped | Built as usual |
| Crash, output on stderr, unknown message or a file that was not listed | Stopped | Built as usual |
| A source changed on the client during the update | Kept. Its sources are the ones it was sent | The client discards the program and builds as usual |
| Compile error | Kept for the fix | The client compiles for the diagnostics. If that succeeds, the next request tells the worker to start over |
| Lost connection | Ends with its worker process, or is stopped | Another worker, then the client |
| Damaged or missing patch base | Kept | The stream fails, and the step goes to another worker or the client |

The worker releases Zig's idle lock after every update. A program from a kept compiler is never saved under an action key, never reported to the result directory and never used for another build.

## Implementation steps

1. This design.
2. Use `internal/kept` inside a process, with machine-wide limits and sources staged by the caller.
3. Keep compilers on workers for `GUST_ROUTE=remote`, with the preference, traces, offline tests and a live check.
4. Later, in the scheduler: choose between client and worker in `auto`, and add the cache-only route. It [needs these facts](#what-the-scheduler-has-to-know).

### What the scheduler has to know

- Where the state of this step is: the client, a named worker or nowhere.
- How long this step took with and without state, on the client and on that worker.
- The time of one round trip and of sending a typical patch.
- How many jobs wait for the client and for that worker.

## Checks

- **Edits:** the 21 steps of the [client test](../../internal/app/keep_test.go) against a simulated worker. After each one, the program, its tests and the exit codes equal a clean plain build.
- **Reuse, from the compiler's own behavior:** the same process answers the edit, and reads far fewer bytes than it read for the full compile. Time plays no part.
- **Transfer:** only the changed source travels to the worker, and the program returns as a patch.
- **Failures:** a lost worker, a killed compiler, a busy worker and a source that changes during the update.
- **Separation:** two projects with equal sources, and two clients, use different compilers.
- **Nothing stored:** no new action record or output in the client's or the worker's cache, and no entry in the result directory.
- **Nothing left:** no process or compiler directory after `gust workers clear` or a killed worker process.
- **Live:** placement and reuse on two enrolled workers.

The [tests](../../internal/app/keep_remote_test.go) cover all of these. The live one is opt-in. Name a worker file of its own, and it repeats the 21 edits on those machines:

```sh
GUST_TEST_ZIG=zig GUST_TEST_STATE_CONFIG=/path/to/workers.json scripts/headless.sh go test -count=1 -v -run WorkerStateLive ./internal/app
```

### Live result

On 2027-01-03, the live test at revision `5899ee7` passed all 21 steps on two enrolled workers with Zig 0.17.1. It covers placement, reuse and behavior, not speed.

| Event | Count | Bytes the compiler read | Bytes received for a 13–14 MB program |
| --- | --- | --- | --- |
| `updated` | 20 | 8 to 1,032 | 3,505 to 61,570 |
| `started` | 10 | 46,230,260 to 46,309,924 | 1,542,666 to 1,678,398 |
| `compile errors` | 6 | Not reported | Not reported |

The program and its tests compiled on different machines. Every edit returned to the machine that had the compiler. At most 644 bytes went to a worker for one step. A first run stopped at step 20, because the test wrongly expected a changed build option to stay on the same worker. That step needs a new compiler, which can start on any of them.

## Measurement

No speed is claimed, and **no timed run has taken place**. The protocol is committed before the first one.

| Item | Plan |
| --- | --- |
| Question | After a one-line edit, which machine returns the program first? |
| Prediction | In the large program, a worker with a kept compiler is faster than a worker without one. In the small program, the client with a kept compiler is faster than any worker |
| Alternative | The transfer and the checks take longer than the compile work saved, so a kept compiler on a worker gains nothing |
| Evidence against the prediction | For either program, the 95% interval of the median paired difference includes zero or has the other sign |
| Conditions | Client with a kept compiler (`GUST_ROUTE=local`), worker with a kept compiler (`GUST_ROUTE=remote`), worker without (`GUST_ROUTE=remote`, `GUST_ZIG_KEEP` unset). Plain `zig build` is the baseline |
| Programs | Small: the program of the edit test. Large: [Gust's generated Zig project](../../scripts/projectcheck) as one program of at least 100,000 source lines. Record the exact size and seed |
| Operation | Change one number in one function body. 20 edits per session after one unmeasured edit that starts the compiler |
| Order and repetitions | 10 sessions per program. Each session runs all conditions in an order drawn from a recorded seed |
| Recorded for every build | Elapsed seconds, CPU seconds on client and worker, peak memory of the compiler, bytes sent and received, round-trip time to the worker, trace and exit status |
| Checks outside the timed part | The program behaves like a clean plain build. The trace names the expected machine and says `updated`. Failed sessions are published and excluded from the medians |
| Uncertainty | Paired differences within a session, with a bootstrap 95% interval over sessions |

## Out of scope

- Moving a compiler's state between machines. Zig [cannot load saved state](../research/incremental-builds.md#where-the-state-lives).
- Starting compilers on several workers ahead of an edit.
- Libraries, objects and programs with C code, as on the client.
