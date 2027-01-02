---
kind: design
topic: Zig workers
audience: contributors
status: in progress
---

# Compile Zig on Gust workers

**Gust's highest-priority feature**, shipped on Sortie workers.

## Goal

Run `gust zig build` across enrolled workers without project changes, producing local-equivalent outputs and surviving worker loss.

## Current behavior

| Capability | State |
| --- | --- |
| `zig build`, `build-exe`, `build-lib`, `build-obj`, `test`, `run` | Released |
| Zig 0.17.1 & 0.16.0; cross-compilation; client & worker caches; checksummed Zig bootstrap; local retry | Released |
| Kept sessions; multi-job workers | [Implemented](sessions.md), [Implemented](worker-slots.md) |
| Modules, generated Zig files, `@embedFile`, `zig-pkg` fetched packages (verified 2026-12-31) | Works |
| Compiled `build.zig` (Zig 0.17, Linux) | [Client-cached](../architecture/build.md#the-build-script) |
| C sources, libc, system libraries | [Linux client cache](zig-c-code.md) and [selected C objects on workers](#first-worker-route-for-zig-c-objects) |
| `translate-c` build steps | [Local Linux cache for Zig 0.17.1](zig-c-code.md#translate-c-headers) |
| `@cImport` (Zig 0.16), direct `translate-c` | Uncached local pass-through |
| Non-Linux-x86-64 clients | Local cache only |

## Concatenated embed paths

Accept [compile-time concatenation](../research/zig-and-scheduling.md#concatenated-embed-paths) for `@embedFile` only when every operand is an unescaped, single-line, double-quoted UTF-8 string and the only operator is `++`. Allow normal whitespace, line comments and one trailing comma. Require the entire argument before visiting a file. Never evaluate identifiers, function calls, escapes inside concatenations, parenthesized expressions or computed `@import`.

Join the literal bytes in order without normalization. Reject unsafe or noncanonical paths before filesystem resolution. Apply the usual named-module precedence, module-root, symlink, regular-file and private-file checks to the result. Keep the unmodified source and the exact resolved file in the manifest. Mark concatenated embeds in the serialized action key, omitting the marker on existing actions. A worker must rediscover the same marker, names and content hashes.

Require a local or verified worker compile of the generated `computed` program, then a clean hit. Edit its shared data file at the same length, check that every affected action changes key and recompiles, and compare installed bytes and return values with plain Zig on both supported versions.

## Design

1. Zig's runner invokes the [shim](../architecture/build.md#delivering-a-compiler-reply), forwarding to the coordinator.
2. Gust resolves native targets to explicit triples/CPUs, scans/hashes sources, and computes the action key (ordered flags, target/CPU, input paths/hashes, Zig version, toolchain fingerprint; compiler-reported inputs must match).
3. Local cache hits return immediately without network.
4. On misses, workers receive args + input hashes, fetch only missing blobs, verify the action key in a fresh dir, compile, and return the compiler reply + outputs.
5. Client rechecks inputs, verifies outputs, caches, and returns the reply to Zig. Linking, install, and tests stay local; single compiles never split ([Decision 0001](../decisions/0001-compiler-boundary.md)).

### Static library member paths

The [generated graph exposed an absolute path](../research/zig-and-scheduling.md#archive-paths) in worker-built libraries. For `build-lib`, put the compiler cache under the fresh source directory. Choose `.zig-cache` unless a staged input occupies it, then use the first unused numbered sibling. Reserve the directory before compiling. Invalidate previous library keys on both sides. Keep other actions on the existing path and key.

## Next improvements

### 1. Use workers only when they help
**Done** ([scheduling.md](scheduling.md)).

### 2. C sources and `@cImport`
Client cache covered in [zig-c-code.md](zig-c-code.md). For workers (explicit targets only, since native uses host libc): include C files/flags, discover headers per [cpp-workers.md](cpp-workers.md#finding-inputs) via project Zig, extend toolchain fingerprint with Zig's bundled libc only for C jobs, starting with project headers + Zig libc (system headers stay client-only).

#### First worker route for Zig C objects

The [planner](../../internal/zig/cobject.go) accepts release-mode `build-obj` with `-fstrip` and an explicit `-target x86_64-linux-musl` or `-target aarch64-linux-musl`, including objects from `build.zig`. Accept an explicit baseline CPU or the target default. A single module can contain C sources and a Zig root. The strip, target and release flags must take effect before `-Mroot`. Only `-lc` and `--name` may follow the module. Preserve flags and normalize project source paths after excluding path-sensitive features.

Use the [observed include rules](../research/zig-c-inputs.md#portable-object-experiment) to build a closed input list before dispatch. Without `-I`, a quoted `.h` file must resolve relative to its includer. The supported bundled headers are `stdint.h`, `stddef.h`, `stdbool.h`, `limits.h` and `stdarg.h`. Optional flags include `-lc`, numeric definitions and C11 or C17. Simple definitions and `#pragma once` are accepted. Conditionals, block comments, ambiguous directives, line splices, clock and path macros, host flags, inline assembly, hard links, symlinks, private files, missing headers and unsupported search paths retain the client route. A portable scan admits up to 64 MiB of C inputs and 128 levels including the source. Never forward a checkout or the launcher environment.

Hash the C inputs directly with the existing Zig sources, flags and target under a separate key. Keep the normal Zig handshake and include a second fingerprint for the full Zig library. Check that fingerprint before worker lookup or upload, replan from staged files and validate the compiler input report before caching. Convert absolute project paths in verified C reports to working-directory-relative form before transport. Keep post-compile source checks, diagnostics and retry behavior.

On a client miss, including retry after a worker failure, compile the portable object with a private Zig cache and stage the verified output into the requested cache. This prevents an old object from surviving when a project header starts shadowing a bundled header. A nonempty `CPATH` or `HOMEBREW_PREFIX` keeps the original environment and compiler in charge. The [client checks](../../internal/app/cobject_test.go) compare both cases with plain Zig.

Test native and unsupported fallback, edited and missing headers, flags, target and toolchain changes, and malformed worker requests. Compare foreign objects byte for byte against plain Zig, assert exact routes on simulated and live workers, and measure cold, clean-hit and edited builds. Never execute foreign outputs.

#### Project include directories

Extend the [portable object experiment](../research/zig-c-inputs.md#portable-object-experiment) to top-level `-I dir` and `-Idir` before the module boundary. Normalize clean project subdirectories and preserve their order. With this option every literal header must resolve inside the project. Quotes search beside the includer first, angle brackets start with the include list. Keep unresolved bundled and system searches, per-file include flags, ambiguous paths, links and unsupported directives local.

Ship only the selected files. Include the ordered arguments and selected paths and hashes in a distinct cache namespace. The worker repeats discovery on its staged tree. A missing earlier candidate can become the new winner, so check those absences again before restoring a hit or publishing a compilation. Reject any new ambiguous path, including a dangling symlink. Limit the search to 64 include directories and 200,000 candidates. Preserve the existing no-search key and compiler fallback.

Compare real objects with plain Zig on both versions. Assert worker placement, replay, a selected header edit, newly shadowing headers and fallback. Keep foreign binaries compile-only.

#### Whole programs and ordinary C sources

The two routes above refuse almost every real C file, because they stop at the first comment, `#if` or `#include <stdio.h>`. Replace their scan with the client's [header rules](zig-c-code.md#header-operands), applied before the compile.

**Accept** `build-obj`, `build-exe` and `build-lib -dynamic` with C or assembly sources, project static libraries and objects, bundled libc headers, and every kind of include option, per file or per module. The target must still be `x86_64-linux-musl` or `aarch64-linux-musl`. Every module must be stripped and built in a release mode.

**Stage every candidate.** Ignore conditions. For each header name in any file, look beside the includer, in every project search directory and in Zig's own directories for the target. Scan and stage every project file found this way. A name that finds nothing on the client finds nothing in the staged tree, so `__has_include`, `#include_next` and the search order give the same answer on both machines.

**Scan Zig's headers too.** Their bytes are in the library fingerprint, but they can include a name that the project defines. Refuse a compiler report that names a library header outside the scanned directories.

**Keep local paths local.** Make every path argument relative. Keep the action on the client if an input or macro contains the project, toolchain, cache or home directory. Do the same if the command used absolute paths and a source can store its own name, through `__FILE__` or an active `assert`.

**Directories.** `"../shared.h"` passes through the search directory first. If nothing is staged there, send the directory's name so the worker creates it.

**Key.** Hash the arguments, all candidates and these directories under `gust-zig-c-v3`. Plan again on every build, so a new candidate changes the key without notes. Check absent candidates once more before publishing or restoring.

**What stays on the client**

| Case | Why |
| --- | --- |
| Static libraries with C code | Zig names each archive member after a digest. In 0.17.1 it [depends on the project's absolute directory](../research/zig-c-inputs.md#archive-members-of-c-libraries), so a worker cannot produce the same bytes |
| Debug builds and debug information | They store absolute source paths |
| C++ | Its headers and runtime library have no worker check yet |
| Native and glibc targets, `-L`, system libraries | They use this computer's files or an unchecked libc |

Check a program with conditionals, a macro include, bundled headers, assembly, Zig and a static library on a simulated worker with both Zig versions. Require plain Zig's bytes after an edit, a shadowing header, one that shadows a bundled header's own include, and a removal. Require a client hit for each repeat. Search the worker's files for the project directory.

### 3. System libraries
Hash Zig-reported system libs in client cache only (never send to or trust worker copies).

### 4. More than one job per worker
Implemented per [worker-slots.md](worker-slots.md); measure compile memory/threads on larger projects before adding weighted slots.

### 5. Less traffic
Output-hash announcements (fetch missing only), piggybacked toolchain check on reused sessions (saves 1 RTT), and connection-appropriate compression for debug outputs.

### 6. More clients
Allow macOS/ARM64 clients to use Linux workers once cross-host Zig output parity is proven (matching library digest + platform official-archive checksum).

### 7. New Zig versions
Follow [zig-version.md](../cookbook/zig-version.md); dev builds remain uncached.

### 8. Cache limits on workers
[`gust cache` inspects and prunes one enrolled worker](worker-cache.md). Automatic limits remain out of scope.

## Settings

Existing [configuration.md](../contracts/configuration.md) settings (`GUST_ROUTE`, `GUST_LOCAL_JOBS`).

## Failure handling

Lost worker → local retry; Zig mismatch → no sources sent; mid-build edit or unexpected Zig input → discard and run plain Zig; compiler error → rerun plain Zig for exact diagnostics; corrupt blob → refetch or recompile.

## Implementation steps

1. ~~Local/remote scheduling + live measurements.~~ Done.
2. [project-coverage.md](project-coverage.md) harness with expected coverage.
3. C sources + project headers (local cache, then workers).
4. System libraries (local cache).
5. Transfer optimizations & weighted slots if justified.
6. Worker cache limits.
7. macOS/ARM64 clients.

## Checks

[fleet.md](../cookbook/fleet.md) (offline + live); invalidation test per input type; both supported Zig versions; worker/local output parity including debug info.

## Measurement

Compare plain Zig, local Gust, and 1/4 workers across 3 generated sizes + ≥1 public project (time, client CPU, wire bytes, cache hit rate).

## Out of scope

Splitting one compile, remote test execution, `--watch`, [incremental compilation](incremental-builds.md).

## Open questions

- Does Zig emit byte-identical outputs across host OS/architectures for the same target?
- What fraction of public Zig projects contain C code?
