---
kind: design
topic: selective rebuilds and incremental compilation together with caching and workers
audience: contributors
status: in progress
---

# Selective rebuilds and incremental compilation

## Goal

After an edit, the language's own compiler redoes only the changed code on the client. Gust's cache and workers supply everything else. Zig comes first. This design covers `--watch` and incremental compilation, which the [Zig worker design](zig-workers.md#out-of-scope) leaves out.

**Two different things save work after an edit:**

- **Selective rebuild:** the build tool skips unchanged files, packages and crates. Each changed one compiles in full. Workers can do that.
- **Incremental compilation:** the compiler skips unchanged code inside a file, crate or program, using state from its last run. Today that state exists on the client only, so **workers cannot do this yet**. [Step 8](#8-incremental-compilation-on-workers) adds it.

The [language contract](../contracts/languages.md#what-an-edit-recompiles) lists both for each language.

## Current behavior

The [research](../research/incremental-builds.md) records the sources and local tests.

| Build | Today |
| --- | --- |
| `gust zig build` with a compiler command of 30 KiB or more | [Cached and distributed](#1-long-zig-commands) like shorter commands |
| `gust zig build` with `--watch`, `--webui`, `--fuzz` or `--listen` | [Cached and distributed](../contracts/cli.md#zig-builds-that-wait-for-edits) |
| `gust zig build -fincremental` with `--watch`, `--webui`, `--fuzz` or `--listen` | Passed to Zig as a whole, with [one `pass` event](../contracts/cli.md#zig-builds-without-the-cache) |
| `gust zig build -fincremental`, or a step that sets `incremental = true` in `build.zig` | Zig compiles the step, with one `pass` event per step |
| `gust cargo build`, crate without compiler state | [Cached and distributed](#6-rust-incremental-compilation). A worker compiles the whole crate. It starts from an empty incremental directory, as a clean Cargo build does |
| `gust cargo build`, crate with compiler state on the client or an explicit `incremental = true` | rustc compiles it incrementally on the client |
| `gust cargo build` with sccache 0.20 or later installed | sccache caches the other crates. Workspace crates stay incremental |
| `gust cargo build` with an older sccache installed | `CARGO_INCREMENTAL=0` unless the user configured incremental compilation, with one [`wrapper` event](../contracts/cli.md#rust-incremental-compilation) |
| `gust make`, `gust go build` | The tool's own selective rebuild works, with and without workers |

## Design

### Rules for every language

1. An explicit user or project setting always wins.
2. Without one, compile a unit on the client when it has compiler state there. A worker may compile it in full when it has none.
3. Trace every decision that skips caching, distribution or incremental compilation, with its reason.
4. Never store or send an output from a kept Zig compiler.
5. Where a tool already combines incremental compilation with its own cache, leave both alone.

### 1. Long Zig commands

The shim forwards `COMMAND @FILE` to the coordinator. The coordinator expands it only if the file is in the build's `args` directory, its name matches the SHA-256 of its contents and it has the quoting Zig writes. The expanded arguments follow the ordinary path and produce the ordinary key. Anything else runs the original command and is traced.

**Implemented** in [argfile.go](../../internal/zig/argfile.go). Details the sources settle:

- **The `args` directory** is the one beside the `--cache-dir` named inside the file, because Zig writes both from the same path. A copy in another directory is refused.
- **Only hashed bytes are used.** Gust opens the file once, without following a symbolic link, and never returns to it. A change during the read fails the hash check.
- **A single quote, or a backslash that is not before a double quote, stays with Zig.** Zig's reader [changes these arguments](../research/incremental-builds.md#long-compiler-commands), so the expanded command would differ from what Zig compiles.

The [tests](../../internal/zig/argfile_test.go) cover quoting and files that change while being read. The [build test](../../internal/app/long_commands_test.go) covers 400 modules on the client, from the cache and on a simulated worker, and compares every refused file with plain Zig.

### 2. Trace every skipped Zig build

**Implemented.** Report one `pass` event with a reason when Gust hands over a whole Zig command. Report one per compile step for `-fincremental`, including a step that sets it in `build.zig`. For this, `-fincremental` without a long-running mode goes through the shim, which starts Zig's own compiler with the original arguments. Commands that compile nothing in the project, such as `--help` and `--fetch`, have no event.

A [test](../../internal/app/zig_pass_test.go) compares the events with the compiler commands that Zig prints with `--verbose`.

### 3. Zig watch builds

**Implemented.** Accept `--watch`, `--webui`, `--fuzz` and the build server when `-fincremental` is absent. Zig starts an ordinary compiler for each rebuild, so the existing shim, cache and workers apply. `--time-report` stays with Zig, because it forces full rebuilds and needs a report that only a fresh compile produces.

A watch session can outlive a change to what Gust looks up once per build:

| Kept for the build | After a change during the session |
| --- | --- |
| Zig, its library, the native target and the CPU | Each step waits for [a check](../../internal/zig/shared.go) that began after Zig asked for it. Steps that arrive during a check share the next one. Any difference sends the step to Zig. A local or worker result is checked again before Gust stores it |
| Zig and its library on a worker | The [worker](../../internal/worker/server.go) checks them again after each compile. Any difference rejects the result, and the client compiles |
| Fingerprint of the library | Remembered on disk only if every file is at least two seconds old. Two quick edits can leave the same file times |
| Source hashes and imports | Reused only while size, times, inode and mode match and the file was at least two seconds old when read |
| Zig's build runner | It keeps running, as in plain Zig. Zig 0.17 reruns an edited `build.zig`, and its compile is cached like any other |
| Worker connections | A failed job compiles on the client. The [pool](../../internal/fleet/schedule.go) can keep avoiding that worker until the session ends |
| Socket and temporary directories | One private directory until the session ends |

`-fincremental --watch` stays with Zig. Serving its first build from the cache would leave Zig without state, so the first edit would need a full compile. Add that only if measurements favor it.

### 4. Get ready for Zig 0.18, which is not released yet

Prepare for the [changes already in Zig's development code](../research/incremental-builds.md#zig-018). Test development builds early, without caching them. Once 0.18 is out, follow the [new version guide](../cookbook/zig-version.md).

### 5. Fast Zig edits without watch mode

Gust keeps the compiler running between ordinary `gust zig build` commands and sends it the next update. Zig plans this itself without a date. Retire Gust's version when Zig's works.

- **Opt-in**, because the program's bytes differ from an ordinary build.
- **Start with** debug builds for x86-64 Linux on Zig 0.17, with no C sources or native link inputs.
- **Restart the compiler** when its arguments, toolchain, set of input paths or any non-Zig input changes.
- **Copy outputs out** of the compiler's directory. Zig modifies its own copy in place.
- **Limit** the number, memory and idle time of kept compilers. Stop them with `gust` and never leave one holding a lock another Zig process needs.

### 6. Rust incremental compilation

This step keeps incremental compilation working on the client and makes workers give the bytes of a clean Cargo build. It does not make a worker compile incrementally.

**Items 1 to 4 are implemented.** The [build check](../../scripts/rustcheck/incremental_test.go) compares a workspace with plain Cargo on a simulated worker.

1. **On workers, rustc gets a new empty directory** at the path Cargo chose. It exists only inside that job's sandbox directory, which the worker deletes after success, errors and cancellation. State is never stored or sent back. The option is part of the action key, so results from before this change are not reused for incremental crates. Keys of nonincremental crates are unchanged.
2. **An explicit `true` keeps the crate on the client.** Gust reads `CARGO_INCREMENTAL=1`, `CARGO_BUILD_INCREMENTAL`, `CARGO_PROFILE_<NAME>_INCREMENTAL`, `build.incremental` and `profile.<name>.incremental`. A setting for `release` does not affect `dev`, or the reverse. Cargo itself applies an explicit `false`. Those crates are nonincremental and can be cached and distributed. `--config` leaves the whole build to Cargo.
3. **A crate with local state stays on the client**, without a dependency scan. A crate has state when both are true:
   - Its dependency file exists in the target directory, so this job ran there before.
   - `incremental/<crate name>-*` holds a finished session that this rustc version can read. Unfinished sessions, missing dependency graphs and other compiler versions do not count. Files that Gust cannot read or whose format it does not know do count. Gust stores a local result only when nothing counts as state.
4. **With sccache 0.20 or later**, Gust sets `SCCACHE_ALLOW_INCREMENTAL=1`. Older versions still get `CARGO_INCREMENTAL=0`, so that they can cache workspace crates. JSON traces report this as a `wrapper` event.
5. **Open:** measure returning the worker's state to the client. Ship it only if the next edit gains more than the transfer costs.

**The first edit after a distributed or cached build compiles the edited crate in full**, because the client has no state for it. Plain Cargo would reuse its state, so Gust can be slower for that one edit. With automatic routing an idle client compiles the crate itself and keeps the state, and later edits are incremental. `GUST_ROUTE=remote` keeps sending such a crate to workers, so it never gains state until [step 8](#8-incremental-compilation-on-workers) keeps it there.

**Names are shared.** Gust does not compute the hash in the state directory's name. A program and a library of the same name, or all build scripts, therefore count as one crate once they have been built.

### 7. Selective rebuilds in every language

Add one automated check per supported language that compares Gust with the plain tool. It counts compiled files, packages or crates. It does not test incremental compilation.

**In progress.** [`make rebuildcheck`](../cookbook/verification.md#selective-rebuilds-in-every-language) runs the checks and lists which languages are verified. Rust and Zig have their own tests.

| Language | After an unchanged second build | After one edit |
| --- | --- | --- |
| C and C++ | No compiler runs | One source file compiles |
| Go | No compiler runs | The package and the dependants Go selects compile |
| Swift, Java, Kotlin, Scala, C# | The tool reports the work as up to date | The tool reports the same recompiled units as without Gust |
| C3 | The program is a `hit` | The program compiles |
| Hare | No module compiles | The module and the dependants Hare selects compile |

### 8. Incremental compilation on workers

**Required, not implemented yet.** A worker redoes only the changed code inside a file, crate or program, as the client's compiler does. The compiler state stays on the machine that created it, and the next edit goes to that machine.

| Language | Where the state stays | What is known |
| --- | --- | --- |
| Rust | In a directory on the worker | `rustc` [accepted a copied state directory](../research/incremental-builds.md#rust) at the same source path with the same compiler. Two large crates needed 3.6–4.7 GB, so moving it for every edit is too slow |
| Zig | In the memory of a compiler that keeps running on the worker | Zig [cannot load saved state](../research/incremental-builds.md#where-the-state-lives). Step 5 keeps such a compiler on the client. The worker uses the same approach |

**The scheduler decides where an edit compiles.** A small edit can finish sooner on the client than the network trip takes. It compares where the state is, the expected compile time with and without it, the network trips and how busy each machine is.

| Route | Where an edit compiles |
| --- | --- |
| `auto` (default) | On the client or a worker, whichever the scheduler expects to finish first |
| `local` | On the client. Workers are not used |
| Cache only, a new route | On the client. Results that workers already have are still used. Today `local` skips them |
| `remote` | On the most suitable worker: first the one that has the state, otherwise one that compiles in full and keeps its state for the next edit |

Rules:

1. The worker that has the state is a preference, never a requirement. If it is busy, lost or has dropped the state, another machine compiles in full.
2. The state belongs to one client, project, target, compiler and set of options. Nobody else can use it.
3. An output that depends on earlier edits never enters a cache and is never offered to another build. Every such output must behave like a clean build.
4. Limit the state's disk space, memory and idle time on each worker, and delete it with `gust workers clear`.
5. Trace whether a compile reused state, on which machine, and why not.

## Settings

None for steps 1 to 4, 6 and 7. Step 5 needs one opt-in setting, named when it is built. Step 8 uses `GUST_ROUTE` and adds the cache-only route.

## Failure handling

| Problem | Result |
| --- | --- |
| Argument file missing, changed or unfamiliar | Zig runs the original command |
| Source edited while it compiles | Discard the result and rebuild, as in ordinary builds |
| Worker lost during a watch session | Compile on the client and continue watching |
| Kept compiler crashes or reports an inconsistent error | Run an ordinary compile and show its diagnostics |
| Ctrl+C | Every compiler and connection of the session ends |

## Implementation steps

The [plan](../roadmaps/plan.md#native-incremental-builds) tracks these. Steps 1 to 3 come first. Step 6 is independent and fixes an output difference, so it can merge at any time.

1. Long Zig commands. Done.
2. Trace every skipped Zig build. Done.
3. Zig watch builds. Done.
4. Get ready for Zig 0.18, which is not released yet.
5. Fast Zig edits without watch mode.
6. Rust incremental compilation. Done except for returning the worker's state.
7. Selective rebuilds in every language.
8. Incremental compilation on workers. First Rust with `remote`, then Zig with `remote`, then the scheduler's choice in `auto` and the cache-only route.

## Checks

- **Long commands:** a program with 400 modules is a `hit` on its second clean build, on Zig 0.17.1 and 0.16.0. Altered and foreign argument files reach Zig unchanged.
- **Watch:** edit, undo, compile error, fix, edit during a compile, changed `build.zig`, Ctrl+C and worker loss. Undoing an edit is a `hit`. Run on a filesystem with changing timestamps and on tmpfs. [Automated](../cookbook/verification.md#zig-builds-that-wait-for-edits), together with an edited Zig library, C sources, the web interface, fuzzing and the build server.
- **Kept compiler:** every edit matches the behavior of a clean plain build, including edited C and generated files. A test proves that no output reaches the store or a worker.
- **Rust:** a distributed dev build equals plain Cargo byte for byte, except for the [random characters](../research/incremental-builds.md#rust) in which two plain builds differ too. Every explicit setting is honored. After an edit, the edited crate compiles on the client and the dependencies do not compile.
- **Workers with compiler state:** after a one-line edit, the trace and the compiler's own report show that the worker reused its state and did not compile the whole unit. Every edit, undone edit, error and fix behaves like a clean build. A lost, busy or cleared worker leads to a full compile elsewhere. Two clients and two projects never share state. No such output reaches a cache.

## Measurement

Commit a protocol before the first run. Compare the plain tool with Gust for a first build, a one-line edit, an undone edit and a clean checkout, with zero and four workers. Include the edit that follows a cached or distributed first build, where Gust could be slower. Record memory for kept compilers.

## Out of scope

- Splitting one compilation across machines ([decision 0001](../decisions/0001-compiler-boundary.md)).
- Moving a Zig compiler's state between machines. Zig cannot load saved state. Step 8 leaves it where it is.
- A second cache in front of Gradle, sbt, Maven, SwiftPM or managed .NET compilers.

## Open questions

- When is a distributed first build worth a slower first edit? The Rust measurements in step 6 answer this first.
- Should a watch session reconnect to a worker that comes back? Today it compiles on the client until you restart it.
- How much memory do kept Zig compilers need on large projects? Step 5 measures it.
