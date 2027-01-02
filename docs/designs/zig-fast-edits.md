---
kind: design
topic: keeping Zig's incremental compiler between builds
audience: contributors
status: in progress
---

# Fast Zig edits without watch mode

## Goal

After an edit, a plain `gust zig build` recompiles only the changed code. Zig can do that, but only inside a compiler that is still running. Gust therefore keeps that compiler running between two builds.

This page settles who owns the kept compiler, how a build finds it and when it stops. This is Zig's incremental compilation. The [parent design](incremental-builds.md#5-fast-zig-edits-without-watch-mode) sets the rules.

## Current behavior

Without this feature, an edit recompiles the whole program. Zig's own fast edits need `zig build -fincremental --watch`. The [experiments](../research/incremental-builds.md#driving-the-compiler-directly) show that Zig 0.17.1's compiler also accepts updates from another program, and what can go wrong.

## Design

### What a build does

With the setting on, each compile step takes the first row that applies.

| Situation | What happens | Trace |
| --- | --- | --- |
| Gust's cache has the exact result, for example after an undone edit | Restore it. The kept compiler stays idle | `hit` |
| The step is not supported, see [below](#supported-steps) | Ordinary build with cache and workers | `unkept` and the reason |
| The first build of this step in this project | Ordinary build with cache and workers | `unkept` |
| An edited step without a kept compiler | Start one. It compiles the whole program once, on the client | `kept`, `started` |
| An edited step with a kept compiler | Zig recompiles the changed code | `kept`, `updated` |

Starting a compiler only after the first edit keeps clean builds on the cache and the workers. It also avoids one kept compiler for every step of a large project.

### Who owns the compiler

A background **keeper** starts the compilers and is their parent. There is one keeper per Gust cache directory.

```mermaid
sequenceDiagram
    accTitle: Two builds use one kept Zig compiler
    participant A as gust zig build
    participant K as Keeper
    participant Z as Zig compiler
    participant B as Next gust zig build
    A->>K: Command and input hashes
    K->>Z: Start with -fincremental, then update
    Z-->>K: Result in a private directory
    K-->>A: Result path
    A->>A: Check the sources again, copy the program
    A-->>K: Accepted
    Note over K,Z: Idle until the time limit
    B->>K: Same command, new input hashes
    K->>Z: update
    Z-->>K: Result
    K-->>B: Result path
```

**Why not the existing worker keeper?** The [session keeper](sessions.md) passes open pipes to the next build and never sees what they carry. A compiler also needs a parent that can measure its memory, read its exit, kill it in the middle of an update and delete its directory. The new keeper copies the parts that fit: a private Unix socket, one owner chosen by a file lock, a start on demand and an exit when nothing is left.

### How a build finds it

- **Location.** `compilers/` in Gust's cache directory holds the lock, the socket and one private directory per compiler. Another `GUST_CACHE_DIR` has another keeper. Linux can reach the socket through an open directory, so a long path is no problem.
- **Identity.** A compiler is found by the SHA-256 of the project directory, the complete Zig command, the environment passed to Zig and the toolchain fingerprint. Another command or Zig version means another compiler. The old one is never asked again and stops at its limit.
- **Inputs.** The build sends the path, hash, size, time and inode of every input. The keeper compares them with the previous update and [restarts the compiler](#when-the-compiler-restarts) if an update cannot be trusted.

### Limits

| Limit | Value | At the limit |
| --- | --- | --- |
| Compilers | 4 | Stop the one unused for longest, but never one that this build already used. Otherwise compile as usual |
| Memory of all compilers, measured after each update | 4 GiB | Stop unused ones, longest first, then this one. Its result is still valid |
| Idle time | 10 minutes, or the value of the setting | Stop the compiler |

The keeper exits one second after its last compiler stops.

### How it stops

| Event | Result |
| --- | --- |
| Idle limit | The keeper kills the compiler and deletes its directory |
| `gust compilers stop` | The keeper stops every compiler and exits |
| Ctrl+C or a killed build during an update | The connection closes. The keeper kills that compiler, because its state is unknown |
| The keeper receives `SIGTERM`, `SIGINT` or `SIGHUP` | It stops every compiler and exits |
| The keeper is killed with `SIGKILL` | Linux kills its compilers, through the [parent death signal](https://man7.org/linux/man-pages/man2/PR_SET_PDEATHSIG.2const.html). The next keeper deletes the directories |

Kept compilers have no window, terminal or network port.

### Two builds at once

One compiler serves one build at a time. If another build is using it, the second build compiles as usual and traces `unkept`. It never waits. Builds of different steps or projects use different compilers.

A plain `zig build` is never blocked. The kept compiler writes only to its private directory, not to the project's `.zig-cache`.

An idle compiler also holds a shared lock on Zig's runtime library in the global cache, which [blocked plain Zig](../research/incremental-builds.md#driving-the-compiler-directly) after an edit to Zig's own library. The library is linked once, so the compiler no longer needs the lock. After every update the keeper releases all file locks of the compiler. If Linux refuses, for example under a strict `ptrace` policy, the keeper stops the compiler. A separate global cache would avoid the lock too, but each new compiler would first have to build the runtime library again.

### When the compiler restarts

| Change | Why an update is not enough |
| --- | --- |
| An input file was added or removed | Zig can [keep using an old generated module](../research/incremental-builds.md#limits-that-matter-to-a-cache) |
| A file other than Zig source changed, such as `@embedFile` data | Required by the design. Zig ignores [changed C sources](../research/incremental-builds.md#limits-that-matter-to-a-cache), for example |
| A file changed but has the same size, time and inode | Zig looks only at these three values |
| The compiler has exited | There is nothing to update |

Changed arguments, build options or toolchains select another compiler.

### Keeping the output local

The kept compiler changes its program in place, so Gust copies it to `.zig-cache/o` under a name made from its contents before Zig's build system sees it. The copy bypasses Gust's store. The code path has no access to the worker pool other than its client job slots.

### Supported steps

Executables and tests for x86-64 Linux, in debug mode, on Zig 0.17, built on x86-64 Linux. A step with C sources, native libraries, objects, the LLVM backend or an option that Gust does not know compiles as usual. So does a step that chooses incremental compilation itself in `build.zig`.

## Settings

`GUST_ZIG_KEEP` is the only setting. It is off by default. `on` uses the 10 minute idle limit, and a duration from `1s` to `24h` sets another. Without it, a build never starts or contacts a keeper.

## Failure handling

Gust discards the kept compiler's result in each of these cases, traces the reason and builds the step as usual.

| Problem | Kept compiler |
| --- | --- |
| A source changed during the update | Stopped |
| Crash, output on stderr, unknown message or missing program | Stopped |
| Zig reads a file that Gust did not list | Stopped |
| Compile error, and the ordinary compile reports one too | Kept for the fix |
| Compile error, but the ordinary compile succeeds | Stopped |

Diagnostics always come from the ordinary compiler.

## Implementation steps

1. Record the [experiments](../research/incremental-builds.md#driving-the-compiler-directly) with Zig 0.17.1.
2. Add the keeper and its client in their own package, with a stand-in compiler for tests.
3. Connect them to `gust zig build` behind the setting, with traces and `gust compilers`.
4. Run the [measurement](#measurement).

## Checks

One [end-to-end test](../../internal/app/keep_test.go) edits a project and compares each build with a clean plain build: changed body, new function, changed type, new file, deleted file, error, fix, undo, changed `@embedFile` data and changed build options. It also checks that the kept compiler did the work, that the store and workers received nothing, that no process is left after the idle limit, Ctrl+C or a kill, and that a plain `zig build` runs while a compiler is kept.

## Measurement

No speed is claimed. This protocol is committed before the first timed run, and **no timed run has taken place**.

| Item | Plan |
| --- | --- |
| Prediction | For a one-line edit of a function body, the median elapsed time of `gust zig build` with `GUST_ZIG_KEEP=on` is lower than with the setting off, on both projects |
| Alternative | The time is equal or higher, because checking, copying and linking the program cost more than the compile work saved |
| Evidence against the prediction | The 95% interval of the median paired difference includes zero or favors the setting being off, on either project |
| Controlled change | `GUST_ZIG_KEEP=on` or unset. The Gust revision, Zig 0.17.1, project, edit and workers (`off`) stay fixed |
| Baselines | Plain `zig build`, and `gust zig build` without the setting. Both are measured runs |
| Projects | The program of the [end-to-end test](#checks), and [Gust's generated Zig project](../../scripts/projectcheck) at its default size. Record the source lines of both |
| Operations | First build, first edit (starts the compiler), 20 further body edits, an undone edit, an edit that adds a file, and a build without an edit. Report each one separately |
| Repetitions and order | 20 sessions per project. Each session runs the three variants on fresh copies, in an order drawn from a recorded seed |
| State | Empty project and Gust caches, warm Zig global cache, no other load. Use the exclusive mode of the machine's queue |
| Recorded for every command | Elapsed seconds, CPU seconds of the build and, separately, of the kept compiler, peak resident memory of both, bytes written, exit status and trace |
| Checks after each timed command | Program output and exit code equal a clean plain build. The trace says `kept` and `updated` for each later edit. A session that fails either check is published and excluded from the medians |
| Uncertainty | Paired differences within a session, with a bootstrap 95% interval over the sessions |
| Costs to report beside any gain | The slower first edit, and the memory a kept compiler holds while idle |

## Out of scope

- **Starting the compiler in the background after a clean build.** It would make the first edit fast too, at the cost of a second compile that may never be used.
- **Libraries, objects and programs with C code.** Zig does not update native inputs.
- **Retire this** once `zig build` [keeps its own compiler](../research/incremental-builds.md#zig-keeps-and-expands-incremental-compilation) without `--watch`.
