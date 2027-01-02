---
kind: report
topic: repeated Cargo builds
audience: users, contributors
date: 2026-12-31
---

# Cargo builds in a row

## Anneal release build

On 2027-01-02, [Anneal `67c96c4`](https://github.com/google/anneal/tree/67c96c46aa870c93d8bb0d4df4c82c163db879af) built `cargo-anneal` and `anneal-audit` with Rust 1.101.0 on Linux x86-64. Gust `ec5dd1e` produced binaries byte-identical to plain Cargo on both a cold build and a rebuild with an empty Cargo target directory and a retained Gust cache. The second trace recorded 121 Rust cache hits and 38 local actions. Gust kept procedural macro consumers and final links local. Both executables' help output and `cargo anneal skill list` matched. Workers were disabled.

The release-profile library suites passed 529 of 531 tests through Gust and 530 of 531 through plain Cargo. The prune lease test failed in both full runs. The concurrent-version prune test failed only in the Gust full run. All 27 setup tests passed when rerun separately through each entry point.

From the pinned Anneal checkout, run the [upstream release build](https://github.com/google/anneal/blob/67c96c46aa870c93d8bb0d4df4c82c163db879af/.github/workflows/anneal-perf.yml) headlessly in the background with separate target directories, then compare the executables. Use a client without sccache to exercise Gust's own local Rust cache.

```sh
check=$(mktemp -d)
CARGO_TARGET_DIR="$check/plain" cargo build --locked --release -j4 -p cargo-anneal -p anneal-audit
export CARGO_TARGET_DIR="$check/wrapped" GUST_CACHE_DIR="$check/cache" GUST_WORKERS=off
gust --trace=json cargo build --locked --offline --release -j4 -p cargo-anneal -p anneal-audit 2> "$check/cold.trace"
mv "$CARGO_TARGET_DIR" "$check/cold"
gust --trace=json cargo build --locked --offline --release -j4 -p cargo-anneal -p anneal-audit 2> "$check/warm.trace"
for tool in cargo-anneal anneal-audit; do
    cmp "$check/plain/release/$tool" "$check/cold/release/$tool"
    cmp "$check/plain/release/$tool" "$check/wrapped/release/$tool"
done
jq -Res 'split("\n") | any(.[] | fromjson?; .command == "rustc" and .event == "hit")' "$check/warm.trace"
```

## Anneal tests and Lean checks on Sortie

On 2027-01-02, a dedicated Linux x86-64 Sortie session checked out public Anneal `67c96c4` and ran the library tests through Gust 0.10.1 with Rust 1.101.0 and Lean 4.35.0. All 34 `anneal-audit` and 497 `cargo-anneal` tests passed with four test threads. Both setup tests that had failed in the earlier local comparisons passed. A separate run passed the pinned Lean proof check, with one test executed and no skip reported.

Sortie ran the entire Cargo command on the remote machine through Gust, with Gust's compiler worker pool disabled. The client submitted the command and collected its output and exit status.

On the allocated worker, install the pinned tools, enter the pinned checkout, and set `ANNEAL_LEAN` to the actual Lean executable. Run the library suite after fetching the locked Cargo dependencies. The focused proof check compares the pinned Lean and `leanexport` paths. Its output must report one passed test and contain no `SKIP` line.

```sh
cargo fetch --locked
GUST_WORKERS=off gust cargo test --locked --offline --release \
  -p cargo-anneal -p anneal-audit --lib -- --test-threads=4
GUST_WORKERS=off gust cargo test --locked --offline --release -p cargo-anneal --lib \
  target::tests::pinned_dual_engine_matches_leanexport_dfs_order -- --exact --nocapture
```

## Private macro inputs

On 2027-01-01 a Rust procedural macro using an inherited value [changed program output](../research/rust.md#unreported-procedural-macro-inputs) under forced distribution. The worker compiled its default value of 1 instead of the client's 2. A clean replay also returned 1. The worker had no access to the private value.

At `636d226` the [Cargo fixture](../../scripts/rustcheck/workspace_test.go) checked the fix with three independent libraries, a macro crate and a consumer on Linux x86-64. The isolated worker compiled the pure macro workload and all five actions hit on clean replay. Removing permission produced four hits and one local consumer even with a cached result present. Replacing the macro with one reading a private environment variable then produced three hits, one remote macro producer and one local consumer. Changing only that variable produced four hits and one local consumer. Both binaries printed the plain Cargo values, 2 and 3 respectively. All artifacts matched, including the mixed local LLD link, edits, compiler failure and simulated outage.

Use an installed GNU Rust toolchain with LLD and Bubblewrap for this comparison.

```sh
make rustcheck RUSTCHECK_FLAGS="-rust-size=3 -rust-local-link"
```

Earlier measurements below include remote macro consumers. That placement now requires [explicit permission](../cookbook/traditional.md#procedural-macro-inputs). These checks do not establish that arbitrary macro code has declared every input.

**Cleanly rebuilding 32 crates took 0.8 s vs [32 s plain Cargo](rust-routing.md)** once Gust began caching locally compiled libraries and reusing open sessions across Cargo builds:

| `gust cargo build --release -j 32` | Wall | Hits | Remote | Local | Max connect |
| --- | ---: | ---: | ---: | ---: | ---: |
| First build | 25.5 s | 0 | 19 | 14 | 7.0 s |
| New sources, open sessions | 23.4 s | 0 | 28 | 5 | 0.9 s |
| Same sources, deleted `target/` | **0.8 s** | 32 | 0 | 1 | None |

Only the final binary linked locally on build 3; open sessions shifted 28 vs 19 crates to workers.

## Setup & limits

Same setup as [rust-routing.md](rust-routing.md) (32 independent crates + 1 binary, 4-CPU client, four 4-CPU Sortie VMs with pre-cached `rustc`, single run each). Local library caching skips proc-macro consumers and incremental builds ([rust-workers.md](../designs/rust-workers.md#results-from-the-client)). The [current local route](../cookbook/traditional.md#cargo-and-rustc) can work without sccache or worker enrollment.

## Cargo workspace on four Sortie workers

On 2027-01-01 all 18 actions matched plain Cargo on the [generated workspace](../cookbook/verification.md#cargo-workspace). This small graph was **103× slower** with forced remote placement than plain Cargo. The clean replay avoided every compiler job and still took **3.15× as long** as that phase's plain build. These measurements test placement and correctness. They support keeping local slots first.

| Clean release phase | Plain ms | Gust ms | Hits | Remote | Local | Active workers |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| New client cache | 283 | 29,276 | 0 | 18 | 0 | 4 |
| Replay | 403 | 1,271 | 18 | 0 | 0 | 0 |
| Edit all 16 leaves | 286 | 20,671 | 1 | 17 | 0 | 4 |
| Edit procedural macro | 564 | 10,875 | 16 | 2 | 0 | 1 |
| Broken leaf | 137 | 926 | 6 | 0 | 1 | 0 |
| Repair during simulated outage | 494 | 1,383 | 16 | 0 | 2 | 0 |

Every successful build matched file names, SHA-256 and executable bits for library archives, metadata, dependency files, macro shared objects and the final program. The program printed the expected value each time. The broken leaf produced the same rendered compiler diagnostic and Cargo status 101. Cargo can cancel siblings in different orders. The outage used a failing offline provider.

| Phase | Client CPU ms plain / Gust | Peak KiB plain / Gust | Setup sent bytes raw / wire | Action wire bytes sent / received |
| --- | ---: | ---: | ---: | ---: |
| New client cache | 624 / 2,506 | 186,128 / 87,876 | 0 / 19,292 | 19,943,457 / 245,392 |
| Replay | 596 / 1,411 | 160,936 / 86,804 | 0 / 0 | 0 / 0 |
| Leaf edits | 603 / 2,043 | 185,592 / 87,868 | 0 / 19,292 | 17,675,361 / 47,234 |
| Macro edit | 820 / 1,611 | 155,064 / 80,928 | 5,254,735 / 2,463,594 | 9,088 / 837 |
| Broken leaf | 174 / 856 | 107,488 / 84,132 | 0 / 0 | 0 / 0 |
| Outage | 730 / 1,578 | 153,560 / 136,652 | 0 / 0 | 0 / 0 |

One sample per phase, Linux x86-64 Ryzen 9 7950X client, Rust and Cargo 1.100.1, Gust with [per-stream standard libraries](../architecture/build.md#direct-rust-actions), `-j 4`, two local slots and two scan slots, one stream per machine. No sessions retained. The workers already held the runtime and the first selected sysroot files. The macro edit needed additional standard files. Worker CPU and memory, connection bootstrap and inbound setup traffic are outside these counters. Peak RSS is the largest single client process. The first run spent 31,148 ms connecting across four overlapping streams and only 814 ms compiling remotely.

The 10,000× speed and 99% resource goals remain unmet. A fresh compilation still runs rustc. A cache hit still discovers inputs, verifies them and restores outputs.

## One and eight offline workers

On the same client, [the same 18-crate graph](../cookbook/verification.md#cargo-workspace) used isolated worker homes and one stream per worker. Both versions compiled 18 actions remotely, restored all 18 on replay and compiled 17 remotely after editing the leaves. All phases passed artifact, trace, diagnostic and behavior checks. The local simulation includes worker CPU, disk and memory activity. The eight workers shared one host. This measures concurrency and duplicate setup cost, without eight machines' additional CPU capacity.

One sample each on 2027-01-01, first the code at `891f1cb`, then `91bb74c`. Four Cargo jobs for one worker, eight jobs for eight workers. Two scans and two client compilers allowed. Each version started with empty client and worker stores. Plain Cargo ran before each Gust phase. Keep the default 16 leaves and pass `-rust-baseline` to `make rustcheck` for the paired comparison.

| Workers | Phase | Plain ms¹ | Gust ms before → after | CPU ms before → after | Peak KiB before → after |
| ---: | --- | ---: | ---: | ---: | ---: |
| 1 | Cold | 283 | 9,244 → 6,245 | 10,584 → 8,542 | 83,232 → 83,872 |
| 1 | Replay | 205 | 839 → 841 | 1,147 → 1,076 | 82,964 → 80,488 |
| 1 | Leaf edits | 217 | 3,434 → 1,420 | 3,552 → 1,633 | 84,000 → 83,788 |
| 1 | Macro edit | 241 | 1,311 → 1,240 | 1,489 → 1,424 | 80,248 → 79,976 |
| 8 | Cold | 259 | 15,091 → 14,289 | 57,460 → 54,878 | 83,272 → 84,268 |
| 8 | Replay | 261 | 796 → 990 | 1,070 → 1,379 | 80,096 → 83,428 |
| 8 | Leaf edits | 251 | 2,159 → 2,214 | 5,175 → 4,104 | 83,520 → 83,840 |
| 8 | Macro edit | 287 | 1,454 → 2,877 | 1,539 → 2,904 | 83,972 → 81,480 |

¹ Plain sample immediately preceding the candidate.

On one worker the new setup was **1.48× faster cold** and **2.42× faster on leaf edits**. Summed staging fell from 1,391 to 173 ms on edits. Client and worker CPU together fell 54%. On eight workers cold speed improved 1.06×, but leaf edits took 2.5% longer and the macro edit nearly doubled. Macro placement can move a link to a worker missing some compiler inputs. These are observations from one run in each configuration.

| Cold workers | Setup wire bytes sent before → after | Action wire bytes sent before → after | Action bytes received before → after |
| ---: | ---: | ---: | ---: |
| 1 | 114,323,102 → 150,684,735 | 57,243,278 → 20,881,454 | 237,501 → 236,270 |
| 8 | 914,584,816 → 1,205,477,880 | 311,769,820 → 20,876,899 | 261,956 → 259,539 |

Moving the selected sysroot into setup shifted traffic between counters. Total measured cold bytes changed by less than 0.01% in both cases. Caches retained their prior contents on edits. As on the live fleet, sessions closed between builds. The speed and resource targets remain open.

## Concurrent ThinLTO memory

The [two-link check](../cookbook/verification.md#two-thinlto-links) observed both ThinLTO compilers active at once with plain Cargo. The single offline worker accepted two streams and ran one heavy link at a time. [Weighted slots](../../internal/worker/rust_test.go) reserve two compiler slots where available. The shared heavy-link lock holds until the link finishes. A single link can still use substantial memory.

| Route | Maximum simultaneous links observed | Peak sampled PSS (KiB) | Samples during links | Build wall ms | Launcher-reported CPU ms |
| --- | ---: | ---: | ---: | ---: | ---: |
| Plain Cargo | 2 | 486,101 | 86 | 5,024 | 9,173 |
| One offline worker | 1 | 450,420 | 134 | 18,596 | 10,223 |

One clean release build per route on 2027-01-01, Linux x86-64 Ryzen 9 7950X, Cargo and rustc 1.100.1, two Cargo jobs and one codegen unit per crate. Each program used 2,048 generated functions from the same 16 Rust library crates. The worker build started with empty client and worker stores and compiled all 18 actions remotely in the simulator. Archive, metadata, dependency and program bytes matched plain Cargo. Both binaries returned their expected checksums.

The [sampler](../../scripts/rustcheck/link_memory_test.go) sums proportional set size across linking rustc processes and their descendants every 50 ms. It excludes the coordinator, setup and library builds. [Process enumeration](../research/rust.md#concurrent-link-memory) can miss short peaks. Peak sampled link memory was 7.3% lower in this run. The full worker build took 3.70× as long, including cold setup on the same machine. Neither the 99% resource reduction nor the 10,000× speed target was reached.
