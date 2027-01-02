---
kind: design
topic: reducing time, CPU, memory and I/O per build
audience: contributors
status: in progress
---

# Make the hot path do less

## Goal

Move toward 10,000× faster and 99% fewer resources by eliminating unnecessary work first, then optimizing what remains, without weakening any verification check.

## Current behavior

Warm-build costs on the dev workstation with Zig 0.17.1 ([native.md](../reports/native.md), [shim.md](../reports/shim.md)):

| Step | Frequency | Cost |
| --- | --- | --- |
| `zig env` + CPU query | Once after change (Linux) | 5.2 ms |
| Toolchain fingerprint | Once/build | 1.3 ms |
| Build runner lookup | Once after change (Linux) | 4.9 ms |
| Zig build runner | Once/build | Outside Gust |
| Compiler shim | Per action | 0.28 ms |
| Read/scan/hash 300 sources (5 MB) | Once/file/build | 7.3 ms |
| Re-check 300 shared sources | Per further action | 1.4 ms |
| Read action record | Per action | Unmeasured separately |
| Restore 12.6 MB output | Once/change | 9.7 ms |
| Verify unchanged output | Per action | 0.008 ms |

Warm single-object build: [~3.9 ms](../reports/startup.md) (was 8.4 ms in 0.6.0); four executables: ~8.9 ms (was 15.5 ms).

## Design

### 1. Hash each source once per build

