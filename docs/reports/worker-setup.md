---
kind: report
topic: connection latency and worker bootstrap costs after Gust 0.10.1
audience: contributors, operators
date: 2027-01-01
---

# Four workers shared one copy of the client binary

Four concurrent requests to save a missing patch base allocated **38,481 bytes**, down **99.86%** from 27,673,992. One request also used 99.48% fewer bytes but took 0.69 ms longer. These are allocations in one setup step. The 10,000× speed and 99% resource targets remain open for whole builds.

Separately, [queuing greetings while streams open](../designs/hot-path.md#cold-worker-setup) saved **273 ms** in the median pair of live four-worker connection checks. Both acknowledgments and toolchain verification still precede a job. The relay and compiler protocols are unchanged.

## Numeric worker enrollment

On 2027-01-01 the [offline benchmark](../../internal/fleet/range_test.go) constructed a fresh pool, validated enrollment, authorized the worker at index 99,999 and closed the pool. Three samples of eight iterations per case on Linux x86-64, Ryzen 9 7950X, Go 1.27.5, two Go processors and a 3 GiB headless limit. Input lists were prepared before timing. No compiler, VM or connection ran.

| Selection | Median time (range) | Median allocated bytes | Median allocations |
| --- | ---: | ---: | ---: |
| 100,000 explicit names | 23.13 ms (22.69–23.74) | 5,102,054 | 270 |
| 100,000 names in one interval | 2.14 µs (1.83–2.95) | 1,183 | 13 |
| One billion names in one interval | 1.99 µs (1.48–2.08) | 1,183 | 13 |

At 100,000 names the compact selection was about 10,830× faster and allocated 99.98% fewer bytes. The whole-build targets remain open. Fresh work still runs the compiler. Hits still check inputs and restore verified outputs.

Race tests for the app and fleet packages passed with Zig 0.17.1, including direct and relayed stand-ins. Against `d266d59` the first profile exercised 108 of 112 changed statements. Adding invalid enrollment and exact cache-member checks raised this to 110 of 112. The offline environment lacked C3. A second run at `08d8b77` with the [checksum-verified C3 0.8.7 compiler](../../scripts/c3check.sh) on `PATH` covered both C3 loader statements and the shared setup failure cases below. All 135 changed statements relative to `913a81b` ran.

Reproduce with the static C3 distribution and Zig on the command search path.

```sh
mkdir -p .scratch
GUST_TEST_ZIG=zig scripts/headless.sh go test -count=1 -timeout 5m -race -covermode=atomic -coverprofile=.scratch/ranges.out ./internal/app ./internal/fleet
scripts/headless.sh go run ./scripts/changecheck --base 913a81b --require-full .scratch/ranges.out
```

The offline `make fleetcheck` on Zig 0.17.1 initially opened a second session. The fixture's nested socket path exceeded the [keeper's 100-byte limit](../../internal/fleet/keep.go). Repeating with a shorter private `TMPDIR` passed native, cross-target, session reuse, C object, cache and recovery checks. The suite used four explicit stand-ins. The [range tests](../../internal/fleet/range_test.go) separately verified the same direct and gateway transports with numbered names.

Repeat the measurements independently of the [CLI preservation tests](../../internal/app/worker_ranges_test.go).

```sh
GOMAXPROCS=2 scripts/headless.sh go test ./internal/fleet -run '^$' -bench '^BenchmarkRangeSelection$' -benchtime=8x -count=3
```

### Automatic routing after failed setup

