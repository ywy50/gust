---
kind: design
topic: faster C, C++ and Rust linking
audience: contributors
status: in progress
---

# Link faster without surprising anyone

## Goal

Opt-in faster linking after edits without altering program behavior.

## Current behavior

By default Gust leaves linking untouched. After edits, link inputs change and GNU `ld` can dominate C/C++ builds. `lld`, `mold`, and `wild` parallelize across cores (**Rust 1.90+ on x86-64 Linux already defaults to LLD**, so benchmark against LLD; see [cpp-and-linkers.md](../research/cpp-and-linkers.md#linkers)).

## Design

### Choosing and validating a linker

Inactive unless `GUST_LINKER` is set. `auto` selects the first eligible installed linker passing a memoized C and C++ link-and-run smoke test with the project compiler. C and C++ try mold, LLD and Wild in order. [Rust](rust-linking.md#settings) tries LLD first.

Use the [driver's own selection mechanism](../research/cpp-and-linkers.md#native-link-selection). Check host ELF architecture and native target before running generated code. Link isolated, header-free inputs with `-Wl,-v`, require the requested linker banner and native ELF, then run only those probes. Memoize successful checks under Gust's cache by compiler, linker, search environment and probe version. Never cache a project's link output or test result.

### Local diagnosis

With the default policy, `gust doctor` does no linker work. When requested through `GUST_LINKER`, check the setting and run the same [native driver probes](../research/cpp-and-linkers.md#native-link-selection) against installed GCC and Clang drivers on PATH. Give all checks a shared time budget. Ignore saved successes and leave the probe cache unchanged, so a broken installation is visible even after a successful build. Show which drivers passed. A named linker that fails with all available drivers needs a fix. When `auto` finds no candidate the default is still usable.

### Eligible links

Native Linux ELF program/shared-lib links via GCC or Clang (link-only or compile+link) with: no `-fuse-ld`, `--ld-path`, `-B`, `-T`, `-Wl,-T`, `-specs`, `-r`, `-static-pie`, or linker plugin flags (after `@file` expansion); no linker-script inputs; no LTO; no linker env vars.

Check native objects and regular static archive members for [implicit LTO](../research/cpp-and-linkers.md#implicit-link-time-optimization). Include project archives found through explicit library search paths. Decline inputs whose format cannot be checked.

Preserve [archive search order](../research/cpp-and-linkers.md#archive-search-order) before probing any C or C++ candidate. A later source, object or library can introduce a reference that only some linkers resolve from an earlier archive. Keep the project linker whenever a lazily searched archive precedes another input, including inside groups. Treat an earlier `-l` as a possible archive unless an explicit `-L` resolves it to a verified shared object. Expand response files and track `--whole-archive` and `--no-whole-archive` in order. A single trailing archive and explicitly included whole archives remain eligible subject to the other checks. Never add diagnostic flags or rewrite input order.

Exception: recognize `rustc`'s own default `-fuse-ld=lld` / bundled `-B` so a second `-Clink-arg=-fuse-ld=…` detects user choice. Cross, macOS, Windows, and `zig build` links keep their original linker.

### Applying the choice

Keep the [Zig shim](../../internal/shim/delegate.zig) and fallback launchers as forwarders. Only when enabled, supply a Go launcher in front of automatic C wrappers. The shims [send `-c` directly to the usual compiler route](../reports/delegation.md#compile-only-dispatch-with-native-linker-selection). Go passes unsupported calls to that route and appends one flag to eligible local driver links. Make and Ninja use the existing temporary aliases. CMake 3.21+ receives the stable launcher through `CMAKE_C_LINKER_LAUNCHER` and `CMAKE_CXX_LINKER_LAUNCHER` on first configure. Existing choices win. Outside Gust the launcher executes the original command.

| Compiler | LLD | mold | Wild |
| --- | --- | --- | --- |
| GCC | `-fuse-ld=lld` (≥9) | `-fuse-ld=mold` (≥12) | `-fuse-ld=wild` (≥16) |
| Clang | `--ld-path=<abs>` | `--ld-path=<abs>` | `--ld-path=<abs>` |

An unsupported GCC selection fails the probe. An `ARG_MAX` overflow retries the original command. [Rust links](rust-linking.md) preserve Cargo's fingerprints and check runtime versions before publication.

### Memory pressure on C and C++ links

After a native driver passes its probe, inspect [Linux memory headroom](../research/cpp-and-linkers.md#memory-pressure-during-concurrent-links). Use the smallest usable estimate from host `MemAvailable` and the current cgroup v2 and its visible parents. For each group subtract its own `memory.current` from the lower finite `memory.high` or `memory.max`. Clamp negative estimates to zero. Ignore missing or malformed readings.

Below 4 GiB of headroom, serialize opt-in C and C++ links sharing the same Gust cache. This heuristic allows for two threaded links at twice the existing 1 GiB compiler estimate each. It does not bound one link's memory. Give other participating links a shared lock so a low-memory arrival waits for active links. Hold the lock through any retry. Contention waits must stop on cancellation. Without usable readings retain normal parallelism. If locking is unavailable, preserve the previous link route.

The rule leaves probes, Rust links, compile-only calls, implicit defaults and ineligible commands alone. No new compiler flags, trace events or user settings. A private marker on the admitted driver and its retry lets a recursive Gust invocation reuse the outer admission. A driver waiting for a nested link must never hold the only slot that link needs. Check fake host and nested cgroup limits, shared and exclusive admission, cancellation, recursion, lock cleanup and real native driver output. Compare identical concurrent links with and without coordination inside a constrained scope.

## Settings

`GUST_LINKER`: unset/`default` (project linker), `auto` (first tested), or `mold`/`lld`/`wild` (fail clearly if missing or failing probe). Traces log linker choice/reason; `gust doctor` lists installed linkers and probe status.

## Failure handling

Hold the first attempt's diagnostics until it succeeds. On accelerated link failure (unless cancelled), retry once with the original command and its original streams, overwriting partial outputs. Exclude stdin input and other commands unsafe to run twice.
- If the marked retry cannot start because the [argument and environment limit](../research/cpp-and-linkers.md#memory-pressure-during-concurrent-links) is exceeded, release the lease and start the original command without the marker. Never repeat an original driver that already started.
- Retry succeeds → emit warning naming linker/program even without `--trace` (for Rust, write warning to trace only since `rustc` parses linker stderr and emits extra output as warnings in ≥1.97).
- Retry fails → return original linker error verbatim.

## Implementation steps

1. Build benchmark fixture and measure direct linker runs.
2. Add shim link detection + trace only.
3. Add explicit `GUST_LINKER` for C/C++.
4. Add `auto`, probe cache, and `gust doctor` checks.
5. Add Rust support.
6. Document results and exclusions.

## Checks

Compare default vs each linker across output/exit status, exported/undefined/versioned/visible symbols, `DT_NEEDED`/`RUNPATH`/`SONAME`/interpreter, build-ID, stack perms, RELRO, and PIE on fixtures covering C++ exceptions across `.so`, TLS, ctors/dtors, weak symbols, duplicate archive members, `--whole-archive`, `--as-needed`, version scripts, large debug info, and Rust+C. Also test missing symbol/lib, crashing linker, unknown flag, `@file`, and cancellation.

## Measurement

### Native driver comparison

Generate a C shared library, a C++ shared library and a position-independent C++ executable. Exercise thread-local data, constructor and destructor ordering, a weak function, exceptions across the library boundary, and two archive members with the same basename. Compare the [ELF contracts](../research/cpp-and-linkers.md#comparing-linked-elf-programs) against the driver's default. Require the expected linker banner and the Gust selection event on instrumented runs. Never execute an object for a different host.

Compile the input objects once. Rotate link order and record median wall and CPU times, peak RSS and output size for each object count. Report failures separately. The setup cost of compiling inputs does not belong in the link timings.

Interleaved small/medium/large links with and without debug info, reporting wall time, CPU, and peak RSS (`auto` may prefer lower-memory linkers on constrained hosts).

## Out of scope

Incremental/remote linking, LTO, macOS/Windows linkers.

## Open questions

- Do GDB and `perf` accept debug info from each linker?
- Should fallback warnings print every build or once per project/day?
