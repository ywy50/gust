---
kind: research
topic: Zig build internals, scheduling and file copies
audience: contributors
date: 2026-12-31
---

# Zig build internals, scheduling and file copies

Read 2026-12-31. **Tested** = local experiment.

## Zig

### Measuring simultaneous compilation

**Rebuilds, 2027-01-02.** The [README's 59 ms result](../reports/warm-builds.md) used zero workers. The [client store lookup](../../internal/app/app.go) precedes [worker discovery](../../internal/fleet/discovery.go). With an [unopened SSH gateway](../../internal/fleet/gateway_queue.go) a free local slot can start compiling before a directory lookup. A connected gateway can return a result from a known holder. The [directory](../designs/result-index.md) stores a hint, and retrieval rechecks the bytes. The [earlier forced-worker test](../reports/worker-cache-discovery.md#distributed-comparison) increased reuse while increasing elapsed time. It remains necessary to measure the clean client separately from the warm local restore and from a first build with new inputs.

**Larger inputs, 2027-01-02.** The [flat 1,024-field record](../reports/compilation-cost.md#calibration-for-fewer-large-programs) failed during evaluation of the inline field loop in the Zig 0.17.1 standard library's `json/static.zig`. Separate 256-field record types compiled. Parsing several separately typed records in one program allows more validation code without changing Zig or raising the compiler evaluation limit. Measure the cost before classifying the program as heavier.

**Fewer large programs, 2027-01-02.** The [16-program release test](../reports/routing.md#release-builds--doptimizereleasefast) measured a 51.5 to 37.5 second change in a single round on a four-slot client with open sessions and different scheduling behavior. It cannot establish today's default distribution on a 32-slot client. The [JSON calibration](../reports/compilation-cost.md) measured plain Zig only. Compare a more expensive parser with real automatic routing at and beyond the available parallelism.

**Allocation under load, 2027-01-02.** The [baseline](https://github.com/ywy50/gust/blob/e84b9606fcc71e968751a863264f1da10906c3da/internal/fleet/route.go#L46-L57) and [candidate](https://github.com/ywy50/gust/blob/4b3a39732bab0bec256472e16266194f8c478abd/internal/fleet/route.go#L46-L57) use the same graph capacity calculation. [Numeric enrollment](../../internal/fleet/range.go) represents a range by one string. Above 256 workers the budget counts only that string. [The existing test](../../internal/fleet/range_test.go) deliberately protects against asking Zig to start billions of local jobs. The [pool](../../internal/fleet/schedule.go) can still reserve individual members lazily. Distinguish concurrency exposed by the graph from the allocation of ready jobs that reach the pool.

**Follow-up sizing, 2027-01-02.** The [four larger default builds](../reports/cache-discovery/sustained.jsonl) completed 33.88 to 36.55 programs per second at 2,048 and 4,096 programs. Each program cost about 0.634 to 0.643 seconds of aggregate client CPU time, including the build system. At the fastest observed rate, 120 seconds requires at least ceiling(120 × 2,048 / 56.027748) = 4,387 programs. Rounding up to the next power of two gives 8,192 as an initial observation. This estimates duration only.

At the required 25% worker share, workers must collectively deliver at least one new program for every three delivered by the client. At 85% of 32 CPUs and 0.634 CPU seconds per client result, that suggests about 43 client and 14 worker results per second. This is a planning estimate. Cost per job, machine speeds and time in the scheduler can change. The 1.38% figure from the [earlier direct test](../reports/worker-cache-discovery.md) used a different client and included supporting actions. No fixed program count guarantees a change in the fraction delivered by workers.

Checked 2027-01-02. Linux exposes process arguments through [proc_pid_cmdline](https://man7.org/linux/man-pages/man5/proc_pid_cmdline.5.html), and CPU ticks, process identity and start time through [proc_pid_stat](https://man7.org/linux/man-pages/man5/proc_pid_stat.5.html). [Go monotonic time](https://pkg.go.dev/time#hdr-Monotonic_Clocks) can measure elapsed intervals within each process. Independent clocks need a measured alignment bound. All four allocated VMs reported four CPUs and 100 clock ticks per second. Cumulative CPU for the whole VM cannot stand in for CPU spent in the experiment's compilers.

Verified 2027-01-02 on the [baseline](https://github.com/ywy50/gust/blob/e84b9606fcc71e968751a863264f1da10906c3da/internal/fleet/route.go#L44-L57) and [candidate](https://github.com/ywy50/gust/blob/4b3a39732bab0bec256472e16266194f8c478abd/internal/fleet/route.go#L44-L57). Initial parallelism and the eventual number of worker streams are separate. After the first stream opens, the [pool](https://github.com/ywy50/gust/blob/4b3a39732bab0bec256472e16266194f8c478abd/internal/fleet/pool.go#L235-L245) allows up to twice the reported CPU count in streams by default. The [Zig race](https://github.com/ywy50/gust/blob/4b3a39732bab0bec256472e16266194f8c478abd/internal/fleet/route.go#L204-L258) can still finish on the client when a local slot becomes free. The winning location cannot establish how far a competing compiler got.

Checked 2027-01-02. [Gust's capacity calculation](../../internal/fleet/route.go) adds the client slots and the configured capacity of each enrolled worker. With 32 local slots and four single-slot workers this gives a default budget of 36 jobs. [Argument handling](../../internal/app/app.go) preserves an explicit job count. Growing a graph can extend the queue without widening it. The [160-program study](../reports/worker-cache-discovery.md#where-the-work-ran) found 229 new worker completions against 16,053 local ones with discovery. These totals cannot establish overlap or CPU cost.

Linux [process accounting](https://man7.org/linux/man-pages/man5/proc_pid_stat.5.html) exposes CPU ticks and process start time. [Control groups](https://docs.kernel.org/admin-guide/cgroup-v2.html) report cumulative CPU usage for a group, including children that have exited. A whole VM's CPU includes unrelated work. Sampling only surviving Zig processes can miss short compilations. Use [monotonic intervals](https://man7.org/linux/man-pages/man2/clock_gettime.2.html) on the controller. Different kernels have different clock origins. A shared interval needs bounded observations from each participant. Trace durations include waiting and transfer. Whether four VMs sustain compilation on this workload remains unverified.

### Concatenated embed paths

Checked 2027-01-01 in both installed language references, [Zig 0.16.0](https://ziglang.org/documentation/0.16.0/#embedFile) and [Zig 0.17.1](https://ziglang.org/documentation/0.17.1/#embedFile). `@embedFile` takes a compile-time byte slice and resolves relative paths from the containing source. Both releases document `++` as array concatenation when both lengths are known at compile time. [Zig string literals](https://ziglang.org/documentation/0.17.1/#String-Literals-and-Unicode-Code-Point-Literals) contain UTF-8 bytes. Joining the contents of plain, unescaped quoted strings preserves those exact bytes.

The [generated graph](../../scripts/projectcheck/generate.go) reads the same file with a literal and with `@embedFile("café " ++ "data.txt")`. The [scanner](../../internal/zig/source.go) previously stopped at the first operator. Neither variable resolution nor Zig escape evaluation is needed for this case. The [worker](../../internal/worker/server.go) reconstructs a plan from staged inputs and compares keys before compilation.

### Cold toolchain identity

Checked 2027-01-01 against installed Go 1.27.5, Zig 0.17.1 and the [0.10.1 fingerprint](https://github.com/ywy50/gust/blob/v0.10.1/internal/zig/fingerprint.go). The compiler accounts for 185,530,576 of the [225,942,955 pure Zig bytes](../reports/toolchain.md). The full library has 19,516 files totaling 187,863,160 bytes. A cold mixed build streams the compiler twice, once before each library. Both streams begin with the same framed executable bytes. The two metadata keys use different version strings.

[Go's hash.Cloner](https://pkg.go.dev/hash#Cloner) copies an independent state. It can be unavailable or return an error. State can contain input bytes, so keep it in memory. [os.ReadDir](https://pkg.go.dev/os#ReadDir) sorts each directory by name. Visiting children in those slots gives [WalkDir order](https://pkg.go.dev/io/fs#WalkDir) without a global sort. [DirEntry.Info](https://pkg.go.dev/io/fs#DirEntry) can describe a symlink or an earlier observation, so check regular files and compare a fresh walk before publishing.

The [Go memory model](https://go.dev/ref/mem#Channel_communication) orders an unbuffered receive before the matching send completes. With two alternating buffers, sending the second waits until the consumer finishes hashing the first. In a local probe on 2027-01-01, three runs of eight fresh pure fingerprints each gave median times of 124 ms sequential and 98 ms with two 256 KiB buffers. Doubling them again saved less than 1 ms. CPU cost varied. These are component timings on a shared Ryzen 9 7950X, with the Zig files already in the OS page cache.

Moving the second walk after hashing leaves more time for a file to change between inspection and open. On Linux, [open(2)](https://man7.org/linux/man-pages/man2/open.2.html) documents that `O_NOFOLLOW` rejects a symlink at the final path component, and `O_NONBLOCK` avoids waiting for a FIFO writer while regular files still use ordinary I/O. [Go's Unix file implementation](https://go.dev/src/os/file_unix.go) also avoids toggling nonblocking mode when it was requested at open. Checked 2027-01-01 on Go 1.27.5. An additional descriptor stat cost about 4.5 MB of heap per fresh mixed lookup in two four-iteration trials. The flags plus stat reduced mean wall time from 355 to 327 ms in that probe.

### Timing a delegated action

Checked 2027-01-01 against the [Zig build system guide](https://ziglang.org/learn/build-system/) and the installed release sources, [0.16.0 build runner](https://codeberg.org/ziglang/zig/src/tag/0.16.0/lib/compiler/build_runner.zig) and [0.17.1 Maker](https://codeberg.org/ziglang/zig/src/tag/0.17.1/lib/compiler/Maker.zig).

Gust [reports a pass](../../internal/app/trace.go) before the shim executes Zig. On the [Capstone graph](https://github.com/allyourcodebase/capstone/blob/d4e27853155e7b52605100aa4b63ad7865cceffc/build.zig) with dynamic linking, the `cstool` pass reported zero milliseconds. Zig's `--summary all` reported 108 ms for that executable. The [Gifsicle graph](https://github.com/allyourcodebase/gifsicle/blob/76e9f4c4ecbc37bc1d42be91be6d2e571249ade9/build.zig) exposed a different cause, an unsupported versioned shared object argument.

Both runners truncate successful step durations to whole units from nanoseconds through minutes. Treat 108 ms as at least 108 ms and less than 109 ms. A reused dependency can appear repeatedly in the tree. Only a unique timed compile line can be attributed to a named pass. Step times can overlap and include any work before delegation.

The compiler clocks in [0.16.0](https://codeberg.org/ziglang/zig/src/tag/0.16.0/lib/std/Build/Step.zig) and [0.17.1](https://codeberg.org/ziglang/zig/src/tag/0.17.1/lib/compiler/Maker/Step.zig) start at the compiler update after prerequisites. A `diffoscope` comparison of two clean plain Capstone builds found identical shared libraries but different 32-hex cache IDs in the ELF `DT_RUNPATH` for `cstool`, even with one job and a fixed `SOURCE_DATE_EPOCH`.

### Native CPU query on an empty Zig cache

Checked 2027-01-01 using the installed release sources. Both [0.16.0](https://codeberg.org/ziglang/zig/src/tag/0.16.0/lib/std/Target/Query.zig) and [0.17.1](https://codeberg.org/ziglang/zig/src/tag/0.17.1/lib/std/Target/Query.zig) implement `Target.Query.fromTarget` by expanding model dependencies, then computing feature additions and removals. `zig targets` lists unexpanded model features. On this host its model omitted AES even though Zig's native query printed just the model name. Subtracting these two lists directly would give the wrong CPU argument.

The same Zig query functions run at compile time with a fixed allocator. An experiment on Linux x86-64 wrote both lines through Zig's Linux [write and exit wrappers](https://codeberg.org/ziglang/zig/src/tag/0.17.1/lib/std/os/linux.zig) from a dedicated entry point. Both installed compilers accepted `zig run` with `-OReleaseSmall -fno-compiler-rt` for this helper. Retaining standard startup with those flags gave undefined memory functions. A debug build of the old query took 2.30 s with a fresh global cache on 0.17.1 and 1.96 s on 0.16.0. The prototype printed identical bytes in 0.12 s each. These single runs motivate a paired test. A populated global cache already made the old query take under 10 ms.

### Archive paths

Checked 2027-01-01 with Zig 0.16.0 and 0.17.1. The [GNU ar manual](https://sourceware.org/binutils/docs/binutils/ar-cmdline.html) describes member paths and the archive index. Inspecting the generated static library with `ar tv` showed a relative `.zig-cache/o/…` member in a local build. On simulated workers Zig wrote the absolute per-job cache path into the archive when that cache was outside the compile directory. This changes both the member name and the index offset. The worker must keep its private library cache inside the staged tree and separate from every staged input.

### First graph on an empty Zig installation cache

Checked 2027-01-01 on Linux x86-64 with Zig 0.17.1. The [build system](https://ziglang.org/learn/build-system/) executes a project's graph through a separate program. In [main.zig, build dispatch and jitCmdInner](https://codeberg.org/ziglang/zig/src/tag/0.17.1/src/main.zig#L352), Zig builds [compiler/Maker.zig](https://codeberg.org/ziglang/zig/src/tag/0.17.1/lib/compiler/Maker.zig) for the native host, stripped and safety checked. `ZIG_DEBUG_CMD` requests a debug runner. Zig supplies the compiler, library, global cache and random seed to that executable. The 0.16.0 [runner](https://codeberg.org/ziglang/zig/src/tag/0.16.0/lib/compiler/build_runner.zig) imports the project itself.

Zig's [environment check](https://codeberg.org/ziglang/zig/src/tag/0.17.1/lib/std/zig.zig#L996) tests key presence, so even an empty `ZIG_DEBUG_CMD` requests a debug runner.

**Probe.** The 0.17.1 discovery command `zig build --gust-find-maker` with an empty global cache took 57.46 s, 57.61 CPU seconds and 1,210,092 KiB peak RSS before the expected unknown-option error. The same command took 0.01 s on repeat. No project was present. Building the installed Maker source directly with the same Zig, `-OReleaseSafe -fstrip -fno-llvm` and three compiler threads took 3.92 s and 337,516 KiB. That executable produced the same unknown-option diagnostic. The self-hosted backend emitted a much larger executable (38,933,444 versus 4,638,952 bytes). Single samples isolate startup. They establish neither project parity nor a whole-build speedup.

### Build runner

| Finding | Source | Implication |
| --- | --- | --- |
| 0.16+ unpacks packages into `zig-pkg/` beside `build.zig` (global cache keeps archive only) | [0.16 notes](https://ziglang.org/download/0.16.0/release-notes.html) | Cached as normal project files (**tested**) |
| Zig allows editing `zig-pkg/` and reuses dirs without content checks | 0.16 notes, 0.17.1 Maker | Hash every file; dir name proves nothing |
| `-j` caps steps, not per-compiler threads; Zig backends parallelize while LLVM serializes analysis/codegen/link | [0.17.1 source](https://codeberg.org/ziglang/zig/src/tag/0.17.1/src) | Raising `-j` multiplies threads; backends differ in slot weight |
| `--maxrss` defaults to total RAM and counts only annotated steps | Maker source | Zig does not prevent client OOM |
| Debug info embeds absolute module paths | Compiler source | Compare debug builds at identical paths |
| 0.17 builds its runner once per Zig install (independent of `build.zig`) | [0.17 notes](https://ziglang.org/download/0.17.0/release-notes.html) | Safe to memoize runner per install |
| `zig build --listen=-` (editor protocol) and `--watch` | 0.17 notes | [Serve them](../designs/incremental-builds.md#3-zig-watch-builds), except with `-fincremental` |

## Finding exact worker results

Checked 2027-01-01 at `e86ac3d`. The [client](../../internal/app/app.go) has the full [portable action key](../../internal/zig/plan.go) before scheduling. A [worker](../../internal/worker/server.go) checks that key only after assignment. On a miss the same request permits a source upload and compilation. Sending such requests to several candidates could compile the same job several times.

The [Remote Execution API](https://github.com/bazelbuild/remote-apis/blob/main/build/bazel/remote/execution/v2/remote_execution.proto#L143-L166) separates action lookup from execution. A read may return a missing result. [Bazel's cache model](https://bazel.build/remote/caching#overview) separates action records and file blobs. Gust's [store lookup](../../internal/store/store.go) checks record integrity and blob sizes. Worker verification additionally hashes the actual bytes. The [client transfer](../../internal/worker/wire.go) limits upload requests to declared inputs, verifies outputs before publication and checks the Zig reply against the planned action.

An assignment rule cannot reveal an existing copy. A busy slot can put the result on another machine, a worker may have been replaced, or a valid entry may have been evicted. When only B holds `mul.o`, sending a simultaneous `add.o` request to B can also waste A's copy. Choosing among known holders together allows both transfers. A directory entry can become stale between selection and fetch. The worker must be able to decline without running Zig.

The [existing transport](../../internal/fleet/gateway.go) multiplexes separate conversations on a trusted worker connection. The [cancellation API](https://pkg.go.dev/context#AfterFunc) can interrupt a blocked exchange. Stopping a callback does not wait for one already running, so a stream caught in cancellation cannot be returned as healthy. See [directory research](result-index.md) for discovery scope. End-to-end discovery cost and large-fleet throughput remain unverified.

### Which choice sends a Zig job to a worker?

Checked 2027-01-02 at `ec5dd1e`. For one eligible call, [the client](../../internal/app/app.go) can restore a Gust hit to Zig’s project cache in all three routes. Deleting `.zig-cache` leaves the separate Gust store intact. Both `--local` and `GUST_ROUTE=local` skip the pool. With no workers enrolled even `GUST_ROUTE=remote` stays local.

On a miss, [discovery](../../internal/fleet/discovery.go) runs before ordinary placement except when [automatic scheduling takes a local slot before opening a gateway](../../internal/fleet/gateway_queue.go). A [read-only request](../../internal/worker/result.go) cannot start Zig. Confirmed loss permits conditional removal of the stale record. A connection failure proves nothing about stored bytes. A worker can still find an unlisted copy on a [normal submission](../../internal/worker/server.go).

On an automatic compile miss, [slot selection](../../internal/fleet/schedule.go) can change while connections open. After dispatch, [an idle client can overtake the worker](../../internal/fleet/route.go). Forced remote skips both local races and retains local recovery on worker failure. Neither load nor a directory listing alone predicts a winner.

## Worker reservations and enrollment

Checked 2027-01-01 on Linux x86-64 at `0a1055b` with Go 1.27.5. The [scheduler](../../internal/fleet/schedule.go) grants a stream before waking the waiter. [Pool.do](../../internal/fleet/route.go) can then observe cancellation and return without passing that stream to a compiler or releasing it. In five offline runs with one Go processor, [synctest.Wait](https://pkg.go.dev/testing/synctest#Wait) established that a second job was queued before releasing the first slot and cancelling the pool context. All five left one busy stream and one active reservation after shutdown. This checks accounting only. No worker process started.

The [scheduler benchmark](../../internal/fleet/scale_test.go) skips provider setup. Both [direct and relay opens](../../internal/fleet/gateway.go) call the [provider](../../internal/fleet/provider.go), which validates every name and searches the list for the selection. With three Go processors, three preparations of the first worker command averaged 25.2 ms and 6.99 MB allocated per call at 100,000 names and 491 ms and 111.6 MB at one million. No sessions opened.

The scheduler already records each worker's enrollment index. A private [slice copy](https://pkg.go.dev/slices#Clone) preserves that order independently of the caller. [sync.OnceValue](https://pkg.go.dev/sync#OnceValue) shares a single validation result, including failure, across concurrent opens. Checking both index and exact name avoids keeping a second membership table.

### Numeric worker suffixes

Checked 2027-01-01 at `d266d59`. The [Sortie pattern](../../internal/fleet/config.go) and [other provider patterns](../../internal/fleet/provider.go) already allow dots. In particular, `gust-01..gust-04` is a legal single name. Reinterpreting a saved name or command could authorize additional machines. [Pool reservations](../../internal/fleet/schedule.go) use an ordered index. The [bulk checker](../../internal/fleet/pool.go) allocates a result per machine, so it cannot safely consume an arbitrarily large expansion.

Installed Go 1.27.5 [ParseUint](https://pkg.go.dev/strconv#ParseUint) rejects signs and supports an explicit decimal base and bit size. A suffix must round-trip through decimal formatting with its declared padding. Checking the two endpoints suffices for the current providers because only the trailing decimal digits vary and intermediate names cannot be longer.

### Failures shared by an entire pool

Checked 2027-01-01 at `510cc77`. The [pool](../../internal/fleet/pool.go) uses [sync.OnceValues](https://pkg.go.dev/sync#OnceValues) to retain the worker binary or its load error. Validation also runs once. The [gateway](../../internal/fleet/gateway.go) retains a failed login. The [automatic queue](../../internal/fleet/schedule.go) retried each of these failures against the next name. With one occupied local slot and 64 numbered workers, the offline reproduction reserved all 64 for an injected binary error, a cached login error and an absent fixed provider executable. Adding an invalid trailing entry caused 65 reservations for one validation error. No remote process ran.

## Distinguishing a scheduling change from cache reuse

Checked on 2027-01-02 at [cff7bfb](https://github.com/ywy50/gust/commit/cff7bfb). A [Zig trace](../../scripts/internal/zigcheck/trace.go) carries a full action key and program name even when the result is compiled locally. The [worker process](../../internal/app/workers.go) opens a private store. Its [read-only action lookup](../../internal/store/store.go) checks record integrity but does not validate every blob. The [result server](../../internal/worker/result.go) checks the referenced output bytes separately. A store check can compare an executable with the [plain Zig reference digest](../../scripts/projectcheck/outputs.go) without touching the directory, asking for an actual compilation or relying on the scheduler to choose a worker. Reading those bytes can affect subsequent disk latency. Such a check is a separate diagnostic, outside the unobserved-cache timing comparison.

Checked on 2027-01-02 at [39bd772](https://github.com/ywy50/gust/commit/39bd772cb57597e02f17704edef2af109b4f6225). The [client](../../internal/app/app.go) can restore a local result before [worker lookup](../../internal/fleet/discovery.go). With no established gateway, a [free local slot](../../internal/fleet/gateway_queue.go) can also win before discovery. A previously accepted result identifies a known supplier. It does not establish which other workers kept that result or whether a copy still exists.

In [trial 7](../reports/large-programs.md#rebuilding-the-309-programs), the discovery version recovered 43 of 43 previously accepted worker programs and the earlier version recovered 2 of 38. Their initial placements already differed. The two versions [also differ in scheduling, storage and transport](https://github.com/ywy50/gust/compare/e84b9606fcc71e968751a863264f1da10906c3da...4b3a39732bab0bec256472e16266194f8c478abd). This comparison cannot isolate lookup cost. The relative contribution of each code change remains unverified.

The [measurement runner](../../scripts/projectcheck/instrumented_test.go) records command time and samples numbered processes. The [action counters](../../scripts/projectcheck/measure_test.go) include accepted replies and directory traffic. They omit connection setup and some discarded work. The [race implementation](../../internal/fleet/route.go) can start a second compilation. A full resource comparison needs process accounting for both attempts and transport counters that include aborted streams.

## Short queues on a cold gateway

Checked 2027-01-01 on Linux x86-64 with Zig 0.17.1, Go 1.27.5 and Gust `891f1cb`. The [scheduler](../../internal/fleet/schedule.go) opens a stream per waiting automatic job. Even if the client wins every slot, [pool shutdown](../../internal/fleet/pool.go) waits for those opens and closes the [gateway](../../internal/fleet/gateway.go). The [live setup comparison](../reports/worker-setup.md) measured 4.446 s for four fresh connections.

Two [routebench](../../scripts/routebench/main.go) rounds with three debug programs, two local slots, a populated Zig global cache and no kept sessions took 2.60 s median over the gateway versus 1.40 s local. A forwarding wrapper counted one SSH process per automatic build despite every action finishing locally. In two more four-program rounds the first local result took 439 and 885 ms. These observations motivate testing a one-second window. They cannot predict another network or compiler.

[Go timers](https://pkg.go.dev/time#After) can share a select with cancellation. [WaitGroup.Go](https://pkg.go.dev/sync#WaitGroup.Go) tracks background work including tasks it starts. [synctest.Wait](https://pkg.go.dev/testing/synctest#Wait) lets tests observe all blocked goroutines before advancing the simulated clock. The [keeper](../../internal/fleet/keep.go) uses a private Unix socket. Its presence can suggest session reuse, while only a successful lease and handshake establish it.

## How other tools choose between local and remote

On 2026-12-31, the [Zig build-system guide](https://ziglang.org/learn/build-system/) describes a dependency graph whose independent steps can run concurrently. The [distcc manual](https://www.distcc.org/man/distcc_1.html#DESCRIPTION) describes the same separation between a local build driver and remotely scheduled compiler jobs and explains why the driver needs enough parallel steps to feed the worker pool. Gust currently adds one job per configured machine to Zig's automatic budget. Its worker pool can already use multiple streams per machine. An explicit per-worker slot count gives the launcher a capacity estimate before any connections are open. The default per-worker capacity is learned after connecting, so the first change keeps its existing estimate.

For the flagship Zig compiler, the [upstream source build](https://github.com/ziglang/zig/wiki/Building-Zig-From-Source) uses CMake and LLVM, Clang and LLD for a complete bootstrap with LLVM. A Zig-only compiler build exercises a different subset; use the LLVM bootstrap for flagship acceptance.

The [CMake build driver](https://cmake.org/cmake/help/latest/manual/cmake.1.html#build-a-project) uses the native tool's job count by default and supports the `CMAKE_BUILD_PARALLEL_LEVEL` environment default. Build presets and native options can supply their own choices. A CMake child environment default is sufficient to offer more work without editing the generated graph.

The [GNU Make maintainer's jobserver description](https://make.mad-scientist.net/papers/jobserver-implementation/) explains how a top-level `-j` grant is shared with recursive Make. Give Make that budget only at the top level when the caller has left its job count at the default. Keep inherited flags and jobservers in charge.

| Tool | Behavior | Lesson |
| --- | --- | --- |
| [Bazel](https://bazel.build/remote/dynamic) | Can run both and keep the first result. Local work starts after a delay. The documentation warns about overload | Do not run everything twice |
| [distcc](https://github.com/distcc/distcc/blob/master/man/distcc.1) | Prefers the client, unless it has less than a fifth of the total speed. Avoids a failed host for 60 seconds | Copy the pause after a failure |
| [icecream](https://github.com/icecc/icecream) | Prefers a free client with at least 70% of the fastest machine's speed | A margin of 10% is too small until estimates are proven |
| [FASTBuild](https://www.fastbuild.org/docs/options.html) | Starts the most expensive jobs first. Idle local cores also race remote jobs | Start large jobs first. Race only when nothing else is waiting |

## Copying files

Checked 2027-01-01 against [Go's copy contract](https://pkg.go.dev/io#CopyBuffer) and the installed Go 1.27.5 source. An [os.File](https://pkg.go.dev/os#File.WriteTo) source can bypass the buffer supplied to `io.CopyBuffer`. A [limited reader](https://pkg.go.dev/io#LimitReader) exposes only reads and can cap verification at the expected size plus one byte, detecting both short and oversized inputs. Go's default copy loop otherwise allocates up to 32 KiB per limited copy.

On the 0.10.0 [output benchmark](../../internal/store/restore_test.go), copy plus hash of 12.6 MB allocated 34,670 bytes per iteration. Sampling allocations with `go tool pprof -alloc_space` also showed two maps on settled hits, one for decoding the note and one to rebuild it even when no file needed hashing.

- [ioctl_ficlonerange](https://man7.org/linux/man-pages/man2/ioctl_ficlonerange.2.html) is atomic vs writers (supported on Btrfs/XFS/some NFS, not ext4): try clone → hash clone → rename; fall back to copy on error.
- Go 1.27.5 uses `copy_file_range` only on direct copies (not while hashing).
- macOS `clonefile` requires a new path and copies attributes (reset permissions after).

### Cold output capture

Checked 2027-01-01. In Gust 0.10.1, [CaptureFiltered](../../internal/store/store.go) opens and hashes each file twice. The second pass also copies to a private blob. [Fresh file stamps](../../internal/store/stamp.go) can coincide across edits. A single streaming hash with matching timestamps alone would lose the second content check.

Linux [FICLONE](https://man7.org/linux/man-pages/man2/ioctl_ficlone.2.html) takes an atomic copy-on-write snapshot on supporting filesystems. A 64 KiB Btrfs probe produced separate inodes and changing the clone left the original intact. [Go's Linux file copy](https://go.dev/src/os/zero_copy_linux.go) can also invoke [copy_file_range](https://man7.org/linux/man-pages/man2/copy_file_range.2.html) for a limited file reader. That call can return short and offers no snapshot guarantee. Compare bytes even on the accelerated path.

[CreateTemp](https://go.dev/src/os/tempfile.go) creates an exclusive read/write file with permissions 0600 before umask. [Rename](https://man7.org/linux/man-pages/man2/rename.2.html) can atomically replace a blob between directories on one mount. Different mounts require staging beside the destination. Gust's [cache maintenance](../../internal/store/maintain.go) already recognizes interrupted `.gust-*` writes in two-digit shards.

### Reusing sparse outputs

Checked 2027-01-01. Linux [inode(7)](https://man7.org/linux/man-pages/man7/inode.7.html) reports allocated blocks in 512-byte units. A smaller allocation than logical size suggests holes. It is only a performance hint. The actual Zig fixture on Btrfs reported 17,480 blocks for 10,465,122 bytes and `filefrag` counted 147 extents. A [clean rebuild regression](../reports/capture.md#complete-zig-builds) prompted a probe on that original file. Two batches of 50 verified installs from a reflinked blob averaged 8.89 and 8.76 ms each. A sequentially copied blob took 6.50 and 6.13 ms. Rewriting the bytes sequentially before capture misses the compiler's file layout. Other filesystems and layouts may behave differently.

## What a cold graph measures

Checked 2027-01-01 using the installed Zig 0.16.0 and 0.17.1 releases. The [Zig build system](https://ziglang.org/learn/build-system/) uses a project cache and a separate global cache. On both versions, overriding `ZIG_GLOBAL_CACHE_DIR` changed the reported directory in `zig env`. The [route benchmark](../../scripts/routebench/main.go) already creates fresh projects and Gust stores. It ordinarily inherits the compiler cache. A second invocation of the original native CPU helper took under 10 ms in a different project with the same global cache, compared with about two seconds on first use. This makes the distinction material even for a one-object build.

For an end-to-end comparison, give each route and round its own global directory outside the generated project. Clear inherited local cache overrides so deleting the project's `.zig-cache` during restore actually removes the local cache. Keep the global cache across the warm, restore and edit phases within one sample. Never clear worker stores or a developer's existing cache.

## One calculator build

Checked 2027-01-02. The [calculator](../../examples/zig-objects/build.zig) requests two independent objects, then links both with [main.zig](../../examples/zig-objects/main.zig). The [placement check](../../examples/zig-objects/placement.jq) requires uncached compiles on distinct workers and a local link. In the [live example](../guides/zig.md#verify-the-build), changing addition to return one more reused multiplication, relinked locally and changed the printed value from 42 to 49. Printing requires a separate run.

The [scheduler](../../internal/fleet/route.go) and [slot allocation](../../internal/fleet/schedule.go) allow automatic placement to differ even for identical inputs. The live example explicitly requested workers. With one free client slot, two ready misses and a ready worker, either object could go first. A mixed placement illustrates one possible outcome.

## Not verified

Cross-host Zig byte determinism; whether cleaning Zig's cache removes the 0.17 runner; icecream's 70% threshold in source (README only).
