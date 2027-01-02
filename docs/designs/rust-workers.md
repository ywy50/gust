---
kind: design
topic: native Rust workers
audience: contributors
status: in progress
---

# Compile Rust crates on Gust workers

## Goal

Compile Cargo jobs on enrolled Sortie workers using the client's selected `rustc`, preserving Cargo's graph, output, and settings.

## Current behavior

Supports Linux x86-64 libraries, proc-macro producers, and executables/build scripts with supported native links. A package that loads a procedural macro stays with local rustc unless named in `GUST_RUST_HERMETIC_PACKAGES`. Cargo runs locally. Explicit wrappers take precedence, followed by installed sccache for local builds and Gust's local library cache.

## Design

1. **Eligibility:** Native library builds and links using a supported GNU driver with system linker or bundled LLD. Incremental crates get an empty incremental directory on the worker. Those with [local state or an explicit setting](incremental-builds.md#6-rust-incremental-compilation) stay on the client.
2. **Inputs:** Dep-info scan with binary dependency reporting; hashes reachable externs, declared package/workspace/`OUT_DIR` regular files, native archives (including named/shadowing static archives in system search dirs), and Cargo-provided compile-time env vars. Keeps scan and local fallback concurrency separate; excludes Cargo registry config, credentials, and host-only env.
3. **Proc macro consumers.** [Unreported inputs](../research/rust.md#unreported-procedural-macro-inputs) can change an expansion silently. A crate loading a procedural macro stays with local rustc before Gust cache lookup or publication. Check direct shared externs before probing and any additional shared dependency found by the scan. A macro producer can still compile on a worker.

   The person invoking Gust may explicitly declare the consumer package hermetic with `GUST_RUST_HERMETIC_PACKAGES`. Use only names set in the coordinator environment. No wildcard, package-supplied setting or forced remote route can grant permission. `GUST_RUST_LOCAL_PACKAGES` wins. For an opted-in package, continue validating the runtime, macro libraries, package files, workspace manifest and Cargo values. Keep inherited private values off the worker. Give macro actions a fresh key namespace so an earlier incorrect result cannot be replayed. Other Rust action keys stay stable.
4. **Compiler identity:** Fingerprints `rustc`, runtime, native sysroot and bundled linker tools. Workers cache runtimes by digest and [reuse verified standard files](../architecture/build.md#direct-rust-actions).
5. **Outputs:** Restores verified `.rlib`, `.rmeta`, dep-info, and executables before replaying `rustc` JSON artifact messages (earlier `.rmeta` delivery could improve Cargo pipelining).

### Results from the client

Locally compiled libraries also cache under the same action key after verifying dep-info, inputs, and outputs, excluding proc-macro consumers and links. With enrolled workers this includes incremental crates that had no state when they compiled, because rustc then started as empty as it does on a worker. Without workers, incremental crates skip the scan and the cache.

## Settings

Checks client cache first, then uses the Zig [scheduler](scheduling.md) (`auto` default, local slots first, overflow remote, [routing measurements](../reports/rust-routing.md)). Idle clients overtake remote jobs held >1 min. Racing would risk concurrent writes to Cargo's outputs. Gust preserves Cargo's job count because raising it would alter `NUM_JOBS` and compiler threads.

Sortie Cargo builds open up to 4 on-demand sessions per worker (sharing store, upload/compile locks, and gateway relay), retained for [subsequent Cargo or Zig builds](sessions.md) (keeper holds 1 session/machine; relay holds all). See [configuration.md](../contracts/configuration.md) for scan/local limits and package overrides.

## Failure handling

Any eligibility, verification, or worker failure falls back to original local `rustc`; mid-flight source/extern/toolchain edits discard remote results before publication.

## Implementation steps

1. Verify library artifacts and invalidation across compiler, Cargo inputs, and native archives.
2. Verify proc-macro consumers, independent scan limits, and cancellation.
3. Discover and stage native link closures (driver, runtime, startup files, libraries) at original paths; cap concurrent LTO jobs for memory.
4. Benchmark cold and runtime-warm full workspaces.

## Checks

Byte-compare outputs against plain Cargo; test replay, source/dep/generated/env edits, unknown flags, compiler errors, worker loss, and interruption; assert trace events and fallback reasons.

## Measurement

Track cache state, runtime setup, wire bytes, connect/queue/scan/compile times, and total wall time on small multi-crate and large workspaces (report local final links separately when critical-path).

## 0.13 acceptance design

Based on [Cargo jobs and sysroot selection](../research/rust.md#cargo-jobs-and-sysroot-selection).

### No available worker

Preserve explicit wrappers, `--no-cache`, `--local`, and automatic local sccache. With no sccache on Linux x86-64, use Gust for nonincremental Cargo libraries even without workers or excess jobs. Respect Cargo's job count and the independent client compiler and dependency scan limits. Skip scans for incremental crates, procedural macro consumers and links on this local path. Keep worker overflow opt-in through Cargo's existing parallelism or the forced remote route.

### Bundle the first crate's standard libraries

Negotiate a new Rust setup version. Share one missing-digest request for the runtime and the first pending crate's selected sysroot files. Require exact membership in the compiler manifest. Never include source, dependency crates, system libraries or the entire toolchain directory as speculative inputs.

Stage the verified subset privately for the stream. Reuse the read-only mount only for an identical set of standard files. Recheck file identity before reuse. Other crates retain individual verified staging. Keep all inputs in action keys and preserve the original compiler path. Report this traffic under tool setup, including runtime-warm connections. Release temporary files when the stream closes.

### Evidence

Compare clean plain and accelerated builds of a generated offline workspace, including a procedural macro, its consumer and independent siblings. Assert cache and placement events, artifact bytes after edits, Cargo diagnostics and status on failure, recovery with a worker down, and both high and low job counts. Separate cold, runtime-warm and client cache traffic. Keep eight-worker tests offline within the current allocation.

### Concurrent ThinLTO

Request two independent native binaries sharing a generated library graph, with two Cargo jobs and two streams to one isolated offline worker. Compare clean [ThinLTO](../research/rust.md#concurrent-link-memory) outputs, behavior and remote placement with plain Cargo. Follow only the launched process tree and sample proportional resident memory for each actual linking rustc and its descendants. Exclude compiler probes, ordinary compilation, Cargo and worker setup. Report the largest sampled sum and observed concurrent links. The [slot test](../../internal/worker/rust_test.go) checks admission deterministically. Memory and wall time are observations only.

## Out of scope

Remote execution of build scripts or built binaries.
