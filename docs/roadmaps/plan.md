---
kind: roadmap
topic: build acceleration
audience: users, contributors
---

# Gust implementation plan

Gust (**Give Us Spare Threads**) turns [the brief](../brief.md) into ordered tasks with acceptance checks. Prefix builds with `gust` while preserving build graph, compiler, linker, targets, flags, exit status, diagnostics, and tests; cache locally, distribute independent misses to trusted Sortie workers with local fallback, and remain useful with zero workers. **Zig first.**

## Milestones

Target releases in priority order (push tested work immediately; intermediate releases allowed):

| Release | Scope | Tasks | Design | Done when |
| --- | --- | --- | --- | --- |
| **0.6.0** Everyday use | Update, doctor, cache care, completion, fast repeat connections and automatic routing | **Self-describing command line**, **Operational path**, **Install and update**, **Human and agent experience**, **Release checks**, **Local and remote scheduling** | [Command line](../designs/cli.md) · [Scheduling](../designs/scheduling.md) · [Sessions](../designs/sessions.md) · [Install](../designs/install.md) | A new user can install, build, connect workers and update by following the README alone |
| **0.7.0** Less overhead | Warm builds start faster, transfers shrink and workers run multiple jobs | **Efficient transfers and routing**, **Parallel worker streams**, **Zig startup**, **Hot cache**, **Coordinator overhead** | [Zig workers](../designs/zig-workers.md) · [Worker slots](../designs/worker-slots.md) · [Hot path](../designs/hot-path.md) | Warm builds use less time and CPU than 0.6.0 |
| **0.8.0** C code in Zig projects | Zig projects with C code and system libraries are cached too | **Zig with C sources**, **Zig with system libraries** | [C code](../designs/zig-c-code.md) | Public packages with C code are restored byte for byte, and the checker finds every file the compiler reads |
| **0.9.0** C and C++ workers | Enrolled machines compile C and C++ with GCC, Cosmopolitan builds are cached, repeated transfers shrink and builds are reproducible | **Direct C and C++ workers**, **Arch Linux packages**, **Efficient transfers and routing**, **Reproducible builds** | [C and C++ workers](../designs/cpp-workers.md) · [Cosmopolitan](../designs/cosmopolitan.md) | Objects from workers match local ones, no known edit returns an old object, and the reproducibility check passes |
| **0.10.0** Larger Zig projects | Evidence for large projects, and the cases that still fall back to Zig | **Project coverage**, **Public Zig project survey**, **Go 1.27**, **SIMD**, **Resource evidence**, **Worker cache care**, **Reproducible releases**, **Reproducible builds**, **Large fleets**, **Providers** | [Zig workers](../designs/zig-workers.md) · [Large fleets](../designs/large-fleets.md) · [Providers](../designs/providers.md) · [Project coverage](../designs/project-coverage.md) | The generated project passes on both Zig versions with fixed coverage counts and published resource figures |
| **0.11.0** More Zig builds and faster links | Use the cache and workers for Zig builds that Gust skips today, including `zig build --watch`. Opt-in fast linking for native C, C++ and Rust | **Zig builds with very long commands**, **Trace every skipped Zig build**, **Cache and workers in Zig watch mode**, **Faster C and C++ linking**, **Worker cache comparison**, **Automatic distribution under load**, **Sustained compilation**, **Experiment caveats**, **Cache and scheduling** | [Incremental builds](../designs/incremental-builds.md) · [Linking](../designs/linking.md) · [Sustained compilation](../designs/sustained-compilation.md) | A Zig program with 400 modules and an undone edit in watch mode both come from the cache, linked programs preserve behavior and the worker comparison publishes verified evidence |
| **0.12.0** More C and C++ | Clang, cross compilers and kernel builds on workers | **Direct C and C++ workers**, **Linux kernel builds**, **Cross-compiling C and C++**, **Compile C with debug information only once** | [C and C++ workers](../designs/cpp-workers.md) | Remote objects match local ones across the listed header, option and target cases, and a kernel builds with GCC and LLVM |
| **0.13.0** Rust workers | Enrolled machines compile whole Rust crates, and Rust's incremental compilation keeps working on the client | **Direct Rust workers**, **Rust incremental compilation**, **Return Rust incremental state from workers**, **Procedural macros and Rust links**, **Large Cargo workspaces**, **Parallel Rust transfers**, **Rust results in another folder**, **Large files in Rust packages with macros** | [Rust workers](../designs/rust-workers.md) · [Incremental compilation](../designs/incremental-builds.md#6-rust-incremental-compilation) | A multi-crate workspace matches plain Cargo through edits, failures and lost workers |
| **0.14.0** More compilers | Go, C3, Fil-C and Hare projects use the same workers | **Go builds**, **C3 builds**, **C3 through a symbolic link**, **C3 compiles with warnings**, **Fil-C builds**, **Hare builds** | [C and C++ workers](../designs/cpp-workers.md) | A public project in each language matches its plain build and compiles on workers |
| **0.15.0** Build tool coverage | `gust TOOL` works for the tools in the support list | **Build tool support**, **Stock Rebrew workers** | [Wrapper guide](../cookbook/traditional.md) · [Rebrew boundary](../designs/rebrew.md) | Each supported tool builds a representative project with the same outputs and exit status as without Gust |
| **0.16.0** Fast rebuilds after an edit | Only the files, packages and crates you changed compile, and workers can help. In Zig and Rust, only the changed code inside a program or crate compiles, on your computer or on a worker. Gust picks the one that should finish first. In Zig this works in a normal `zig build`, without watch mode | **Fast Zig edits without watch mode**, **Get ready for Zig 0.18, which is not released yet**, **Zig on Mac and ARM clients**, **Selective rebuilds in every language**, **Incremental compilation on workers** | [Edits](../designs/incremental-builds.md) · [Zig workers](../designs/zig-workers.md) | An edit under plain `gust zig build` recompiles only the changed code with the same behavior as a clean build, a check for every language shows that Gust recompiles the same files as the plain tool, and a one-line edit sent to a worker redoes only the changed code there |
| **1.0.0** Stable | A settled command line, cache and worker protocol | **Target projects**, **Linux From Scratch**, **BLFS workstation** and everything above | | No open task here, and a full release rehearsal passes on all platforms |

### Readiness review