**Implemented** ([shared.go](../../internal/zig/shared.go)). Per-build table keyed by `(realpath, dev, ino, size, mode, mtime, ctime)` caches SHA-256 and imports, deduplicating concurrent reads (300-source follow-up actions: 7.3→1.4 ms, 5.9→0.65 MB allocs). Files with ctime <2 s always re-read; the [post-compile check](../architecture/build.md#delivering-a-compiler-reply) always rehashes directly.

### 2. Remember compiler discovery

**Implemented on Linux** ([startup.go](../../internal/zig/startup.go)). Memoizes `zig env`/CPU/target (keyed by compiler identity, `HOME`, `XDG_CACHE_HOME`, `ZIG_*`, kernel release/version, boot ID, CPU model/features, `/usr/bin/env`, dynamic linker/cache, and libc—which sets the target triple like `gnu.2.44`) and Zig 0.17 runner path (plus lib fingerprint). Requires the lib dir next to the compiler and an unchanged runner stat; skips memoization if `ZIG_LIB_DIR` is set, paths are relative, files changed within 2 s, or compiler is a wrapper script. macOS always queries (would require `hw.optional`/`machdep.cpu`).

#### First Linux x86-64 CPU query

On a discovery miss, ask the selected direct compiler for its native target as usual. On Linux x86-64, move the [two Zig serializations](../research/zig-and-scheduling.md#native-cpu-query-on-an-empty-zig-cache) into compile time. Use a 16 KiB fixed allocation for the query. Run the small helper with `-OReleaseSmall -fno-compiler-rt` and its own Linux entry point. All flags belong to the private helper. A short write fails the query. No extra process runs on a memoized discovery.

Preserve the executable check against `zig env`, the exact target match, and the existing startup and action keys. If the early query cannot compile or run, use the original probe after discovery, including explicit library and global cache paths. A compiler reached through a launcher uses that original route. Keep the runtime probe for other platforms. Require byte equality on both supported releases, including explicit CPU feature additions and subtractions. Measure the first object end to end with empty Zig and Gust caches, then time a second object invocation and check the trace and output bytes.

#### First Maker compilation

The [first graph probe](../research/zig-and-scheduling.md#first-graph-on-an-empty-zig-installation-cache) spends almost a minute compiling Zig 0.17.1's Maker. On a direct, memoizable Linux x86-64 installation with its own library, try compiling that exact source with the selected Zig, its self-hosted backend, native target, safety checks and stripping. Restrict this to a fresh global object cache, allowing for the concurrent CPU probe. Always honor explicit runner, library and debug choices. Preserve stock discovery on populated installations, other platforms, unknown versions and Zig 0.16 builds.

Use Zig's one-shot compiler protocol, require a successful reply naming the installed Maker input, and run the existing unknown-option probe before launching the graph. Any failed bootstrap falls back to Zig discovery. A changed toolchain invalidates preflight. Never retry an executed graph. Keep bootstrap flags private and pass the same compiler shim, library, global cache, random seed and project arguments to Maker.

Reuse only under the existing discovery and toolchain identities. [Discovery](../../internal/zig/maker.go) inspects at most two object directory names. An absent or empty `o/` qualifies, as does one digest directory containing only the native CPU probe's files or no files yet. Zig writes `gust-maker` to its own global object cache. Regular `zig build` can still incur its own first setup cost.

The [startup record](../../internal/zig/startup.go) checks the executable path under the selected global cache, the file stamp and a SHA-256 digest for recent writes through the first settled read. Runner records use a new namespace so older readers cannot skip this check. Action keys stay unchanged. [Tests](../../internal/zig/maker_test.go) cover selection, invalidation, failed probes and compile-only output parity on both Zig versions. [Measure](../cookbook/performance.md#measure-maker-without-a-project) the isolated probe and complete graph separately.

### 3. Check the toolchain faster

**Implemented.** Parallelizes metadata walks across up to 8 dirs (2.6→1.3 ms). Must always walk (dir mtime does not catch nested file edits).

#### Cold toolchain fingerprints

Preserve both [0.10.1 byte streams](../research/zig-and-scheduling.md#cold-toolchain-identity), including pure Zig exclusions, the full C library, file sizes and ordering. Keep both memo formats and action keys. Use the sorted entries from each parallel directory read in depth-first order. Format metadata into reusable scratch space. Join absolute file paths only when opening or visiting files.

On a miss, hash the observed files and check exact read lengths. Walk again before publication and reject a changed compiler, file set or metadata. A pure Zig miss can also save the SHA-256 state just after reading the compiler. Keep this state private to the current build. Resume a full-library miss from a clone only for the same settled compiler path, device, inode, size, mode, mtime and ctime. If cloning is unavailable, the compiler is recent or any stamp differs, hash from scratch. Never persist intermediate state or infer a full-library result from the pure result.

For a compiler larger than 1 MiB, [overlap reading with hashing](../research/zig-and-scheduling.md#cold-toolchain-identity) using two 256 KiB halves of one buffer and an unbuffered channel. Feed SHA-256 in file order, drain the reader before closing the file and reject read errors or length changes. Reuse the buffer for library files. Small compilers and resumed streams keep the 128 KiB sequential path.

Open nonblocking so a substituted FIFO cannot stall the walk. Refuse final-component symlinks for library files and preserve compiler symlinks. Match each opened file against the observed stamp before reading and cap the read at the observed length plus one byte. A different stamp, short read, extra byte or failed final walk prevents publication.

Check both keys against an independent sequential walk. Exercise changes, unreadable inputs, malformed memos, fallback and concurrent lookups. Measure fresh stores, clean restores and edits separately with a fixed Zig global cache. Verify output bytes and traces before reporting timings.

### Building Gust itself

For native Linux x86-64 development builds, use [Gust's Zig planner and verified store](../research/go-1.27.md#repeating-the-gust-build) for the shim. Never run a previously generated Gust binary. Use the checked-out Go sources with a worktree-local cache and no worker selection. Hash the shim imports, options and toolchain. Compile misses in a fresh directory and publish only a successful, verified artifact. Any uncertainty returns to direct Zig for its normal diagnostics. Preserve the original path for release, cross, disabled and custom-tool builds. Go still owns coordinator compilation, version and revision stamping.

On main pushes, group Make targets sharing `build` in one serial call. On PR and main runners allow the pinned Go setup action to restore compiler outputs, expiring test results before any checks. Keep all release, smoke, coverage and failure gates. Measure the local build, runner work and transport independently. Never claim a difference in queue time as a compiler speedup.

### 4. Skip outputs that are already correct

**Implemented** ([restore.go](../../internal/store/restore.go), [outputs.md](../reports/outputs.md)). Hashes existing project-cache outputs once, records metadata in project-cache `gust` notes, and leaves matching files untouched; any mismatch restores and verifies all action outputs.

### 5. Clone instead of copying

**Implemented on Linux** ([clone_linux.go](../../internal/store/clone_linux.go)). Reflinks into a temp file, hashes it, and renames (Btrfs/XFS); falls back transparently to copy on any error (never guesses by filesystem name; macOS still copies; never uses hard links).

### 6. Smaller costs

Single-open action record reads, bounded buffer reuse, and lazy worker/wrapper startup.

For [verified file copies and hashes](../research/zig-and-scheduling.md#copying-files), lend each operation a private 32 KiB buffer. Keep up to eight idle buffers per process (256 KiB). When none is available, use Go's smaller limited copy for inputs below 4 KiB and allocate a new buffer otherwise. Retain no input lengths, hashes or validity decisions. A short input, an extra byte or a hash mismatch must still fail before publication. Check lowercase hexadecimal keys without allocating decoded hashes. For one already verified, matching output, avoid building another note map or joining the path again. See [measured costs](../reports/outputs.md#verification-allocations-after-0100).

### 7. Capture compiler outputs with one digest

On a [cold capture](../research/zig-and-scheduling.md#cold-output-capture), open each accepted regular file once. Retain the filter, lexical order, manifest limits, executable bit and SHA-256 format. Check the remaining byte budget before staging. Keep the existing cache keys, restore checks and worker protocol.

[Capture](../../internal/store/capture.go) stages each output in a private `blobs/00/.gust-*` file so maintenance can find interrupted writes. Try a Linux reflink from 1 MiB up only when allocated blocks cover the logical size. A [sparse compiler output](../research/zig-and-scheduling.md#reusing-sparse-outputs) can pass its expensive layout to every future restore. Otherwise stream at most size plus one byte. Compare staged and source bytes to EOF while computing SHA-256 once. Each operation borrows 32 KiB split between the reads. Keep up to four idle buffers (128 KiB). Never use a hard link or trust a matching timestamp in place of content comparison.

Reject read errors, short or extra data, differing bytes and changes in source identity, size, permissions, mtime or ctime. Publish only a verified, closed 0600 blob by atomic rename. If shards span mounts, verify and stage beside the destination. Remove failed writes. As before, a later failure may leave a complete unreferenced blob for pruning. Save no action on failure.

Test deterministic content and path races, partial writes, malformed trees, concurrent captures, independent copies and repair of damaged blobs. Compare capture time and allocations with 0.10.1 and run plain, baseline and candidate Zig builds with fresh stores, retained stores and one edit.

## SIMD

**Implemented for Zig source scanning** (~42× over original loop; [scanner.md](../reports/scanner.md), [decision 0004](../decisions/0004-simd-scanner.md)). Go stdlib already accelerates SHA-256 and byte search; profile before adding new SIMD paths and always keep portable fallbacks + reference tests.

## Transfers

### Cold worker setup

Use the [existing receive window](../research/reaching-machines.md#worker-greetings) to send one greeting immediately after a stream's open frame. On the gateway stream send the worker relay greeting. On each job stream send the compiler identity. Both fit one data frame, count against ordinary stream credit and precede the corresponding `opened` reply. Encode fixed greetings once and avoid allocating a full transfer buffer just to frame a short identity.

Keep both acknowledgments. A fresh worker still proves binary identity or discards its first greeting and receives another after upload. A reused worker reads the greeting directly. Validate relay and toolchain replies before submitting work. Leave provider selection, idle leases, cancellation, retries and stream budgets unchanged. Preserve the relay and compiler protocols. Sending an action before toolchain verification would cross the trust boundary.

Prove ordering by withholding the open acknowledgment until the greeting arrives. Test refusal, cancellation, reuse, credit, binary miss, wrong identity and lost links. Compare startup allocations and wire frames, then run the four-object fixture on empty client stores, clean rebuilds and edits against plain Zig and 0.10.1. Keep offline fresh worker homes separate from already populated live caches.

The [client's copy of the worker binary](../research/reaching-machines.md#saving-a-worker-binary-for-later-upgrades) is a possible base for future patches. Serialize only publication of that copy within a pool. Check for an existing file after acquiring the lock so a failed attempt can be retried. Share the upload compressor's bounded copy and SHA-256 check with the atomic writer. A missing, truncated, grown or replaced executable must leave no new file. Keep full verification when reading the base for a patch. Benchmark one and four simultaneous requests for the same missing file.

### File transfers

Reuse at most two transfer buffers per process for reads and delta reconstruction, each capped at 16 MiB. Read the entire expected file and check EOF on every use. The pool owns only spare capacity and conveys no trust in previous bytes. Return buffers only after all readers, including background digest checks, finish.

Measure the [full round trip](../reports/wire.md#sender-and-receiver-together) on real Zig outputs. Overlap independent checks on large buffers. Join every check before sending a frame or publishing a file. Limit extra work to one additional goroutine per direction and measure one-core and multicore results separately.

Sibling outputs can share one base. Keep at most one anchor index per connection, keyed by the verified base digest and size. Keep no file contents in the index. Read and verify both files on each send, including after a cache change. Measure first-use and reused-index framing separately.

On a worker hit, keep up to 16 MiB of verified output bytes until the client chooses which files to fetch. Send the same bytes that passed verification. Release them when the request ends. A miss or corrupt hit must discard every snapshot before compilation. Larger files keep the existing streaming and verification paths.

For incremental outputs, compare aligned spans before indexing the base. Try the verified base before whole-file compression. Skip compression when the patch including its SHA-256 header beats the minimum possible DEFLATE size. Otherwise stop compressing once the compressed bytes reach the competing size. Keep the same decoder, frame format and integrity checks. Measure sender framing and reconstruction separately.

A debug object can be ten times larger than the source that produced it, so the download dominates remote builds.

1. Avoid the transfer by [compiling where it finishes first](scheduling.md).
2. Announce output hashes first. The client then requests only the files it lacks.
3. Send several small files without waiting for each reply.
4. Verify the toolchain while opening the job stream, before sending the first action.
5. Compare compression levels on real outputs and links with the [transfer benchmark](../reports/codecs.md).

### Round trips per job

On a connection with a 235 ms round trip, each question and answer costs a small job more than its compile. Protocol 9 asks up to three in sequence. Protocol 10 asks one when files are small. [Counts and causes](../reports/worker-round-trips.md).

**Inputs travel with the request.** The client sends the action, then the small inputs this build has not seen on that worker. The limit is 128 KiB of uncompressed source and 256 files per job. Above it, the most recently changed files go first, because a worker kept from an earlier build usually lacks only those. The worker reads them before it looks at the action, so a rejected action or a cache hit leaves the stream usable. It stores only inputs the action declares, after checking each SHA-256 digest, and asks for anything still missing. A source that changed since planning is never sent.

**Outputs travel with the answer.** The request names files the client holds by 8-byte digest prefix, as the fetch request already did. The worker skips outputs on that list and sends the rest as differences from those files where that is smaller. The limit is 256 KiB per job after encoding, including a long compiler reply. It applies to encoded bytes because a 10 MB debug object can differ from a held file by 7 KB. The worker encodes up to 16 MiB of outputs before it answers and keeps the ones above the limit in memory until the client has chosen. The client checks every digest and fetches whatever the worker left out.

**Extra traffic.** Files the other side already had are wasted bytes. `spare_sent_bytes` and `spare_received_bytes` [report them per job](../contracts/cli.md). Jobs that start together can each send the same new input.

When the client [finishes its own copy first](scheduling.md), the worker still sends its outputs. Before protocol 10 the client skipped them if its own compile had produced the same bytes. Those jobs end in a `local` event, which reports no transfer. The output limit bounds the loss for each of them.

**Large outputs.** Each stream may have 1 MiB on its way before the reader acknowledges some of it. The reader used to acknowledge every half window. Reads rarely end exactly there, so almost half the window stayed unused. It now acknowledges every eighth. The window and its memory limit are unchanged. A 1 MiB window still caps a stream at about 4 MB/s on a 235 ms connection.

**Toolchain check.** The first job on a new stream still waits for the verified toolchain before it sends an action. That round trip stays.

**Versions.** The greeting carries the protocol number, and a worker refuses any other. The client also starts its own uploaded worker binary, stored under its SHA-256. [Kept sessions](sessions.md) are keyed by the full remote command, which contains that digest, so a client never receives a session that another Gust build opened.

**Later removal of a named file.** The client can prune a file it named before a long compile ends. A difference against it then fails verification and the job is retried, as for any broken transfer.

## Settings

None; `--trace` reports per-step startup totals.

## Failure handling

Corrupt/missing memoized data counts as absent; wrong values trigger existing mismatch fallback to plain Zig; writes use atomic rename.

## Implementation steps

1. Add per-step trace timings and benchmarks for each table row.
2. ~~Share source hashes per build.~~ Done.
3. ~~Skip correct outputs + Linux cloning.~~ Done.
4. ~~Linux discovery memoization + invalidation tests.~~ Done.
5. ~~Parallel toolchain walk.~~ Done.
6. Improve transfers.
7. Re-profile for further vector candidates.

## Checks

Use [routebench](../../scripts/routebench/main.go) with `--fresh-global` to include Zig's one-time setup. Each measured round already has its own temporary project and Gust store. Give plain Zig and Gust separate sibling global caches in those directories, drop inherited local cache overrides and keep the isolated global cache through the replay phases. Leave the default environment and all worker caches unchanged. Use the same rotated routes, output checks and trace requirements in both modes.

Mid-build shared-source edit (same size, restored mtime); single-factor invalidation (compiler, lib file, `ZIG_*`, cwd, CPU features, deleted Zig runner); output content/mode/symlink/delete changes; mutating restored outputs leaves cache intact (clone + non-clone FS); identical keys/outputs on both supported Zig versions.

## Measurement

Paired comparisons via [compare-builds.py](../cookbook/verification.md#compare-two-gust-revisions), extended to record user/sys CPU, peak RSS, read/write bytes, and process count; publish non-wins too.

## Out of scope

Modifying Zig, skipping post-compile input checks, memory-only caches.

## Limits

New compilations cannot finish faster than the compiler itself; huge speedups apply only where cache hits skip compilation and must state workload/baseline.

## Open questions

- What fraction of warm builds is Zig's own runner (Gust's floor)?
- Is a long-lived coordinator worthwhile after step 4 vs added state complexity?
