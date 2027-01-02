---
kind: design
topic: native incremental builds together with caching and workers
audience: contributors
status: in progress
---

# Keep each language's incremental builds and add Gust around them

## Goal

After an edit, the language's own incremental compiler rebuilds the changed code on the client. Gust's cache and workers supply the rest. Zig comes first. This design covers `--watch` and incremental builds, which the [Zig worker design](zig-workers.md#out-of-scope) leaves out.

## Current behavior

The [research](../research/incremental-builds.md) records the sources and local tests.

| Build | Today |
| --- | --- |
| `gust zig build` with a compiler command of 30 KiB or more | [Cached and distributed](#1-long-zig-commands) like shorter commands |
| `gust zig build` with `--watch`, `--webui`, `--fuzz` or `--listen` | Passed to Zig as a whole, with [one `pass` event](../contracts/cli.md#zig-builds-without-the-cache) |
| `gust zig build -fincremental`, or a step that sets `incremental = true` in `build.zig` | Zig compiles the step, with one `pass` event per step |
| `gust cargo build`, crate sent to a worker | `-C incremental` is removed. This changes the output. Only `CARGO_INCREMENTAL=1` keeps the crate on the client, other explicit Cargo settings do not |
| `gust cargo build` with sccache installed | `CARGO_INCREMENTAL=0` unless the user configured incremental builds. Text traces show it, JSON traces do not |
| `gust make`, `gust go build` | The tool's own incremental build works |

## Design

### Rules for every language

1. An explicit user or project setting always wins.
2. Without one, compile a unit on the client when it has local incremental state. A worker may compile it when it has none.
3. Trace every decision that skips caching, distribution or incremental mode, with its reason.
4. Never store or send an output from a kept Zig compiler.
5. Where a tool already combines incremental builds with its own cache, leave both alone.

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

Accept `--watch`, `--webui`, `--fuzz` and the build server when `-fincremental` is absent. Zig starts an ordinary compiler for each rebuild, so the existing shim, cache and workers apply. Check what Gust keeps for a whole build, such as the library fingerprint, because a watch session can outlive a change to it.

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

### 6. Rust incremental builds

1. On workers, replace the directory in `-C incremental` with a new empty one instead of removing the option.
2. Honor every explicit setting: environment variables, profiles and `build.incremental`.
3. Keep a crate with local state on the client.
4. With sccache 0.20 or later, leave workspace crates incremental and cache the others. Report any override in JSON traces.
5. Measure returning the worker's state to the client. Ship it only if the next edit gains more than the transfer costs.

### 7. Incremental builds in every language

Add one automated check per supported language that compares Gust with the plain tool. **Implemented.** [`make incrementalcheck`](../cookbook/verification.md#incremental-builds-in-every-language) runs them, and [the results](../cookbook/verification.md#what-is-verified) list the tested versions. Rust and Zig have their own tests.

| Language | After an unchanged second build | After one edit |
| --- | --- | --- |
| C and C++ | No compiler runs | One source file compiles |
| Go | No compiler runs | The package and the dependants Go selects compile |
| Swift, Java, Kotlin, Scala, C# | The tool reports the work as up to date | The tool reports the same recompiled units as without Gust |
| C3 | The program is a `hit` | The program compiles |
| Hare | No module compiles | The module and the dependants Hare selects compile |

## Settings

None for steps 1 to 4, 6 and 7. Step 5 needs one opt-in setting, named when it is built.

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
2. Trace every skipped Zig build.
3. Zig watch builds.
4. Get ready for Zig 0.18, which is not released yet.
5. Fast Zig edits without watch mode.
6. Rust incremental builds.
7. Incremental builds in every language. Done.

## Checks

- **Long commands:** a program with 400 modules is a `hit` on its second clean build, on Zig 0.17.1 and 0.16.0. Altered and foreign argument files reach Zig unchanged.
- **Watch:** edit, undo, compile error, fix, edit during a compile, changed `build.zig`, Ctrl+C and worker loss. Undoing an edit is a `hit`. Run on a filesystem with changing timestamps and on tmpfs.
- **Kept compiler:** every edit matches the behavior of a clean plain build, including edited C and generated files. A test proves that no output reaches the store or a worker.
- **Rust:** a distributed dev build equals plain Cargo byte for byte. Every explicit setting is honored. After an edit, the edited crate compiles on the client and the dependencies do not compile.

## Measurement

Commit a protocol before the first run. Compare the plain tool with Gust for a first build, a one-line edit, an undone edit and a clean checkout, with zero and four workers. Include the edit that follows a cached or distributed first build, where Gust could be slower. Record memory for kept compilers.

## Out of scope

- Splitting one compilation across machines ([decision 0001](../decisions/0001-compiler-boundary.md)).
- Moving a Zig compiler's state between machines. Zig cannot load saved state.
- A second cache in front of Gradle, sbt, Maven, SwiftPM or managed .NET compilers.

## Open questions

- When is a distributed first build worth a slower first edit? The Rust measurements in step 6 answer this first.
- How much memory do kept Zig compilers need on large projects? Step 5 measures it.