**Concatenated embeds** extend the project coverage milestone after 0.10.1. Require all 14 actions to hit in the default [generated graph](../reports/project-coverage.md#concatenated-embeds).

Five reviewers checked the roadmap against the merged code. The [verification record](../reports/readiness.md) distinguishes merged work from published releases. The [corrections and regression checks](../reports/readiness.md#corrections-and-checks) cover the reproduced output differences, cancellation, worker status and cache reports. Confirm release readiness with the final candidate.

### Next steps

**Parallel 0.11.0 Zig batch (2027-01-03).** Three subagents work at the same time, each in its own worktree with its own PRs. The coordinating agent reviews and merges them. The allowance ends with this batch.

| Work | Branch | Done when |
| --- | --- | --- |
| [Zig builds with very long commands](#native-incremental-builds) | `feat/zig-long-commands` | A program with 400 modules is a `hit` on its second clean build on Zig 0.16.0 and 0.17.1 |
| Share of work sent to workers, a diagnostic for [allocation under load](../designs/large-fleets.md#allocation-under-load) | `feat/worker-share` | Offline evidence shows whether the default job budget limits how much work reaches workers. Timings on the four live workers stay open until a host with Sortie access runs them |
| [Trace every skipped Zig build](#native-incremental-builds), then [cache and workers in Zig watch mode](#native-incremental-builds) | `feat/zig-watch` | Every skipped Zig compile step has a `pass` event, and the [watch checks](../designs/incremental-builds.md#checks) pass |
| [Rust incremental compilation](#native-incremental-builds), started after the long command work had merged | `feat/rust-incremental` | A distributed dev build equals plain Cargo byte for byte and every explicit incremental setting is honored |

**Second parallel batch (2027-01-03).** Five more subagents, each with its own worktree and PRs. The allowance ends with this batch.

| Work | Branch | Done when |
| --- | --- | --- |
| Fewer round trips per worker job, part of [efficient transfers and routing](#2-sortie-distribution) | `feat/worker-round-trips` | A test with simulated delay counts the round trips of a fresh, repeated and cached job, and a new job needs fewer than in 0.10.2 with the same checks |
| [Fast Zig edits without watch mode](#native-incremental-builds) | `feat/zig-fast-edits` | An opt-in edit under plain `gust zig build` recompiles only what changed, behaves like a clean build and never reaches the store or a worker |
| [Zig with C sources](#1-compiler-boundary-and-correctness), remaining cases | `feat/zig-c-coverage` | More search paths, macro includes and linked programs are cached with byte parity and an invalidation test for each |
| [Selective rebuilds in every language](#native-incremental-builds) | `test/incremental-languages` | One automated check per supported language compares which files, packages or crates compile after an unchanged build and one edit with the plain tool |
| [Install and first use](#release-readiness) | `test/clean-install` | An automated walkthrough follows the README and the agent skill word for word from an empty home directory |

**Project guides and follow-up features.** This batch has three reviewers checking the guides and seven implementers covering Zig embeds, portable Zig C includes, CMake assembly, native link memory, Rust's bundled LLD, worker ranges and safe uninstall. One additional agent measures build, push and CI cost. Verify each change, merge it when ready and remove the corresponding worktrees. The extra agent allocation ends with this batch.

**Parallel work after 0.10.1.** The owner authorized 15 subagents for this batch only, with the same four enrolled workers. Commit and push small steps, open focused PRs, review the changes against current main, resolve conflicts and merge verified work as it becomes ready. A completed task needs its tests, documentation and evidence. Keep milestone status separate from individual PR status.

| Work | Acceptance focus |
| --- | --- |
| Zig runner, header discovery and shared-library consumers | Isolate first-use setup, eliminate false libffi probes and compare linked output, paths and invalidation with plain Zig. |
| Worker routing | Reduce unnecessary waits on small jobs and preserve explicit routes, retries and worker placement. |
| 0.11.0 | Measure LLD, mold and Wild. Implement opt-in native C, C++ and Rust linking with verified fallback. |
| 0.12.0 | Extend Clang, prefixed drivers and kernel verification with the original compiler and target. |
| 0.13.0 | Expand Rust workspace distribution and test cache behavior on edits, failures and worker loss. |
| 0.14.0 | Implement and exercise Go, C3, Fil-C and Hare integration on real toolchains where available. |
| 0.15.0 | Cover additional build tools through normal commands, preserve execution boundaries and record unsupported cases. |

- **0.6.0 (done):** unauthenticated `curl` installer & `gust update` (`gh` fallback), `gust schema`/JSON errors/suggestions/`--dry-run`/`version --json`, 4-VM `workers disconnect`, `GUST_ROUTE=auto` + live [routing measurements](../reports/routing.md), per-build shared source hashing, 0.6.0 release + upgrade/rollback check over 0.5.0.
- **0.7.0 (done except resource report → 0.10.0):** Linux startup memoization ([startup.md](../reports/startup.md)), skip unchanged outputs ([outputs.md](../reports/outputs.md)), Linux reflinks, Zig 0.17 `build.zig` cache, auto-routed Rust workers, [warm build report](../reports/warm-builds.md), worker silence timeout ([large-fleets.md](../designs/large-fleets.md)).
- **0.8.0 (done):** Linux client Zig C-source & system-lib caching ([zig-c-code.md](../reports/zig-c-code.md)), local Rust library caching, kept Cargo sessions, Ubuntu/Debian GCC Rust links ([rust-rebuilds.md](../reports/rust-rebuilds.md)).
- **0.9.0 (done):** GCC C/C++ workers ([cpp-workers.md](../reports/cpp-workers.md)), Cosmopolitan caching, delta wire transfers ([wire.md](../reports/wire.md)), CI reproducibility checks, stale-cache audit fixes + tests.
- **0.9.1:** [Worker job budgets](../designs/worker-slots.md), verified [Linux kernel placement](../reports/wire.md#live-kernel-placement), faster transfers and [Rebrew delegation](../cookbook/traditional.md#rebrew). Stock Rebrew worker support remains open.
- **0.10.0** covers [larger Zig projects](../reports/project-coverage.md) on both Zig versions and four live Sortie workers. The trace now identifies named pass-throughs. Worker library archives no longer contain the temporary job path.
- **0.10.1** brings together the independently reviewed [coverage checks](../designs/change-coverage.md) and five follow-ups.
  1. [Four further public projects](../reports/zig-survey.md) exposed shared-library link arguments and a false header probe after the [first four packages](../reports/zig-c-code.md#what-the-public-packages-revealed).
  2. Extend [stripped Linux-musl objects](../designs/zig-workers.md#first-worker-route-for-zig-c-objects) on workers to more C preprocessing cases. [Four-worker results](../reports/zig-c-code.md#explicit-target-objects-on-sortie) cover both Zig versions.
  3. Eligible Zig 0.17.1 [header translations](../reports/zig-c-code.md#header-translation) cache locally on Linux.
  4. [Worker cache limits](../designs/worker-cache.md) support one-time pruning and preview on enrolled machines.
  5. [Verified cache hits and restores](../reports/outputs.md#verification-allocations-after-0100) reuse bounded verification buffers.
- **0.10.2** publishes everything merged since 0.10.1 without waiting for the rest of 0.11.0: credential files stay off workers, stale Zig C results are fixed, long Zig commands are cached and every skipped Zig build is traced. The [changelog](../../CHANGELOG.md) lists all changes. Watch mode and the worker job budget follow in the next release.
- **Cold builds after 0.10.1.** Four improvements merged. Compare fresh builds, clean restores and edits with the same compiler and build graph. Use only the four allocated workers for live comparisons.
  1. [Toolchain fingerprints](../designs/hot-path.md#cold-toolchain-fingerprints). [Tests](../../internal/zig/fingerprint_snapshot_test.go) preserve both key formats and reject changed inputs. [Fresh, warm, clean and edit measurements](../reports/toolchain.md#cold-fingerprints-after-0101) cover both Zig versions. Pure Zig lookup heap bytes and graph edit time increased.
  2. [Cold output capture](../designs/hot-path.md#7-capture-compiler-outputs-with-one-digest) compares staged and source bytes with one digest. [Tests](../../internal/store/capture_test.go) cover failures, concurrent publication and cross-mount staging. [Measurements](../reports/capture.md) show 1.51× faster capture of a rewritten Zig executable on Btrfs and 1.04× faster fresh eight-program builds. Clean restores and edits were slower.
  3. [Cold worker setup](../designs/hot-path.md#cold-worker-setup) queues greetings while streams open and shares a bounded patch base copy. [Ordering and cancellation tests](../../internal/relay/greeting_test.go) and [four-worker comparisons](../reports/worker-setup.md) cover placement, retries, resource use and wire traffic. Separate binary uploads through the gateway remain possible.
  4. [First CPU query](../designs/hot-path.md#first-linux-x86-64-cpu-query) on Linux x86-64. [Parity tests](../../internal/zig/native_test.go) cover both Zig versions. With both caches empty, [first-object times](../reports/native.md#first-object-with-empty-compiler-and-gust-caches) fell from 2.19–2.40 s to 182 ms, still above plain Zig.

[Combined cold measurements](../reports/cold-builds.md) include both [fresh compiler caches](../research/zig-and-scheduling.md#what-a-cold-graph-measures) and a populated global cache. A first native object improved up to 14×. The eight-program graph with a fresh global cache took 2.8% longer before the runner change.

### First Zig graph

[Initial Maker setup](../designs/hot-path.md#first-maker-compilation) uses the self-hosted backend on eligible Linux x86-64 clients. [Selection and fallback tests](../../internal/zig/maker_test.go) include byte parity with direct AArch64 cross-compiles on Zig 0.16.0 and 0.17.1. [Two-host measurements](../reports/cold-builds.md#first-maker-compilation) show 7.14× faster first graphs against previous Gust and 6.90× against plain Zig with empty caches. Writes increased. Fresh builds with a populated global cache took 2.6% longer than before.

### Bazel and Buck2

[Native client delegation](../designs/providers.md#bazel-and-buck2) preserves the selected cache and executor. [Linux verification](../reports/native-clients.md) covers byte-equivalent C actions, native reuse, edits and failures. A compatible Gust execution service remains open.

### Risks

| Risk | Mitigation |
| --- | --- |
| Stale cache hit | Complete keys + invalidation tests before shipping |
| Workers slow builds | Local-first scheduling + `--local` escape hatch |
| Runaway test OOM | [Headless resource limits](../cookbook/headless.md#resource-limits) |
| Ephemeral test VMs | Offline protocol suites; nothing durable on workers |
| Breaking Zig protocol | Unknown versions stay uncached until verified |
| Unavailable hosted CI | [Local release process](../../RELEASES.md) runs identical verification |

## Work queue

Run `make plan` at session start, after every checkpoint, and on context resume. Finish code, tests, and docs per task, commit and push, and mark `[x]` only with linked evidence.

### 1. Compiler boundary and correctness

- [x] **Language split**. Universal Zig shim + Go coordinator/worker in one binary (with Go fallback); see [ADR 0001](../decisions/0001-compiler-boundary.md), [ADR 0002](../decisions/0002-implementation.md), and [engines.md](../reports/engines.md).
- [x] **Zig first**. Intercept `gust zig build`, direct compile, test, and run on Zig 0.17.1 and 0.16.0 with local build runner and [verification checks](../cookbook/verification.md).
- [x] **Verified input and output cache**. Key compiler, target, flags, imports, and embeds; verify outputs, reject concurrent edits, pass through unsupported work ([build.md](../architecture/build.md), [fleet.md](../cookbook/fleet.md)).
- [x] **Project coverage**. [`make projectcheck`](../cookbook/verification.md#generated-zig-projects) compares a deterministic mixed graph with plain Zig through edits, failures, concurrency and foreign targets. [Regression checks](../../scripts/projectcheck/coverage_test.go) enforce cache keys, per-artifact pass-throughs and placement. [Measured](../reports/project-coverage.md) on Zig 0.16.0 and 0.17.1 with four live workers.
- [x] **Concatenated embeds**. [Literal chains](../designs/zig-workers.md#concatenated-embed-paths) use the exact file bytes on clients and workers. [Scanner and invalidation tests](../../internal/zig/embed_test.go) and [generated graph results](../reports/project-coverage.md#concatenated-embeds) cover same-size edits on both compilers with local and offline worker builds.
- [x] **Public Zig project survey**. [Measurements](../reports/zig-survey.md) and [timing tests](../../scripts/zigsurvey/timing_test.go) cover per-artifact fallback attribution separately from the generated project.
- [ ] **Zig with C sources**. [Design](../designs/zig-c-code.md). **Done on Linux clients** ([zig-c-code.md](../reports/zig-c-code.md), [ccodecheck](../../scripts/ccodecheck/main.go), [translation checks](../cookbook/verification.md#zig-translation)). [Portable C objects](../cookbook/fleet.md#verify-c-objects-in-zig-builds) work on Zig workers. Remaining work includes linked programs on workers, additional search paths there and macOS clients.
  - **Header rules of real packages.** mbedTLS, zstd and libpng are [restored after a clean build](../reports/zig-c-code.md#header-rules-that-real-packages-need). [Unit tests](../../internal/zig/headers_test.go) and [ccodecheck](../../scripts/ccodecheck/main.go) cover undefined, ambiguous and pasted macros and renamed header probes.
- [ ] **Compile C with debug information only once**. Gust compiles C in a private cache. If that path is left in the result, Gust discards it and Zig compiles again. [Measured](https://github.com/ywy50/gust/pull/173) in 14 of 28 Windows, 4 of 40 macOS and 0 of 88 Linux cases, all with debug information. Two ideas, neither tried:
  - **Windows:** plain Zig itself varies with debug information, so Gust can hand these compiles to Zig right away.
  - **Every target:** give the private cache a path of the same length beside the project's cache and replace it in place. This would also remove most of the code that renames library members. Needs an answer for read-only projects.
  - **Project include directories on Zig workers.** [Top-level `-I`](../designs/zig-workers.md#project-include-directories) with a closed set of project headers passed [ordering, invalidation and fallback tests](../../internal/zig/cinclude_test.go) and [offline worker comparisons](../reports/zig-c-code.md#project-include-directories-on-an-offline-worker) on both Zig versions. Per-file include flags and mixed project and bundled searches remain local.
  - **Header discovery on Linux.** The [scanner tests](../../internal/zig/headers_test.go) and [compiler fixture](../../scripts/ccodecheck/main.go) verify quoted macro includes, edits, shadowing, unrelated string constants and uncached ambiguous directives. [Retained-cache checks](../../internal/app/cobject_test.go) on both supported versions compare misses and replay with fresh plain objects. [All four public libraries](../reports/zig-survey.md#header-discovery-on-linux) hit on three clean builds. Libffi's median clean time was 77 ms.
- [x] **Zig with system libraries**. [Design](../designs/zig-c-code.md): client-only system-lib caching verified by [ccodecheck](../../scripts/ccodecheck/main.go) and [foreign_test.go](../../internal/zig/foreign_test.go) (search paths, linker scripts, negative paths).
- [x] **Zig 0.17.1 translation**. The [Linux client cache](../designs/zig-c-code.md#translate-c-headers) has [byte, invalidation and fallback checks](../../internal/app/translate_test.go), including optional headers probed between comparisons and macros supplied on the command line. [Measurements](../reports/zig-c-code.md#header-translation) show faster hits and more expensive edits.
- [x] **Header paths and aliases**. [Version 4 client notes](../designs/zig-c-code.md#header-paths-and-aliases) fix [two causes of stale hits](../research/zig-c-inputs.md#header-paths-and-file-identity). [Five object checks and the public survey](../reports/zig-c-code.md#header-paths-and-file-identity) cover Zig 0.16.0 and 0.17.1, directory changes, linked headers and nine clean hits.

#### Linux shared library consumers

The [combined survey](../reports/zig-survey.md#combined-header-and-link-checks) verified all 47 installed paths and 27 clean hits over three rounds after integrating private C caches and generated header snapshots.

- [x] **Cache Zig shared library consumers**. [Planner tests](../../internal/zig/shared_object_test.go), [loader tag checks](../../internal/app/shared_object_test.go) and [generated library edits](../reports/project-coverage.md#after-caching-shared-library-consumers) cover the [Linux client cache](../designs/project-coverage.md#cache-linux-shared-library-consumers). The [public survey](../reports/zig-survey.md#linux-shared-library-consumers) restored all five linked executables.

#### Native incremental builds

**Selective rebuilds** compile only changed files, packages or crates, each one in full. They work with workers. **Incremental compilation** redoes only the changed code inside one of them, using the compiler's saved state. Today it works on the client only. **Incremental compilation on workers** adds it there. See [both per language](../contracts/languages.md#what-an-edit-recompiles).

The [design](../designs/incremental-builds.md) keeps both working and adds the cache and workers around them. The [research](../research/incremental-builds.md) records what each compiler supports today and plans. Zig keeps and expands incremental compilation. Take these in order. The Rust tasks are independent and can merge at any time.

- [x] **Zig builds with very long commands**. From 30 KiB of arguments Zig passes them in a file. Gust [verifies and expands it](../designs/incremental-builds.md#1-long-zig-commands). The [build test](../../internal/app/long_commands_test.go) makes a program with 400 modules a `hit` on its second clean build on Zig 0.17.1 and 0.16.0, and compares changed and foreign files with plain Zig. [Release checks](../../.github/workflows/release.yml) run it on both versions.
- [x] **Trace every skipped Zig build**. [One `pass` event](../contracts/cli.md#zig-builds-without-the-cache) with a reason for each build that stays with Zig, and one per step for `-fincremental`. [The test](../../internal/app/zig_pass_test.go) finds no compile step without an event on Zig 0.17.1 and 0.16.0. The [long command test](../../internal/app/long_commands_test.go) covers commands passed in an argument file.
- [ ] **Cache and workers in Zig watch mode**. Serve `zig build --watch`, `--webui`, `--fuzz` and the build server from the cache and workers when `-fincremental` is absent. Done when edits, undone edits, errors, interrupts and worker loss [pass](../designs/incremental-builds.md#checks). `-fincremental --watch` stays with Zig.
- [ ] **Get ready for Zig 0.18, which is not released yet**. The latest release is 0.17.1, and 0.18 has no release date. Prepare for the [changes already in Zig's development code](../research/incremental-builds.md#zig-018), including the removed `translate-c` step. Once 0.18 is out, follow the [new version guide](../cookbook/zig-version.md).
- [ ] **Fast Zig edits without watch mode**. [Keep the compiler running](../designs/incremental-builds.md#5-fast-zig-edits-without-watch-mode) between ordinary builds. Opt-in, starting with x86-64 Linux debug builds without C code. Zig plans this itself without a date. Never store or send these outputs. [Experiments](../research/incremental-builds.md#driving-the-compiler-directly) found it workable, and a [design](../designs/zig-fast-edits.md) settles how long a compiler lives.
- [ ] **Zig on Mac and ARM clients**. Use Linux workers from macOS and AArch64 clients once [output parity across hosts](../designs/zig-workers.md#6-more-clients) is proven.
- [x] **Rust incremental compilation**. Crates sent to workers lost `-C incremental`, which [changed the program](../research/incremental-builds.md#rust). Workers now [start from an empty directory](../designs/incremental-builds.md#6-rust-incremental-compilation) and still compile whole crates. Crates with compiler state stay on the client and every explicit setting is honored. The [build check](../../scripts/rustcheck/incremental_test.go) compares a distributed dev build with plain Cargo byte for byte and covers edits, errors, worker loss and interruption.
- [ ] **Return Rust incremental state from workers**. The first edit after a distributed build compiles the edited crate in full. Measure whether [sending the state back](../designs/incremental-builds.md#6-rust-incremental-compilation) saves more than the transfer costs. Check `gust cargo` with a real sccache 0.20 or later as well.
- [x] **Selective rebuilds in every language**. One [automated check per language](../designs/incremental-builds.md#7-selective-rebuilds-in-every-language) compares which files, packages or crates compile after an unchanged build, one edit and that edit undone with the plain tool. [All languages in the design table pass](../cookbook/verification.md#what-is-verified) with their real tools, and with a simulated worker where Gust can use one. Every pull request repeats them.
- [ ] **Incremental compilation on workers**. [Leave the compiler state on the worker](../designs/incremental-builds.md#8-incremental-compilation-on-workers) and send the next edit there, for Rust and Zig. `auto` picks the client or a worker, `remote` prefers the worker with the state, and a new cache-only route compiles on the client but uses workers' results. Done when the [checks](../designs/incremental-builds.md#checks) pass for each route.

### 2. Sortie distribution

- [x] **Sibling output encoding**. [Zig executable measurements](../reports/wire.md#zig-executable-edits) cover first-use and repeated bases, complete sender costs and verified output reuse. Full sends improved by 82.08% for debug and 97.98% for small in these trials.

- [x] **Incremental output framing**. [Paired measurements](../reports/wire.md#incremental-output-processing) show 99.65% less framing time for a localized edit. The full sender saved 83.41%. The 99% target remains open for broader transfers.

- [x] **Enrollment and placement**. Use [Sortie shell sessions](../cookbook/sortie.md) locally or over SSH. Persist explicit enrollment. Test four VMs, matching toolchains, client hits without connections, worker hits, lost workers, errors and AArch64 in [the fleet suite](../cookbook/fleet.md).
- [x] **Bootstrap**. Queue the toolchain handshake. Hash the worker and compress only on request. Check binary integrity, frame boundaries and replacement during upload in [transport tests](../../internal/fleet/transport_test.go).
- [x] **Cross-build connections**. A [private keeper](../designs/sessions.md) passes verified streams to later commands. On the live fleet a repeated check fell from 4.4 to 0.26 seconds. See the [report](../reports/sessions.md). [Tests](../../internal/fleet/keep_test.go) cover interruption, competing builds, expiry, changed workers, cancellation, unsafe directories and disconnecting during a build.
- [x] **Local and remote scheduling**. `GUST_ROUTE=auto` compiles on the client while it has room, uses workers for the overflow and overtakes slow workers at the end of a build. The [scheduler tests](../../internal/fleet/route_test.go) and the [fleet checker](../cookbook/fleet.md) cover it on both Zig versions. [Live measurements](../reports/routing.md) made it the default. See the [design](../designs/scheduling.md).
- [x] **Cache and scheduling**. [Caching](https://ywy50.github.io/gust/?tab=routing) · [Checks](../../scripts/cache-routing.test.mjs) · [Reproduction](../designs/scheduling.md#interactive-routing-guide). Tests cover 1,080 input combinations, seven named situations under each setting, movement between the computers and playback with reduced motion. [Scheduling](https://ywy50.github.io/gust/?tab=scheduling) shows whole builds. [TestPagesScheduling](../../internal/fleet/pages_schedule_test.go) compares 14 of them with the real scheduler.
- [ ] **Efficient transfers and routing**. [Design](../designs/hot-path.md#transfers). Avoid redundant upload, download, compression and verification work. Check distinct input and output digests, corrupted caches, bounded memory, queue cancellation and recovery under concurrent jobs. Measure cold setup, hot connection reuse, placement, wire bytes and misses separately on all assigned workers.
  **Done:** [small files travel with each request and answer](../designs/hot-path.md#round-trips-per-job), so a small job waits for one round trip. A [test on a simulated slow link](../../internal/fleet/roundtrips_test.go) counts them on both routes. [Counts](../reports/worker-round-trips.md). **Next:** measure the effect on worker share and the extra output traffic when the client finishes first, and measure whether the 1 MiB stream window holds back large outputs.
  [Full sender and receiver measurements](../reports/wire.md#bounded-buffer-reuse) on real Zig outputs show 85.81% and 95.57% reductions. The 99% target remains open. The two sequential output SHA-256 checks exceed both budgets on the test machine. Preserve verification in any alternative transfer design.
- [ ] **Large fleets**. [Design](../designs/large-fleets.md). Work with 100,000 machines and more. Carry all streams over one connection, choose a machine without scanning the fleet, send each shared file once and enroll ranges. **Done:** any number of logins can start at once, because [refused ones are tried again](../../internal/fleet/transport.go). [The scheduler](../../internal/fleet/schedule.go) takes about 6 µs per job with a million simulated machines, and [tests](../../internal/fleet/scale_test.go) cover random failures. A [relay on the gateway](../decisions/0005-relay.md) carries all streams over one SSH connection, as fast as [separate ones](../reports/relay.md). One session per machine [carries all of its jobs](../designs/worker-slots.md), so `sortie exec` is paid once per machine. **Next:** shared files at the relay and [multiple numeric ranges](#numeric-worker-enrollment).
- [ ] **Providers**. [Design](../designs/providers.md). Build on Sortie sessions, SSH hosts, containers and pods, each reached by a command from the user's configuration. Sortie stays the default. **Done:** `GUST_PROVIDER`, verified with a [custom command](../cookbook/fleet.md#check-other-providers) and real Docker containers. **Next:** several providers in one build, and a trial of the Remote Execution API.
- [x] **Parallel worker streams**. Implement the [worker slots design](../designs/worker-slots.md). The race checks cover lazy streams, upload recovery, capacity and placement. The [live checker](../cookbook/fleet.md#check-enrolled-sortie-workers) compares one stream with several and verifies the outputs.
- [ ] **Operational path**. `gust workers list`, `check`, `disconnect` and `gust doctor` report the pool, with JSON for agents. [Offline regressions](../reports/sessions.md#provider-changes-and-unused-caches) verify provider changes on direct and relayed sessions and complete reports before first cache use. **Remaining:** verify a new installation end to end with the same commands users run, and explain a worker's state after a failed build. Never provision or release infrastructure as a side effect of a build.

- [x] **Worker cache comparison**. [Interactive report](https://ywy50.github.io/gust/?tab=cache) · [Protocol, results and failures](../reports/worker-cache-discovery.md) · [Per-run observations](../reports/cache-discovery) · [Discovery design](../designs/result-index.md). The [100 automatic pairs](../reports/worker-cache-discovery.md#matched-results) had no fresh-client improvement on the VM route. The [distributed comparison](../reports/worker-cache-discovery.md#distributed-comparison) avoided 574 worker compilations but median elapsed time rose 26.15%. The X570 control used four local worker processes. [Directory measurements](../reports/routing.md#reading-actual-directory-records) distinguish simulated enrollment from real file reads.

  **Next under efficient transfers and routing.** Measure worker startup, read-only stream opens, waiting for each holder and returning verified output separately. Test reusing a read stream and reducing directory round trips against this same workload. Preserve the cold local path and ordinary fallback. A higher hit rate alone does not justify changing automatic routing.

- [x] **Automatic distribution under load**. [100 matched pairs](../reports/worker-cache-discovery.md#automatic-distribution-under-load) · [Per-worker evidence](https://ywy50.github.io/gust/?route=natural#proof) · [Scheduling](../designs/scheduling.md). Both versions passed [pilot and sample checks](../../scripts/projectcheck/automatic_test.go) on the direct Sortie client. Multiple VMs compiled new code in 59 baseline and 53 candidate step 1 builds. Step 3 restored 23 → 551 of 16,600 actions, with 8.54× the action protocol traffic. Preserve the [rejected pilots](../reports/worker-cache-discovery.md#pilot-outcome-and-second-workload) and the separate negative gateway result. [Pages validation](../../scripts/cache-report.mjs) checks every update.

#### Sustained compilation

Check the shared build key and the elapsed seconds for each condition directly in the [project comparison](https://ywy50.github.io/gust/?tab=sustained). Distinguish release numbers from development commits and worker program counts from times.

Report [what the denominators mean](../reports/worker-cache-discovery.md#which-results-could-have-been-reused) on the experiment pages. Check known worker suppliers by program and remaining recompiles separately. Measuring all usable copies at scheduling time requires independent evidence of availability. The old aggregate trials cannot supply it.

The [independent check of all four stores](../reports/worker-copy-check.md) found reuse of 0 of 7 available programs without discovery and 3 of 4 with it at 64 programs. At 309 programs the counts were 1 of 86 and 51 of 65. See [individual outcomes and timings](https://ywy50.github.io/gust/?tab=rebuilds#verified-copies). The client recompiled 14 programs with verified copies in the latter run. Measure reachability at dispatch and the cost of fetching versus compiling in a separate controlled comparison.

[Source sizes](../reports/zig-workloads.md) describe the generated JSON parsers in each build. The [generator check](../../scripts/projectcheck/inventory_test.go) measures both inputs again. Use the separate [scheduling experiment plan](../designs/scheduling-experiments.md) for policy comparisons. The pilot observations cannot establish an optimal policy.

[Guides and Experiments](../cookbook/documentation.md#keep-github-pages-current) have distinct headings and a responsive divider. The [navigation check](../../scripts/cache-freshness.test.mjs) verifies that each page appears once, guides come first and each link targets its own tab.

[Pages maintenance](../cookbook/documentation.md#keep-github-pages-current) now checks [affected views](../../scripts/cache-freshness.mjs) and compares the routing example with [real scheduler decisions](../../internal/fleet/pages_test.go) on every PR and publication. Keep historical results tied to their revisions.

[Trial 7 rebuilds](../reports/large-programs.md#rebuilding-the-309-programs) recovered 2 of 38 original worker results without discovery and 43 of 43 with discovery. Both versions restored all 315 jobs from a retained client store. [Trial 8 rebuilds](../reports/json-66.md#rebuilding-the-same-8192-programs) recovered 1 of 77 and 70 of 70 respectively. See [the timings and individual programs](https://ywy50.github.io/gust/?tab=rebuilds&trial=8). These are single comparisons.

[Trial 8](../reports/json-66.md) measured 8,192 parsers with 66 fields each. Mean CPU cost rose 93.23%. Workers contributed 77 and 70 programs. Neither version reached 25% or sustained simultaneous CPU use. Test the effect of [the 36-job budget](../reports/json-66.md#why-8192-programs-did-not-mean-8192-simultaneous-jobs) separately from total project size.

[Trial 7](../reports/large-programs.md#similar-total-compiler-work) used 38 and 43 results from workers on 309 programs parsing 258 JSON fields each. Total plain Zig CPU cost was within 1% of 8,192 two-field parsers. Only 3 and 1 seconds passed all five CPU checks.

[Trial 6](../reports/large-programs.md#four-records-in-one-compilation) measured 16 programs with 1,024 metrics each. Mean plain CPU time was 702.71 seconds. Neither version requested a worker.

The [16-program tests](../designs/sustained-compilation.md#fewer-large-programs) varied the code per program without changing the width. The second comparison used measured plain Zig CPU seconds to size the project and compared actual work, timing, worker CPU and accepted results.

At 16 programs with 64 extra fields, the [old version](../reports/cache-discovery/observed-2-baseline.jsonl) and the [new version](../reports/cache-discovery/observed-2-candidate.jsonl) both used zero workers. The comparison added 256 extra fields at 16 and 32 programs.

The [32-program baseline](../reports/cache-discovery/observed-4-baseline.jsonl) and [candidate](../reports/cache-discovery/observed-4-candidate.jsonl) both compiled all 38 jobs locally. The first sizing estimate had a negative intercept. Recalibrate at 64 programs with all controls.

The 64-program plain Zig timings gave a [target of 309 programs parsing 258 fields](../designs/sustained-compilation.md#fewer-large-programs) for a similar CPU cost to the original 8,192.

At [64 programs parsing 258 fields](../reports/large-programs.md), both versions used four new worker results. The client passed the CPU requirement in 13 seconds on each version. No second satisfied all five machines. Keep the 100 pairs blocked while measuring the next workloads.

[Fast release calibration](../reports/compilation-cost.md#calibration-for-fewer-large-programs) measured 1.959 CPU seconds per additional program with 64 extra fields and 11.063 with 256 extra fields on the X570 host. Retain the failed 1,024-field attempt.

The [first timed pair](../reports/live-load.md) saw 90 and 80 programs on workers. The client finished first in 89 and 80 races respectively. Neither build met the simultaneous CPU requirement. Continue with the declared heavier programs. Keep the 100 new pairs separate.

[Timing report](https://ywy50.github.io/gust/?tab=sustained#measured-load) · [Baseline measurements](../reports/cache-discovery/observed-1-baseline.jsonl) · [Import verified observations](../reports/worker-cache-discovery.md#publish-each-batch). Display a timing only alongside its verification status. Require the four measured routes and the placement trace before a speed comparison.

The [measurement runner](../../scripts/projectcheck/instrumented_test.go) persists [all timing baselines](../designs/sustained-compilation.md#measured-baselines) before checking outputs.

[Workload sizing](../reports/compilation-cost.md) verified that adding 64 typed fields increased compiler work. Run that variant on the same number of programs if the original fails.

[Allocation with a full client](../reports/routing.md#automatic-allocation-with-a-full-client) checked the automatic scheduler with two through one million available workers. With enough ready work it used every slot. Above 256 workers, numeric enrollment left room for one overflow job. Keep the [bounded client and full fleet requirement](../designs/large-fleets.md#allocation-under-load) open.

[First pilot placements](../reports/cache-discovery/sustained.jsonl) · [Original screening code](../../scripts/projectcheck/sustained_test.go). The first pilot omitted simultaneous CPU use. Its count-only procedure must never be used for the new measurements.

- [ ] **Sustained compilation**. [All four original sizes failed](../reports/sustained-compilation.md). Calculate demand, publish the [follow-up plan](../designs/sustained-compilation.md), and collect simultaneous compiler CPU use on all five machines and accepted placements from the first build on both versions. Increase demand and measure again if the requirements are missed. Keep every attempt. Only the 100 new matched pairs depend on qualification. No preset size ends the pilot.
- [x] **Experiment caveats**. [Separate overview](https://ywy50.github.io/gust/?tab=caveats) with evidence links, live and simulated results and [checked totals](../../scripts/cache-report.test.mjs).

#### Discover verified Zig results

**Implemented for portable Zig, controlled checks passed.** [Directory design](../designs/result-index.md) · [Scheduling design](../designs/scheduling.md#discover-verified-zig-results) · [Directory research](../research/result-index.md) · [Worker protocol research](../research/zig-and-scheduling.md#finding-exact-worker-results).

The [read-only worker tests](../../internal/worker/result_test.go) distinguish corrupt contents from I/O failure. [Scheduling checks](../../internal/fleet/discovery_test.go) cover competing jobs, cold gateways, interruption, outages, late pages and sparse enrollment. [Two isolated workers](../reports/routing.md#discovering-zig-results) verified object bytes, placement and compiler starts. Keep the [automatic comparison](../reports/worker-cache-discovery.md) separate.

1. Register verified remote results automatically. Check scope across providers, gateways and separate client stores. Confirm a local hit and explicit local mode make no network requests.
2. Warm only B. From a new checkout and empty client store, select A first and B second. Require two verified worker hits on B. Then give A a copy of `add.o`. Submit both jobs together, including `add` first. Require A to return `add.o` and B to return `mul.o`. Compare every object with plain Zig and assert no compilation, retries or source upload.
3. Exercise a changed input, an evicted record, missing or damaged output bytes, a removed worker, transport failure, cancellation and simultaneous replacement of a stale entry. Try another valid copy before compiling. Verify unadvertised results remain discoverable through normal worker use.
4. Measure cold, client-hit, worker-hit and edited builds separately. Record workers contacted, elapsed time, directory and action traffic and verified output bytes. Keep timing outside correctness gates.
5. Simulate 2, 10,000, 100,000, 1 million, 10 million, 100 million and 1 billion workers. These are test sizes, not limits. Cover compact ranges, nonadjacent holders and thousands of copies where the first usable location is on a later page. Bound lookup work by the requested keys and locations read.

#### Worker reservations and enrollment

The [handoff regression](../../internal/fleet/route_test.go) left one busy stream after cancellation in five of five runs before the fix. With the [slot returned before submission](../../internal/fleet/route.go), 100 race-enabled repetitions passed alongside queue and greeting cancellation.

The [pool validates its private enrollment once](../designs/large-fleets.md#validate-the-selected-worker). [Provider tests](../../internal/fleet/provider_test.go) cover caller mutation, invalid names, duplicates and index mismatches on direct and relay routes. [Measurements](../reports/worker-setup.md#worker-command-preparation) separate first and repeated commands. The [offline fleet passed](../reports/worker-setup.md#offline-checks). At one million names the [scheduler comparison](../reports/worker-setup.md#scheduler-cost-with-the-private-list) found about 16 MB more allocation per pool. Symbolic ranges remain open to avoid copying and validating every name at startup.

#### Numeric worker enrollment

The [automatic queue](../../internal/fleet/schedule.go) stops new dials after a [shared setup failure](../research/zig-and-scheduling.md#failures-shared-by-an-entire-pool). [Offline checks](../../internal/fleet/bootstrap_failure_test.go) verify bounded reservations, reuse of healthy streams and local fallback. A [worker-specific outage](../../internal/fleet/scale_test.go) still tries another machine.

[One numeric range](../designs/large-fleets.md#enroll-by-range) plus optional literal names implemented on a branch. [Offline tests](../../internal/fleet/range_test.go) cover direct and relay selection, providers, duplicates, endpoint validation and a billion names. [Measurements](../reports/worker-setup.md#numeric-worker-enrollment) cover the first reservation. Multiple ranges, bulk checks above 256 members and gateway groups remain open.

#### Short Zig queues on a cold gateway

[Automatic scheduling](../designs/scheduling.md#short-zig-queues-on-a-cold-gateway) uses a bounded delay before opening a cold gateway. [Queue tests](../../internal/fleet/gateway_queue_test.go) cover cancellation, failover, sustained demand and kept sessions. [Buffered greeting tests](../reports/worker-setup.md#cancellation-during-a-greeting) cover the shutdown race when a speculative connection is cancelled. [Three paired rounds](../reports/routing.md#short-queues-after-0101) avoided all three SSH launches and reduced fresh four-program builds from 2.63 to 1.52 s. The live fleet verified placement and recovery. Compare throughput on longer jobs and other networks.

### 3. Performance and resource use

- [x] **Development builds and push checks**. [Verified native shim reuse](../reports/shim.md#building-gust-itself) and [shared Make prerequisites](../reports/shim.md#push-and-ci-checks) measured locally. Hosted speed, Git transport improvements and the [performance targets](../brief.md#performance) remain open.

Stretch targets: **10,000× faster** and **99% fewer resources**. Always specify workload, baseline, and resource; publish regressions too; never weaken verification.

- [ ] **Go 1.27**. [go-1.27.md](../research/go-1.27.md) reviewed; pin, SIMD, and leak checks done. **Remaining:** open items in [go.md](go.md).
- [ ] **Zig startup**. [Design](../designs/hot-path.md). **Done:** parallel CPU query (11.4→8.6 ms warm obj, [native.md](../reports/native.md)), Linux startup memoization + parallel toolchain walk (3.9 ms obj / 8.9 ms graph, [startup.md](../reports/startup.md), [startup_test.go](../../internal/zig/startup_test.go)). **Next:** macOS key.
- [x] **Hot cache**. [Design](../designs/hot-path.md). Skip unchanged outputs ([restore.go](../../internal/store/restore.go), [restore_test.go](../../internal/store/restore_test.go)), clone files with Linux reflinks and [reuse bounded verification buffers](../../internal/store/verification_test.go). [Resource measurements against 0.10.0](../reports/outputs.md#verification-allocations-after-0100) include slower cold and restore samples. Broader performance targets remain under **Resource evidence**.
- [x] **SIMD**. ~42× faster AVX2 Zig source scanner with table fallback ([ADR 0004](../decisions/0004-simd-scanner.md), [scanner.md](../reports/scanner.md), [scan_test.go](../../internal/zig/scan_test.go)).
- [ ] **Coordinator overhead**. [Design](../designs/hot-path.md). **Done:** per-build [shared source table](../../internal/zig/shared.go) + [shared_test.go](../../internal/zig/shared_test.go). **Next:** count remaining processes and syscalls.
- [ ] **Resource evidence**. Paired baseline/plain/candidate runs across cold, warm, edit, and distributed builds measuring wall/CPU time, peak RSS, disk I/O, allocs, and wire bytes (sanitized with hardware, versions, sample counts, limits).

### 4. Make, CMake, Ninja, C and C++

- [x] **Make and shell placement**. [Four Sortie workers](../reports/cpp-workers.md#four-worker-make-and-shell-check) compiled 24 C and C++ sources with matching objects and dependencies before and after a header edit. Clean replay hit the client cache 24 times.

- [x] **Transparent delegation**. Reuse available ccache, sccache and distcc through `gust make`, `gust cmake`, `gust ninja` and direct compilers. Preserve explicit launchers, nested builds and cache settings. See [traditional verification](../cookbook/traditional.md#verify-the-integration) and [timings](../reports/delegation.md).
- [x] **Cosmopolitan caching**. [Design](../designs/cosmopolitan.md). Cache `cosmocc`, `cosmoc++` and `*-unknown-cosmo-{cc,c++}` directly and through `gust make`, `gust ninja` and `gust cmake` in Gust's verified local store, preserving `.aarch64` companions, dependency files and per-architecture header invalidation. See [Cosmopolitan research](../research/cosmopolitan.md) and [`make cosmocheck`](../../scripts/cosmocheck/main.go).
- [x] **distcc on Sortie**. Keep distccd on one-shot standard streams. Verify matching C and C++ compilers, actual remote execution, header edits and replay in [the distcc suite](../cookbook/distcc.md).
- [ ] **Direct C and C++ workers**. [Design](../designs/cpp-workers.md). Handle eligible compile-only commands with original sources, local headers, exact compiler and target, options and dependency outputs. [Preprocessed bytes alone can change code or diagnostics](../reports/cpp-preprocessing.md). Compare native and cross-target results, edited and missing headers, output paths, warnings, compiler errors and local retry. Keep unsupported invocations local. **Done:** GCC on Linux x86-64 for Make, Ninja and CMake, checked with an [offline fixture](../cookbook/development.md) and [gRPC, OpenCV and LLVM](../reports/cpp-workers.md), plus [Clang workers](#clang-workers). **Remaining:** C++ modules and precompiled header creation.
  - **CMake assembly.** The [native ASM rule](../designs/cpp-workers.md#cmake-assembly) dispatched preprocessed GCC assembly through Ninja and Unix Makefiles with [offline placement, replay and byte comparisons](../reports/cpp-workers.md#cmake-assembly). Existing trees, other dialects, custom rules and cross builds remain outside this route.
  - **GCC precompiled headers.** [Local PCH consumers](../designs/cpp-workers.md#precompiled-header-consumers) bypass cache lookup and recording. [Object, depfile and diagnostic checks](../reports/cpp-workers.md#gcc-precompiled-headers) cover edits and replay. Worker support for PCH creation and consumption remains open.
- [ ] **Arch Linux packages**. `gust makepkg` behaves like `makepkg` and sends eligible C and C++ compiles to workers. Compare package contents with plain builds. **Remaining:** Rust crates of a package, including `target-cpu=native`.
- [ ] **Linux kernel builds**. `gust make` and `gust make LLVM=1` distribute the C and assembly compile steps of a mainline kernel, in the source tree and with `O=`. Kbuild keeps control of generated headers, host tools, `objtool`, archives, links, module signing and dependency files. Handle its `-Wp,-MMD` options, response files and per-file flags. Keep steps that use GCC plugins or write other outputs local with a traced reason, and measure how much work Clang LTO moves into the local link. Compare every object, `vmlinux` and the modules with a plain build of the same configuration, with fixed `KBUILD_BUILD_*` values, for both GCC and LLVM. A no-op rebuild must compile nothing.
  - Verified Linux 6.19 in-tree GCC defconfig through `vmlinux` with a [cold local worker fixture](../reports/wire.md#kernel-build) and [four live Sortie workers](../reports/wire.md#live-kernel-placement). [GCC and LLVM comparisons](../reports/wire.md#kernel-and-module-comparison) cover both layouts, a module and no-op builds. Clang LTO measurement and full-size module configurations remain open.
- [ ] **Cross-compiling C and C++**. The [AArch64 GCC Make fixture](../cookbook/traditional.md#workers-for-c-and-c) verified placement on two and four workers, byte parity, cache replay and header invalidation. [AArch64 Linux `defconfig`](../reports/wire.md#aarch64-kernel-cross-build) matched plain GCC with remote compilation and relay fallback. The [saved-run tests](../../scripts/kernelwire/main_test.go) verify target selection and C inventory checks. [Clang workers](#clang-workers) cover AArch64 with `--target` and `--sysroot`. Clean kernel placement, other prefixed GCC drivers, Autotools `--host`, CMake toolchains, MinGW-w64 and bare-metal Arm remain open. Foreign outputs stay compile-only.
- [x] **Native linker comparison**. [ELF checks](../../scripts/linkcheck/link_test.go) and [rotated GCC and Clang measurements](../reports/linkers.md) cover LLD, mold and Wild, including two Wild incompatibilities.
- [ ] **Faster C and C++ linking**. [Design](../designs/linking.md). [Opt-in links](#native-c-and-c-linker-selection) preserve defaults, explicit choices and unsupported cross links. [Native output, symbol and library checks](../reports/linkers.md) passed, with the largest eligible G++ debug link 5.47× faster. [Rust link selection](#native-rust-linking-in-011) preserved behavior but added overhead to the measured program. Debugger qualification remains open.

#### Native C and C++ linker selection

- [x] **Limit concurrent native links under memory pressure**. [Host and cgroup policy](../designs/linking.md#memory-pressure-on-c-and-c-links) and [tests](../../internal/linker/memory_test.go) cover parent limits, separate driver processes, cancellation and native LLD execution. [Original commands at the argument limit](../../internal/linker/argmax_linux_test.go) retry without the marker. [Two simultaneous links](../reports/linkers.md#concurrent-native-links) used about 49% less sampled peak linker RSS and took 1.81–1.94× longer.

- [x] **Preserve archive order**. [GCC and Clang regression tests](../../internal/traditional/linker_test.go) and [eligibility checks](../../internal/linker/run_test.go) verify the [native guard](../reports/linkers.md#archive-order). Competing definitions, missing symbols and named archives in response files retain project behavior. Whole archives and a trailing archive still allow LLD.

[Doctor](../contracts/cli.md#installation-check) verifies opt-in linkers with [fresh probes](../../internal/linker/probe_test.go) and [per-driver diagnostics](../../internal/app/doctor_linker_test.go).

[`GUST_LINKER`](../cookbook/traditional.md#native-links) opts into local GCC and Clang links. [Driver tests](../../internal/traditional/linker_test.go) cover project choices, Make, Ninja and CMake forwarding. [Failure tests](../../internal/linker/run_test.go) cover retry, cancellation and library exclusions. [Real GCC and Clang objects and archives](../../internal/linker/archive_test.go) keep implicit LTO on the project linker. Compare [compile-only dispatch costs](../reports/delegation.md#compile-only-dispatch-with-native-linker-selection) separately from [ELF qualification and link measurements](../reports/linkers.md). Debug info checks with GDB and perf remain open.

### 5. More compilers
- [ ] **Stock Rebrew workers**. The [stock unshare adapter](../designs/rebrew.md#stock-61950-client-adapter) preserves the project and runner settings through `gust cmake` and `gust rebrew verify`. [Loopback evidence](../reports/rebrew.md#stock-unshare-loopback) covers two concurrent synthetic workers, edited headers and native retries. Verify real MSVC output and Sortie placement with compatible action executors before the six-target Guild comparison. The separate [OCI boundary](../reports/rebrew.md#stock-runtime-boundary) remains serialized for Wine.

- [ ] **Go builds**. [Package workers](../designs/go-builds.md) for 0.14.0 distribute Go 1.27 `compile` and `asm` with `-trimpath` on Linux amd64. The [fixture](../../scripts/gocheck/go_test.go) and [Sortie comparison](../reports/go-builds.md) verify archive and binary parity, exports, embeds, header changes, cache reuse, errors and worker loss. Go owns `GOCACHEPROG`, cgo and links. [Gust's own build](../reports/go-builds.md#building-gust-itself) matched plain Go across 22 packages on two offline workers. Measure live parallel builds and evaluate a Gust cache program separately.
- [ ] **C3 builds**. [0.14 design](../designs/c3.md) and [initial implementation](#c3-programs-and-objects).
- [x] **Fil-C builds**. [Design](../designs/filc.md). The [Linux x86-64 musl adapter](#fil-c-workers) covers 0.687. [Four live workers](../reports/filc.md) compiled 16 objects before and after a header edit. Replay restored all 16 on the client.
- [x] **Hare builds**. [Driver research](../research/hare.md) and [design](../designs/hare.md). [`gust hare build`](../cookbook/traditional.md#hare) matched upstream `parsechk` across [four workers](../reports/hare.md#public-project-on-four-sortie-workers). [Tests](../../internal/harecompile/action_test.go) and [six-module checks](../reports/hare.md) cover typedef invalidation, edits, replay and fallback. Forced distribution was slower than plain. Assembly and linking stay local.

#### 0.12.0 cross GCC and Kbuild checks

The [MIPS GCC and G++ comparison](../reports/wire.md#mips-cross-objects) passed with both shims. [AArch64 G++](../reports/wire.md#aarch64-kernel-cross-build) passed on an isolated worker. [Admission tests](../../internal/cppcompile/cross_test.go) reject mixed cross binutils. The [Linux 6.19 comparison](../reports/wire.md#kernel-and-module-comparison) verified x86-64 GCC and LLVM with and without `O=` and AArch64 GCC with `O=`. All five matched plain Make for every object, module and kernel and passed placement and no-op checks. Clean live AArch64 placement remains open.

#### Clang workers

- [x] **Clang Make placement**. [Four live workers](../reports/cpp-workers.md#clang-objects-and-dependency-files) matched 19 objects and 19 depfiles before and after edits and restored all 19 on replay. The [offline check](../cookbook/traditional.md#clang-workers) covers warnings, errors, missing headers, native CPU fallback and worker loss. [Driver tests](../../internal/cppcompile/clang_test.go) check AArch64 sysroot changes. Linux x86-64 only.

- [ ] **Build tool support**. Support or document non-applicability in [traditional.md](../cookbook/traditional.md) with public fixtures, plain comparisons, and traced local reasons:

  | Tools | Route |
  | --- | --- |
  | Zig, Cargo, Make, CMake, Ninja | In use for the languages listed in the [wrapper guide](../cookbook/traditional.md) |
  | Autotools, Meson, SCons | [Compiler selection and isolated SCons actions](../designs/build-tools.md) |
  | Go | A tool wrapper, see **Go builds** |
  | Bazel, Buck2 | [Native delegation](../cookbook/traditional.md#bazel-and-buck2) verified. To offer Gust workers, implement an authenticated Remote Execution API service with action isolation |
  | BitBake | [Standalone native dependency](../cookbook/traditional.md#bitbake) verified. OpenEmbedded layers and target SDKs remain open |
  | [Nix (`nix build`)](https://nix.dev/manual/nix/stable/command-ref/new-cli/nix3-build) | [Declared Zig compiler wrapper](../designs/nix.md). The [sandboxed source comparison](../reports/nix.md) passed with substitutions disabled, identical store identity for the same derivation, matching references and verified compiler reuse. [Launcher tests](../../internal/app/nix_test.go) preserve substituter settings |
  | [Gentoo Portage (`emerge`)](https://devmanual.gentoo.org/eclass-reference/make.conf/index.html) | Wrap eligible source compilation within the ebuild environment. Preserve Portage's sandbox, USE flags, compiler flags and merge phases. Compare packages from the same pinned repository and profile with binary package reuse disabled for the tested build |
  | Rebrew | [Design](../designs/rebrew.md). [Full Guild Wine verification](../reports/rebrew.md) matched 19,840 verdicts across all six targets on the earlier draft. [Upstream loopback checks](../reports/rebrew.md#upstream-action-loopback) matched both Verify bindings and all three CMake Release objects against native MSVC. Live Sortie and full Guild acceptance on the upstream transport remain open |
  | Swift Package Manager, Xcode | [Local delegation](../designs/swift.md) and mixed Swift/Clang parity. Xcode needs macOS verification |
  | Gradle, Maven, sbt | [Delegated to their own drivers](../cookbook/traditional.md#jvm-builds). [Twelve clean restores](../reports/jvm-builds.md) skipped Java compilation |
  | MSBuild | [Native compiler design](../designs/msbuild.md). The [mixed project](../../examples/msbuild), [offline checker](../../scripts/msbuildcheck/msbuild_test.go) and [SDK comparison](../reports/msbuild.md) cover GCC tasks. Managed compilers and MSVC on Windows workers remain open. |
  | Turborepo | [Native addon compiles](../cookbook/traditional.md#turborepo) use Gust's GCC path in strict tasks. [Route tests](../../internal/app/turbo_test.go) cover bypass and errors. [Measured](../reports/cpp-workers.md#turborepo-native-tasks) with a simulated worker, task hits, edited headers and an outage. JavaScript tasks remain with Turbo. |

#### C3 programs and objects

- [ ] **C3 through a symbolic link**. When `c3c` on `PATH` is a symbolic link, such as `~/.local/bin/c3c`, Gust skips its cache and workers. The trace says "requires the static C3 0.8.7 Linux release" even when the link leads to exactly that release. Done when a linked compiler gives the same `hit` as a regular file, and a test covers it. A changed link target must still be noticed.
- [ ] **C3 compiles with warnings**. A C3 compile that succeeds with a warning is never cached, and a worker's result with a warning is discarded. Every build therefore compiles it again on the client. The trace says "compiler failed or emitted diagnostics". Done when such a compile is a `hit` that prints the same warning, and compile errors are still never cached.
- [x] **Freestanding C3 0.8.7**. [Tests](../../internal/app/c3_test.go) cover executables, source libraries, distributed objects and fallback. [Four live workers](../reports/c3.md) matched the upstream nolibc object byte-for-byte. Client replay reached 1.47× on the project. The [clock and system-link inputs](../research/c3.md) still prevent general native project caching.

#### Build tool acceptance for 0.15

[Command delegation and wrapper selection](../../internal/traditional/frontend_test.go) cover [Autotools, Meson, SCons and BitBake](../designs/build-tools.md). The [offline comparison](../reports/cpp-workers.md#autotools-meson-and-scons) verifies the first three with GCC and G++, including worker placement, replay, edits, no-op builds, failures and byte parity. A [separate BitBake check](../../scripts/cppcheck/bitbake_test.go) verifies the declared native tool inside a task, filtered environment, worker placement, byte parity and replay.

#### Fil-C workers

- [x] **Fil-C toolchain isolation**. The [manifest and admission tests](../../internal/cppcompile/filc_test.go) check the executable digest, driver layout, ABI library changes, cache separation, unsupported targets and header edits. The [offline fixture](../cookbook/traditional.md#verify-fil-c) compares all four driver aliases, warnings, errors, replay, invalidation and worker loss.
- [x] **Fil-C public project**. [zlib 1.4](../reports/filc.md#zlib-14-on-an-offline-worker) compiled 19 objects on a local stand-in worker and passed both upstream suites. All 24 artifacts matched on replay. Independent plain builds varied, so the report separates symbol and behavior comparisons from byte parity.

#### JVM build caches

The [real-tool check](../cookbook/development.md#jvm-build-checks) verifies [delegation](../designs/jvm-builds.md), compiler execution, class and Maven JAR bytes, edits, diagnostics and exit status. [Measurements](../reports/jvm-builds.md) cover Java with the tools' [native caches](../research/jvm-builds.md). Larger JVM projects remain unmeasured.

#### Swift Package Manager and Xcode

- [x] **SwiftPM delegation**. [Linux comparison](../reports/swift.md) matched 18 Swift Build files and 13 native engine files with debug information disabled, including Clang artifacts, executable behavior and failed-header status. [Tests](../../internal/app/swift_test.go) verify tool overrides and local reasons. Xcode requires separate macOS evidence. SDK, serialized diagnostics and Swift workers remain open.

#### Portage package comparison for 0.15

[Command and setting tests](../../internal/app/portage_test.go) cover the [sandboxed compiler route](../designs/portage.md). The [pinned stage comparison](../reports/portage.md) verified GPKG images, native ccache hits, a USE edit and failure status with binary reuse disabled. Full-distribution, system merge and remote compiler behavior remain unverified.

### 6. Cargo and Rust

[Anneal release build](../reports/rust-rebuilds.md#anneal-release-build) matched plain Cargo byte for byte on cold and cached local builds and preserved Cargo subcommand output.

**Anneal remote execution.** [Verified on a dedicated Sortie session](../reports/rust-rebuilds.md#anneal-tests-and-lean-checks-on-sortie). All 531 library tests and the separately rerun pinned Lean proof check passed through Gust on the remote host.

- [x] **Compiler wrapper**. Auto `sccache` for `gust cargo`/`rustc` preserving explicit wrappers and incremental compilation on the client ([traditional.md](../cookbook/traditional.md)).
- [x] **Direct Rust workers**. [Design](../designs/rust-workers.md). Local-first overflow ([rust-routing.md](../reports/rust-routing.md)), [local cache across worker and job counts](../../internal/app/cargo_cache_test.go), kept Cargo sessions ([rust-rebuilds.md](../reports/rust-rebuilds.md)), saved portable `--rustc`, Debian/Ubuntu GCC links, [bundled sysroot upload](../../internal/worker/rust_test.go) and [verified mount reuse](../../internal/rustcompile/sysroot_test.go).
- [ ] **Procedural macros and Rust links**. Verified GNU driver, linker, startup files, libraries and macro loading in the [offline fixture](../cookbook/development.md). The [four-worker workspace](../reports/rust-rebuilds.md#cargo-workspace-on-four-sortie-workers) matched plain Cargo through library edits, a macro change, failure and simulated worker loss. [Private input tests](../reports/rust-rebuilds.md#private-macro-inputs) require local execution by default. Automatic verification of macro inputs remains open.
- [x] **Large Cargo workspaces**. [Eight simultaneous streams](../../internal/fleet/rust_connections_test.go), [independent scan and compile limits](../../internal/app/cargo_cache_test.go), [weighted LTO slots](../../internal/worker/rust_test.go), [shared uploads](../../internal/worker/slots_test.go) and [cold and warm telemetry](../reports/rust-rebuilds.md#one-and-eight-offline-workers) verified. [Concurrent ThinLTO memory](../reports/rust-rebuilds.md#concurrent-thinlto-memory) measured with two native binaries. Slot limits alone do not bound peak bytes per link.
- [x] **Parallel Rust transfers**. [Connection and fault tests](../../internal/fleet/rust_connections_test.go) cover up to four on-demand Sortie connections per worker with shared locks and cache. [One and eight offline workers](../reports/rust-rebuilds.md#one-and-eight-offline-workers) compared against plain Cargo and the previous worker protocol.
- [x] **Rust results in another folder**. Gust 0.10.3 never reused a Rust result in a second checkout, with or without `--remap-path-prefix`. A [shared key](../designs/rust-workers.md#results-in-another-folder) now covers libraries that the folder cannot reach. The [two-folder check](../../scripts/rustcheck/folders_test.go) compares every build with plain Cargo in its own folder, including crates that must compile again. Incremental crates, links, macro users and readers of `OUT_DIR` are not shared.
- [x] **Large files in Rust packages with macros**. For an opted-in package Gust 0.10.4 sent every file, and more than 8 GiB kept the crate local with an unclear reason. Workers now get [the contents of large files only if a macro opens one](../designs/rust-workers.md#package-files-that-macros-do-not-read), and a size limit names the largest folder. The [check](../../scripts/rustcheck/files_test.go) compares unread, listed and read files with plain Cargo on a simulated worker.

#### Native Rust linking in 0.11

[Native Rust linker selection](../designs/rust-linking.md) works for eligible Cargo and direct rustc programs on x86-64 GNU/Linux. [Checks and measurements](../reports/rust-links.md) verify LLD selection, mold retry, Wild bypass, custom drivers and cross-target diagnostics. [Bundled LLD through GCC](../reports/rust-links.md#bundled-lld-through-gcc) passed with Arch's self-contained paths and a separate native forwarding fixture. Upstream distribution qualification, larger workspaces and speed gains remain open.

## Release readiness

- [x] **[How Gust works](https://ywy50.github.io/gust/?tab=architecture)**. The [calculator diagram tests](../../scripts/cache-architecture.test.mjs) cover three routes before and after editing addition. [Offline browser checks](../cookbook/documentation.md#preview-the-interactive-build) passed on 2027-01-02 in headless Chromium 156 at 320, 375 and 1,280 px, including keyboard controls and reduced motion.

- [x] **Documentation coverage**. Complete handbook ([brief](../brief.md), [PRD](../prds/0001-gust.md), [INDEX](../INDEX.md), [config](../contracts/configuration.md), [trust](../architecture/trust.md), [glossary](../glossary.md), [troubleshooting](../cookbook/troubleshooting.md), [development](../cookbook/development.md), [SKILL](../../skills/gust/SKILL.md)) enforced by [docs_test.go](../docs_test.go).
- [ ] **Install and update**. [Design](../designs/install.md), [published release update check](../cookbook/update.md#verification-and-recovery). [User uninstall](../contracts/cli.md#uninstall) for Linux checks the running binary in the default directory. [Isolated verification](../reports/uninstall.md) covers previews, removal, replacement and refusal. The [walkthrough](../cookbook/verification.md#follow-the-readme-as-a-new-user) runs the README's install, version, update check and uninstall commands on Linux x86-64 for every pull request and release build. It also passed with the published v0.10.4 on 2027-01-03, started by hand. **Remaining:** the first automatic run after a release, due with the next tag. Install, build and removal on macOS and Linux ARM64. Positive running-file verification on macOS.
- [x] **Diagnostics**. Offline [`gust doctor`](../contracts/cli.md#installation-check) with JSON and fixes ([commands_test.go](../../internal/app/commands_test.go)).
- [x] **Cache care**. [`gust cache`](../contracts/cli.md#cache-maintenance) stats/verify/prune/clear ([maintain_test.go](../../internal/store/maintain_test.go)).
- [x] **Worker cache care**. [Inspect or prune one enrolled worker](../designs/worker-cache.md). [Isolated end-to-end tests](../../internal/app/cache_worker_test.go) cover saved routes, preview, eviction and client isolation. [Protocol tests](../../internal/worker/cache_test.go) check requests and failures. [Measurements](../reports/worker-cache.md) include a live read-only check. No automatic client cap or cleanup during a build.
- [x] **Shell completion**. Unified Bash/Zsh/Fish [completion](../contracts/cli.md#shell-completion) ([commands_test.go](../../internal/app/commands_test.go)).
- [ ] **Self-describing command line**. [Design](../designs/cli.md), [commands_test.go](../../internal/app/commands_test.go). The [agent skill](../../skills/gust/SKILL.md) has a tested limit of 700 words. The [CLI Spec 0.3 check](../research/cli-standards.md#cli-spec-03-check) lists eight known differences and fails when they change. **Remaining:** decide on those differences once version 0.3 is final.
- [ ] **Reproducible releases**. [Design](../designs/cli.md#implementation-steps): clean cross-directory byte-parity builds and release component list.
- [x] **Distributed compilation diagram**. [How it works](../../README.md#how-it-works) preserves the original cache diagram and follows two workers' object files back to the machine that links one executable. The [full sequence](../architecture/build.md#one-compilation-across-the-network) follows [worker selection](../../internal/fleet/schedule.go), [cache lookup and compilation](../../internal/worker/server.go), [transfers](../../internal/worker/wire.go), [restoration](../../internal/app/app.go) and [local recovery](../../internal/fleet/route.go). [Rendered both diagrams](../cookbook/documentation.md#preview-readme-diagrams) with Mermaid CLI 12.2.0 and headless Chrome 156.0.8078.47. Checked the distributed example at 328 and 830 px in light and dark themes.
- [x] **Zig project guide**. The [two-object example](../guides/zig.md#verify-the-build) matched plain Zig 0.17.1 and 0.16.0 on two live workers. The [placement check](../../examples/zig-objects/placement.jq) rejected traces with one worker, a cached result, a missing object or a missing local link. The [template](../templates/guide.md) defines stable sections for projects linking to each language.
- [x] **Project guides by language**. [Guide index](../guides/README.md) with examples and placement checks. [How to use Gust](https://ywy50.github.io/gust/?tab=languages) shows them on GitHub Pages, [built from the same files](../../scripts/cache-languages.test.mjs). Two offline workers matched plain binaries for [C and C++](../guides/c-cpp.md#verify-the-build), [Rust](../guides/rust.md#verify-the-build), [Go](../guides/go.md#verify-the-build), [Hare](../guides/hare.md#verify-the-build) and [C3](../guides/c3.md#verify-the-build). [Fil-C and Fil-C++](../reports/filc.md#one-program-on-two-workers) matched program output and verified two uncached compilations each.
- [ ] **Human and agent experience**. [README build flow](../../README.md#how-it-works), [handbook diagrams](../cookbook/documentation.md#write-the-page), [troubleshooting](../cookbook/troubleshooting.md), and [SKILL](../../skills/gust/SKILL.md) in place. The [walkthrough](../cookbook/verification.md#follow-the-readme-as-a-new-user) runs the README and skill commands verbatim in an empty home with simulated workers on Linux x86-64. Cargo, Make and other tool commands are only compared with `gust schema`. It passed with the published v0.10.4. **Remaining:** the same on macOS.
- [ ] **Release checks**. Clean tagged checkout testing native behavior, foreign binary inspection, checksums, provenance, staging, live checks, upload verification, and install/update; document hosted CI blockers.
  - [Coverage review](../designs/change-coverage.md) runs in PR checks and via [`make coverage`](../cookbook/verification.md#review-test-coverage). It reports untested Go blocks alongside the existing handbook tests.

### 6. Real projects and reproducible builds

- [ ] **Reproducible builds**. Follow the [reproducible-builds.org](https://reproducible-builds.org/) specifications. **Done:** `SOURCE_DATE_EPOCH` is part of each Zig action, [`make reprocheck`](../cookbook/reproducible-builds.md) compares outputs across directories, time zones and workers, and [worker library caches](../../internal/worker/server_test.go) avoid embedding absolute staging paths in archive member names.
- [ ] **Target projects**. Make the [ten flagship projects](target-projects.md#flagship-targets-10) work with a Gust prefix and enrolled workers, then verify the remaining targets. Use normal project builds, no source or build-file edits, and the project's own compiler. Record artifact parity, verified worker placement, invalidation and cold, warm and edited timings. Start with the Zig compiler bootstrap with LLVM, then cover the other build graphs in dependency order. None is verified end to end yet.
- [ ] **Linux From Scratch**. Run the [unmodified build](target-projects.md#prerequisite-unmodified-linux-from-scratch) through Gust and pass its own checks.
- [ ] **BLFS workstation**. Build and boot the [Beyond Linux From Scratch workstation](target-projects.md#final-challenge-a-bootable-blfs-workstation), verify its desktop and applications headlessly, and rebuild a package with the installed toolchain.

## Rules for every task

- Start with [the brief](../brief.md) and [AGENTS.md](../../AGENTS.md); apply [reusable tooling](../../AGENTS.md#reusable-tools-first) and [deterministic automation](../../AGENTS.md#deterministic-automation-is-the-default) everywhere (timings are evidence, never correctness gates).
- Run [headlessly](../cookbook/headless.md) (no desktop windows/Wine; foreign binaries compile-only; headless Gamescope only if essential).
- Use only allocated `gust-*` sessions serially within limits; keep durable results locally; never send credentials, private data, wholesale checkouts, or launcher env.
- Update owning docs, [docs/INDEX.md](../INDEX.md), [CHANGELOG.md](../../CHANGELOG.md), and this plan with every change; assert traces and artifacts; commit/push frequently and cut verified releases ([RELEASES.md](../../RELEASES.md)).