On 2027-01-01 the [offline regression](../../internal/fleet/bootstrap_failure_test.go) held the only local slot while two jobs queued in sequence against 64 numbered workers. At `510cc77`, the first job exhausted the [entire selection](../research/zig-and-scheduling.md#failures-shared-by-an-entire-pool) on a shared binary, login or provider failure. At `c510aef`, each case reserved **one worker** and reported one failure in total. Invalid enrollment, missing SSH and unavailable temporary storage had the same bounded behavior. Both jobs obtained a local slot in order. Already reserved opens can still finish.

A separate case removed the fixture provider after one successful connection. That stream still served the next request. The [individual outage case](../../internal/fleet/scale_test.go) continued to a healthy third worker. Eight focused race repetitions, the full fleet package race suite, vet and the four-stand-in Zig 0.17.1 fleet check passed. The strict profile exercised all 23 changed statements since `510cc77`.

Repeat the shared and worker-specific failure checks without live infrastructure.

```sh
GOMAXPROCS=2 scripts/headless.sh go test -race ./internal/fleet -run '^Test(AutomaticSharedSetupFailure|AutomaticSetupFailureKeepsConnectedWorker|WaitingJobTriesAnotherMachine|GatewayDeadlineSurvivesQueueTurnover|BurstStartsGatewayImmediately|WithoutARelayWorkersConnectDirectly)$' -count=8 -timeout=90s
```

## Cancellation during a greeting

The [fleet failure](https://github.com/ywy50/gust/actions/runs/53142980186) on 2027-01-01 reached pool shutdown with a client and no transport. A [deterministic test](../../internal/fleet/bootstrap_test.go) cancels the context while writing the greeting and makes a complete peer reply available immediately. Before the fix this returned both a client and a cancellation error. The calling dial closed the transport on error, leaving the machine with a client that could neither be reused nor closed safely.

Exercise both a fresh and a reused worker with a buffered response. The test requires the original cancellation error, a full greeting write and no returned client.

```sh
scripts/headless.sh go test -race -count=100 ./internal/fleet -run '^TestCancelledGreetingDiscardsBufferedClient$'
```

## Worker command preparation

The [pool](../../internal/fleet/pool.go) copies worker names once and shares one complete validation across opens. Each later [destination check](../../internal/fleet/provider.go) compares the selected name at its enrollment index. Standalone commands still check the entire list. Both paths now preallocate the duplicate-name table.

[BenchmarkWorkerCommand](../../internal/fleet/scale_test.go) prepares the Sortie argument vector for the first name in an explicit list. Standalone validates every time, as the [previous worker path](../research/zig-and-scheduling.md#worker-reservations-and-enrollment) did. First includes pool construction, the private copy, validation and cancellation. Repeat reuses the validated pool. All three exclude list generation, file parsing, compiler work, process startup and network traffic.

Medians of five samples per case on a shared Ryzen 9 7950X, Linux x86-64, Go 1.27.5, three Go processors, 4 GiB headless scope. Each cell gives elapsed time and heap bytes allocated per command. At one million names, each full validation ran once per sample.

| Enrolled names | Standalone | First in pool | Repeat in pool |
| ---: | ---: | ---: | ---: |
| 4 | 346 ns / 80 B | 1.45 µs / 1,200 B | 80 ns / 80 B |
| 100,000 | 32.09 ms / 3,495,383 B | 32.72 ms / 5,102,186 B | 70 ns / 80 B |
| 1,000,000 | 411.94 ms / 55,921,480 B | 356.44 ms / 71,930,072 B | 57 ns / 80 B |

With four names, repeated preparation was 4.3× faster with the same allocation. At 100,000 and one million names, the repeat step alone exceeded 10,000× and cut allocation by over 99%. Startup still scales with enrollment. At one million names the private copy adds about 16 MB per pool, and first-command timings overlap. These measurements establish no whole-build speedup or savings on the wire.

To reproduce, run the [worker setup benchmarks](../cookbook/fleet.md#measure-worker-setup).

### Scheduler cost with the private list

[BenchmarkScheduler](../../internal/fleet/scale_test.go) includes pool creation and dispatch of 20,000 jobs, all finishing immediately. It excludes command preparation, so only the copy costs apply. On the same shared host with three available CPUs, three alternating pairs of two iterations compared `0a1055b` with `999de5c`. Times are medians and ranges in µs per job. Heap totals are median MB allocated per 20,000 jobs.

| Names | Previous µs | With copy µs | Previous MB | With copy MB |
| ---: | ---: | ---: | ---: | ---: |
| 4 | 12.64 (11.70–14.32) | 12.43 (10.27–13.22) | 11.93 | 11.33 |
| 100,000 | 35.49 (29.03–44.13) | 29.28 (25.78–41.25) | 152.66 | 154.53 |
| 1,000,000 | 23.84 (21.12–47.99) | 32.88 (29.08–33.64) | 152.46 | 168.73 |

The million-name median rose 38%. All timing ranges overlap under concurrent load. The additional allocation follows the explicit list size. Repeat in each checkout with the same Go version and available CPUs.

```sh
GOMAXPROCS=3 scripts/headless.sh go test ./internal/fleet -run '^$' -bench '^BenchmarkScheduler$/^machines=(4|100000|1000000)$' -benchmem -benchtime=2x -count=1
```

### Offline checks

On 2027-01-01 the [four-worker fixture](../cookbook/fleet.md#read-the-result) passed with Zig 0.17.1 and the embedded shim. Both the native graph and the C object graph placed four initial actions on four simulated workers with zero retries, restored all four locally and sent only the edited action back. The fixture also checked session reuse, four test programs, AArch64 ELF headers, concurrent edits, compiler errors and a single local retry on outage. The custom provider passed the same fixture on the baseline. No live workers participated.

The [cancellation test](../../internal/fleet/route_test.go) reproduced a busy slot in all five runs before `1072cd4`. One hundred race-enabled repetitions passed afterward. [Enrollment tests](../../internal/fleet/provider_test.go) also ran with the race detector. The [coverage checker](../../scripts/changecheck/main.go) measured 41 of 41 statements in changed blocks against `0a1055b`, with 85.7% statement coverage in `internal/fleet`.

Two local setup choices interfered with verification. Disabling Go's checksum database prevented the Makefile's toolchain selection. `GOTOOLCHAIN=local` selected the installed Go 1.27.5. Overriding `ZIG_LOCAL_CACHE_DIR` moved [TestCCompileNormalizesReport](../../internal/zig/cobject_test.go) away from its fixture's project cache. The test passed with the default local cache.

## Setup costs

Linux x86-64, Ryzen 9 7950X, Go 1.27.5, Zig 0.17.1, headless 5 GiB scopes and `GOMAXPROCS=4` for the benchmarks. Medians of five samples per revision. Ranges show wall time across those samples. The [benchmarks](../cookbook/fleet.md#measure-worker-setup) run without SSH or compiler processes.

| Operation | Median time (range) | Allocated bytes | Allocations |
| --- | ---: | ---: | ---: |
| One copy, previous | 5.13 ms (5.05–5.32) | 6,919,114 | 42 |
| One copy, shared writer | 5.81 ms (5.32–6.12) | 35,835 | 42 |
| Four requests, previous | 7.40 ms (7.30–7.45) | 27,673,992 | 171 |
| Four requests, shared writer | 6.32 ms (4.80–7.10) | 38,481 | 62 |
| Session + slot, previous | 129.4 µs (123–144) | 1,212,857 | 283 |
| Session + slot, pipelined | 129.9 µs (118–169) | 815,527 | 268 |

The copy test used the same packaged 6,910,112-byte Gust 0.10.1 executable, an empty destination on tmpfs and 12 iterations per sample. The [writer](../../internal/fleet/transport.go) checks length and SHA-256 before publishing. The benchmark verifies the resulting file outside the timer. Four simultaneous misses model direct connections. A gateway normally saves the binary before its worker sessions open.

The session benchmark opened 500 fresh worker connections per sample through an existing in-memory gateway. Both revisions transferred 2,161 bytes per operation across the gateway in both directions combined, including setup and stream closure. Allocation fell 32.8% across both peers. The latency ranges overlap. A separate earlier run after the greeting change alone measured 117.1 µs (111–226).

## Four live Sortie workers

With Zig 0.17.1, six alternating pairs of `workers check` compared the release with the greeting change alone (`653bab0`). Each run opened fresh connections through one SSH gateway, retaining compiler and binary caches after an untimed check of each executable. All four workers had to return the same compiler fingerprint. The candidate won all six pairs. Median wall time fell from 4.719 s (4.664–4.771) to 4.446 s (4.358–4.483), a 1.06× speedup. The median paired saving was 272.512 ms.

These figures exclude initial deployment. The first four-object run with the new greeting binary took 13.078 s despite four worker action hits. The release was already installed, so that sample has no matched deployment baseline. Multiple workers can still require separate binary uploads through the gateway.

## Four AArch64 objects

The [object fixture](../cookbook/fleet.md#verify-c-objects-in-zig-builds) compared plain Zig, packaged 0.10.1 (`16b84be`) and the packaged candidate (`978e03f`) with four jobs, forced remote placement for Gust and keepalive disabled. Each pair alternated which Gust ran first. Plain Zig ran before each Gust phase. The checker removed project outputs and the local Zig cache each time, retaining Zig's global cache. Each Gust run started with a fresh client store. Its clean restore and header edit retained that store.

The first phase used four distinct workers, the clean restore hit four client entries, and the edit hit three and dispatched one job. Each object matched plain Zig byte for byte. No unexpected retry or local compilation passed the trace checks. No foreign object ran.

### Empty simulated workers

Each Zig 0.17.1 cell is a median from three pairs, six samples for plain Zig. Wall times include the runner. Client CPU includes simulator subprocesses. RSS is the largest process, and block I/O is kernel-reported. Wire totals include accepted action traffic both ways, excluding bootstrap and greetings. The workers started without binaries, tool fingerprints, sources or action results. All first and edited actions compiled. The simulator used the installed compiler.

| Phase | Route | Wall ms (range) | CPU ms | RSS KiB | I/O KiB | Wire B |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| Fresh | Plain | 483 (469–510) | 1,142.5 | 205,238 | 0 | 0 |
| Fresh | 0.10.1 | 1,620 (1,611–1,631) | 5,207 | 205,496 | 0 | 8,478 |
| Fresh | Candidate | 1,632 (1,579–1,638) | 5,149 | 202,876 | 0 | 8,519 |
| Restore | Plain | 482.5 (464–513) | 1,150.5 | 206,288 | 0 | 0 |
| Restore | 0.10.1 | 67 (67–69) | 180 | 30,084 | 0 | 0 |
| Restore | Candidate | 68 (66–69) | 171 | 31,460 | 0 | 0 |
| Edit | Plain | 487 (470–510) | 1,153 | 206,866 | 0 | 0 |
| Edit | 0.10.1 | 134 (129–137) | 325 | 66,844 | 0 | 995 |
| Edit | Candidate | 137 (133–144) | 341 | 67,036 | 0 | 1,147 |

Without network latency, the candidate's fresh median was 0.7% slower. Its restore and edit were 1 and 3 ms slower. The edit sometimes reached a worker that already held the source, explaining 17 versus 98 input bytes. One Zig 0.16.0 pair took 1,893 → 1,954 ms fresh, 864 → 868 ms restored and 953 → 930 ms edited.

### Populated live workers

Three Zig 0.17.1 pairs used four enrolled workers with existing compiler, binary, source and action caches. Each version had 11 worker hits in 12 initial actions and three hits in three edits. CPU and RSS exclude the live VMs. Median block I/O was zero in every row, with individual readings up to 3,612 KiB.

| Phase | Route | Wall ms (range) | CPU ms | RSS KiB | Wire B |
| --- | --- | ---: | ---: | ---: | ---: |
| Fresh | Plain | 505.5 (497–550) | 1,206 | 201,932 | 0 |
| Fresh | 0.10.1 | 6,262 (6,159–6,516) | 1,635 | 203,816 | 7,576 |
| Fresh | Candidate | 5,837 (5,816–5,961) | 1,626 | 208,652 | 7,576 |
| Restore | Plain | 529 (499–584) | 1,252 | 202,892 | 0 |
| Restore | 0.10.1 | 79 (75–86) | 135 | 27,356 | 0 |
| Restore | Candidate | 71 (68–73) | 124 | 27,444 | 0 |
| Edit | Plain | 532.5 (483–613) | 1,230.5 | 205,034 | 0 |
| Edit | 0.10.1 | 5,138 (5,135–5,244) | 148 | 29,268 | 868 |
| Edit | Candidate | 4,899 (4,868–4,930) | 142 | 29,312 | 868 |

Fresh builds were 1.07× faster than 0.10.1 but still took 11.5× as long as plain Zig for these tiny objects. Client peak RSS rose 2.4%. Each fresh and edited pair favored the candidate. A clean restore made no worker connections, so its observed variation cannot establish a handshake speedup. Both series ran on a shared client during other checks. No timing threshold determined correctness.

One Zig 0.16.0 live pair took 7,295 → 6,261 ms fresh, 847 → 895 ms restored and 5,998 → 5,739 ms edited. The release got zero initial worker hits and the candidate got two, so this verifies compatibility without isolating a speedup.

The full [fleet suite](../cookbook/fleet.md#read-the-result) passed offline on both versions and live on 0.17.1. The live run covered all four workers for native programs, tests and cross-targets. Its simulated outage retried locally once, and its invalid source returned Zig's error. Repeated requests on a retained session took 2.349 and 2.279 s, versus 5.987 s to connect and 5.406 s to reopen.

A new compilation still runs the real compiler. Gust can distribute independent jobs or avoid repeated compilation. A cache hit still checks inputs and restores verified outputs.

## Reproduce

Use the [fleet guide](../cookbook/fleet.md#measure-worker-setup) with `2b21f2f` for the previous session benchmark and `93bdbdb` for the previous cache benchmark. Both use the 0.10.1 implementation of the measured operation. Compare with `978e03f` using the same inputs. Keep the released executable in a separate directory.

```sh
baseline=$(mktemp -d)
BINDIR="$baseline" scripts/headless.sh scripts/release-install.sh v0.10.1
GUST_BUILD_SHIM=on make build
```

For the [paired connection check](../cookbook/verification.md#compare-worker-startup), set `GUST_CONFIG` to the absolute path of a private configuration containing only the four trusted, already enrolled workers.

```sh
scripts/headless.sh uv run --offline --no-project scripts/compare-builds.py "$baseline/gust" bin/gust --samples 6 --live-workers "$GUST_CONFIG"
```

Run the three graph pairs offline. Append `--live` to the checker invocation for the four enrolled sessions. Set `GUST_ZIG=zig16` for Zig 0.16.0.

```sh
for gust in "$baseline/gust" bin/gust bin/gust "$baseline/gust" "$baseline/gust" bin/gust; do
    scripts/headless.sh go run ./scripts/fleetcheck --c-objects --gust "$gust" || exit 1
done
```
