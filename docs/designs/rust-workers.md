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

### Results in another folder

**Two checkouts of the same code can share a library if the checkout's folder cannot reach it.** That is the case when `--remap-path-prefix=FOLDER=/name` gives both folders the same name, and for packages outside the checkout, such as those from a registry.

**Problem.** The action key contains every absolute path of the command: the source, the target directory, dependencies, the package folder and the remap option. Gust 0.10.3 therefore never finds a Rust result in a second checkout, with or without a remap.

**Evidence, tested 2027-01-03** with plain rustc and Cargo 1.70.0, 1.85.0, 1.95.0 and 1.101.0 in two folders with names of different length, without debug information and with `debuginfo=1` or `2`:

| Library | `.rlib` and `.rmeta` in both folders |
| --- | --- |
| No remap, source inside the checkout | Different |
| Remapped checkout | Equal. Cargo also keeps the filenames and `-C metadata` equal, because it leaves `RUSTFLAGS` with a remap out of its hash |
| Remapped checkout, with a second remap for a folder inside it | Equal |
| Remapped checkout, followed by a remap for a folder above it | Different. The last match wins, so the checkout's own name appears |
| Remapped checkout, source includes `OUT_DIR` | Equal in this test. Code could still store the value of `env!("OUT_DIR")` |
| Remapped checkout, source stores the length of `env!("CARGO_MANIFEST_DIR")` | Different, and the folder itself appears nowhere in the file |
| No remap, source outside the checkout, output and dependencies inside it | Equal |

The `.d` file and rustc's artifact messages name the real folder in every case.

**A second key.** The action key stays as it is, for the client, the workers and every existing entry. If it finds nothing, the client computes a shared key from the same action with one change: a fixed marker replaces the checkout's folder in these places only.

- the working, package, generated and workspace directories and the directories of `..` paths
- the paths of all inputs
- the source, `--out-dir`, `-L` and `--extern` arguments
- the `FOLDER` part of a remap

Everything else stays literal, including other folders, the number and order of remaps, their target names, compiler settings and the values of `env!` variables. A crate that reads `env!("CARGO_MANIFEST_DIR")` or `env!("OUT_DIR")` therefore has another key in another folder and compiles again. So does a library that depends on one whose bytes changed.

**Which folder.** The innermost remapped folder that contains Cargo's workspace, or else the workspace.

**When there is a shared key.** All of these must be true. Otherwise only the action key applies.

1. No procedural macro, link or incremental compilation is involved. Macros can read the folder without telling rustc, and incremental output contains random characters.
2. For the working directory and each source inside the folder, the last matching remap is for this folder or one inside it. Without such a remap, all of them must be outside the folder.
3. Every remapped folder is an absolute path that Gust can compare. The checkout's path contains only letters, digits and `/ . _ + @ , ~ -`, so it looks the same in every file that names it.

**Storing.** Gust replaces the folder by the marker in the `.d` file and the artifact messages. It stores nothing under the shared key if the folder appears in a library, in a warning or anywhere else. This search is a second guard. It cannot see a hash or a length, which is why the conditions above come first. A short folder such as `/src` also occurs inside other paths, so its libraries are often not shared. A trace then shows a `cache` event with the reason.

**Using.** The second checkout scans its dependencies, as for any lookup. Gust fills its own folder into the `.d` file and the messages, compares the dependencies and variables in the `.d` file with the scan, and rechecks all inputs before it writes the files.

**Workers** run rustc at the client's paths, so their output can be shared in the same way. Their own cache keeps the action key. Another client with another folder does not benefit from it.

**Existing entries** stay valid in their folder. They are not copied to the shared key, so the first build in a second checkout after an update compiles once.

### Package files that macros do not read

**A worker gets the contents of large package files only if a macro opens them.** Nobody has to configure anything beyond the existing permission in `GUST_RUST_HERMETIC_PACKAGES`.

**Problem.** A macro can read any file of its package without telling rustc. For a permitted package Gust therefore hashes and sends every file. With 64 MiB of unused data beside the source, all of it is sent. Above 8 GiB the crate stays on the client, with the reason `invalid Rust action` or `unsupported file`.

**What the worker sees.** Files that rustc reports, dependencies and small package files are sent as before. Gust adds package files in order of size until their total reaches 1 MiB. For each larger file the action has only the path and the size. The worker creates an empty file of that size.

| What a macro does with such a file | Result on the worker |
| --- | --- |
| Nothing | The library is used and stored |
| Checks that it exists, lists its folder or asks for its size | The true answer. The library is used and stored |
| Opens it, even if the macro then ignores an error | The worker stops the compilation and discards its output |

After the third case the client hashes all files and sends the job again with their contents. The `remote` event names the file in `reason`.

**An edit does not repeat the rejection.** The client remembers the read per package folder, crate, compiler and set of large files. From then on it sends every file at once, which is always correct and costs only the transfer. Editing a source or a large file keeps the record. Adding or removing a large file forgets it, and the macro gets one new chance. So does `gust cache prune`, which deletes old records. If all files together exceed the limit, the client tries once more without them after each edit, because the macro might no longer need them.

**How the worker notices.** It watches the folders of these files with Linux inotify from outside the sandbox. The kernel reports each opened file before the macro can read from it. Tested on 2027-01-03 with Bubblewrap: opens by path, through a symbolic link and relative to the current directory are reported. Existence checks, listings and sizes are not. Before each compile the worker opens one of the files itself and refuses the job if no report arrives.

**What it cannot notice.** A macro can see that a file has another modification time, owner, permissions or disk usage. This already applies to every file on a worker. Files that Git ignores and hidden files are missing on the worker, as before. The permission says that macros do not depend on them.

**Cache key.** It contains the path and size of each withheld file, so adding, removing or resizing one compiles again. Changed contents with an equal size do not, because the compilation never read them. Packages with at most 1 MiB of such files keep their keys.

**Size limit.** One compilation can have inputs of 8 GiB in up to 100,000 files. Gust adds up the file sizes before it hashes anything. Beyond the limit the crate compiles on the client, and the reason names the total, the limit and the largest folder relative to the package.

| Alternative | Why not |
| --- | --- |
| A setting that names folders, such as `GUST_RUST_MACRO_EXCLUDE=app/assets` | A folder missing on the worker looks like a valid “no” to a macro. Making it safe needs the same detection, and then the setting adds nothing |
| `exclude` in `Cargo.toml` or the list from `cargo package` | It describes what is published. Unused assets are often part of that, and changing it changes the package |
| A folder that exists but cannot be read | `Path::exists` returns false for its files, and a macro can ignore a failed read |
| Sending a file when the macro opens it | The compilation has to wait for the network inside an open call. That needs a file system of its own |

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
