---
kind: report
topic: local, remote and automatic routing
audience: contributors, operators
date: 2026-12-31
---

# When workers make a Zig build faster

The original [debug comparisons](#debug-builds) made `auto` the default. A short burst with a cold gateway exposed a different cost. Opening SSH could delay the build even when every compiler ran on the client.

## Zig worker cache affinity

**Superseded experiment, 2027-01-01.** This branch predicts a preferred worker from the key. It cannot discover a result cached on a different machine or tell whether the preferred machine evicted the object. The owner requires automatic detection of the actual holder. The results below measure this unmerged experiment only.

The prototype passed `GUST_TEST_ZIG=zig make check`, the offline fleet and the smoke tests for Zig 0.17.1 and 0.16.0. The first check found a missing roadmap milestone while the experiment was still marked open. The headless wrapper reported that it could not test systemd resource limits on this host.

### Live replay on reversed worker lists

On 2027-01-01, two disjoint pairs of Sortie workers through one gateway compared `5ec8a1b` with `e035f56` on a Linux x86-64 client with Zig 0.17.1 and embedded shims. Each route used a fresh checkout and client store per invocation, forced remote placement, one slot per worker and no kept sessions. Each started with [add.zig](../../examples/zig-objects/add.zig) plus a new line containing `export fn guide_value() u32 { return 20270101; }`. Both compiled the object, reversed the saved enrollment, repeated the command, then changed the constant to `20270102`.

```sh
GUST_KEEPALIVE=off GUST_WORKER_SLOTS=1 GUST_ROUTE=remote gust --trace=json zig build-obj add.zig -Osmall -fstrip -femit-bin=add.o
```

| Second build | Worker | Result | Input bytes | Action wire sent / received | Elapsed |
| --- | --- | --- | ---: | ---: | ---: |
| Previous scheduler | Other worker | Compiled | 105 | 370 / 3,856 | 12,315 ms |
| Action affinity | Original worker | Cache hit | 0 | 285 / 3,751 | 4,261 ms |

All six objects matched plain Zig with no retries. Both initial and edited calls missed and sent 105 input bytes. The edit changed the object bytes and produced 976-byte objects. One sample per route, different pairs running concurrently. Elapsed time includes connection and setup. This comparison establishes reuse, without isolating a general speedup.

The [four-worker fleet check](../cookbook/fleet.md#check-enrolled-sortie-workers) at `3742f73` with Gust `e035f56` also recovered a 187,072-byte object after reversing enrollment and changing checkout and client store. The first call missed. The second hit with zero input bytes. Native execution, session reuse, AArch64, explicit-target C objects and local retry passed.

### Offline calculator comparison

[Repeat the fixture](../cookbook/fleet.md#verify-zig-worker-cache-affinity). Three pairs on 2027-01-01, Linux x86-64, Ryzen 9 7950X, Go 1.27.5, Zig 0.17.1, `GOMAXPROCS=3` for the test driver. Each pair ran `5ec8a1b` then `5826e0b` with embedded shims on a shared host. Each route started with two empty worker homes, forced remote placement and keepalive off. The client inherited a populated Zig global cache. Each phase built [add and mul](../../examples/zig-objects) as separate stripped objects in a new project. Replay reversed both lists and started with an empty Gust client store. All objects matched plain Zig. No retries.

| Two calls per phase | Hits | Input bytes | Action sent / received | Outer pipes sent / received | Median elapsed |
| --- | --- | ---: | ---: | ---: | ---: |
| Previous cold | 0 | 112 | 738 / 4,285 | 3,286,003 / 4,675 | 521.7 ms |
| Ranked cold | 0 | 112 | 738 / 4,285 | 3,289,243 / 4,675 | 508.1 ms |
| Previous warm | 2 client | 0 | 0 / 0 | 0 / 0 | 11.4 ms |
| Ranked warm | 2 client | 0 | 0 / 0 | 0 / 0 | 10.4 ms |
| Previous replay | 0 | 112 | 738 / 4,293 | 3,286,003 / 4,683 | 512.9 ms |
| Ranked replay | 2 worker | 0 | 628 / 4,092 | 1,108 / 4,464 | 171.2 ms |

Each remote call opened one session. Both keys happened to prefer the same machine. The previous route moved both to the other machine on replay, triggering another Gust binary upload. The ranked route kept both on the original worker. That explains most of the 3.00× elapsed ratio and the drop in outer pipe bytes. Action traffic alone fell 6.2%. Pipe counts include the bootstrap and handshakes, excluding shell arguments and diagnostics. Zig was installed on each worker. Timings include launch and connection setup. Neither network costs nor a general speedup follow from these local measurements.

The edit changed the key and output and uploaded 60 bytes. Deleting the original output blob and then replacing its rebuilt bytes with same-size zeros each caused recompilation with zero input bytes because the worker still had the sources. The [fleet check](../cookbook/fleet.md#check-offline-first) also passed with Zig 0.17.1 on four workers and 0.16.0 on two. The first offline run with reordered workers exposed a fixture assuming the first worker held the inputs during a concurrent edit. [The corrected test](../../scripts/fleetcheck/main.go) uses the actual worker from the trace.

### Colliding jobs

The [reservation test](../../internal/fleet/affinity_test.go) holds each group of four jobs until all four workers have an assignment. It uses 256 groups of consecutive decimal numbers starting at zero, hashed as action keys. Counts are repeated placements out of 1,024. No worker runs, so these are opportunities for reuse.

| Selection | Reverse workers | Reverse jobs | Reverse both |
| --- | ---: | ---: | ---: |
| Enrollment order | 0 | 0 | 1,024 |
| First preference, then enrollment order | 661 | 359 | 308 |
| Rank all unused names | 1,024 | 344 | 344 |

Ranking removes the effect of enrollment order in this small cold pool. It cannot prevent two jobs preferring the same machine. Reversing both lists happens to cancel out under the original scheduler. With staggered arrivals and pre-existing connections, availability and load can also change the result.

Median ranking times across three 100 ms samples on one Go processor were 213 ns for two explicit names, 1,655 ns for 16 names and 152 ns for a symbolic range of a billion positions. Zero heap allocations measured in each case. This excludes enrollment validation, queueing, startup and transfer. The large pool uses indexed hashing, so changing enrollment order can change assignments.

## Short queues after 0.10.1

On 2027-01-01, four debug programs with two local slots took **1.52 s instead of 2.63 s** with the [initial gateway delay](../designs/scheduling.md#short-zig-queues-on-a-cold-gateway). Fresh builds improved 1.73× across medians and won all three pairs, still 1.4% slower than local Gust and 20.6% slower than plain Zig.

[Repeat the comparison](../cookbook/performance.md#measure-cold-gateway-demand) with `891f1cb` and the scheduler in `ce80c53`. Linux x86-64, Ryzen 9 7950X, Go 1.27.5, Zig 0.17.1, embedded shims, 3 GiB headless scope, `GOMAXPROCS=3`, four enrolled Sortie workers behind one SSH gateway, keepalive off. Three rotating rounds per route ran on a shared client. Fresh projects and Gust stores inherited a populated Zig global cache. Worker stores remained intact. The benchmark checks compile counts and runs the first program after each phase.

| Phase | Previous auto | New auto | Local Gust | Plain Zig |
| --- | ---: | ---: | ---: | ---: |
| Fresh | 2,632.5 ms | 1,522.8 ms | 1,502.0 ms | 1,262.7 ms |
| Warm | 11.5 ms | 10.0 ms | 10.5 ms | 17.6 ms |
| Clean restore | 81.5 ms | 72.9 ms | 63.3 ms | 1,376.9 ms |
| One edit | 349.5 ms | 325.8 ms | 330.4 ms | 344.9 ms |

Each automatic route compiled four programs locally when fresh. Warm and clean runs hit four entries, then one edit hit three and recompiled one. Neither route retried. A forwarding wrapper counted three SSH launches on the previous route and zero on the new one, recording only which revision launched the process. The new summaries confirmed zero reservations throughout. Both routes had zero completed worker actions, so accepted action bytes alone miss this difference. Bootstrap wire bytes were not measured.

Client medians for automatic builds, previous → new. RSS is the largest single process. Disk writes use kernel block accounting.

| Phase | CPU ms | RSS MiB | Written MiB |
| --- | ---: | ---: | ---: |
| Fresh | 4,485 → 4,360 | 210.0 → 208.5 | 244.2 → 237.5 |
| Warm | 17.9 → 16.7 | 14.3 → 14.5 | <0.1 → <0.1 |
| Clean restore | 87.6 → 82.3 | 14.2 → 14.1 | 0.1 → 0.1 |
| One edit | 729 → 686 | 161.9 → 164.9 | 36.2 → 36.2 |

Fresh client CPU fell 2.8% and disk writes fell 2.7%. The other phases never overflowed, so their differences do not establish a scheduling benefit. Neither the 10,000× speed nor the 99% resource target was met. A fresh compilation still runs Zig. A cache hit still checks inputs and restores verified outputs.

### When the queue grows

[Simulated-clock tests](../../internal/fleet/gateway_queue_test.go) check immediate dispatch on a longer queue, a fixed deadline across arrivals, cancellation, failed opens, fallback and reuse. A small queue of long jobs may start remote work up to one second later. Wider throughput comparisons remain open.

The [live fleet check](../cookbook/fleet.md#check-enrolled-sortie-workers) used the same compiler and all four workers. With four jobs and one local slot, automatic routing returned three local results and one worker cache hit, then four client hits. Forced remote placement assigned the four initial programs to four distinct workers, two worker hits and two compilations. The run verified native results, four tests, AArch64 outputs, both caches, header invalidation, retained sessions and a single local retry during a simulated outage.

## Method

[routebench](../../scripts/routebench/main.go) generated fresh Zig 0.17.1 programs (JSON/sort/format; zero cache hits) on a 32-thread Ryzen 9 7950X client with 4 Sortie VMs over internet, rotating routes per round and asserting exact compile counts (`none` = local only, `remote` = all-remote, `auto` = local-first overflow, `-N` = local concurrency cap).

## Debug builds

| Programs | Route | Sessions | Median | Rounds |
| ---: | --- | --- | ---: | ---: |
| 1 | `none` / `auto` | Closed | 0.88 / 0.87 s | 2 |
| 48 | `none` / `auto` | Closed | 2.25 / 2.17 s | 2 |
| 24 | `none-4` / `auto-4` / `remote` | Open | 2.79 / **2.26** / 32.56 s | 2 |

Debug outputs are ~12.6 MB (~0.5 s local compile), so download time exceeds local compilation; sub-second deltas are within 2-round noise.

## Release builds (`-Doptimize=ReleaseFast`)

Single round of 16 programs (~10 s client compile each, small output), open sessions:

| Route | Time | Local | Remote |
| --- | ---: | ---: | ---: |
| `none-4` | 51.5 s | 16 | 0 |
| `auto-4` | **37.5 s** | 12 | 4 |

**Four workers cut 27%** here (before overtaking existed, `auto-2` took 31.0 s vs `none-2` 29.7 s on 6 programs because workers took ~25 s vs client ~10 s). Workers pay off on CPU-heavy compiles with small outputs.

## Compilers on the client

3 rounds × 32 debug programs disproved capping local slots at CPUs/4, establishing 1 slot per CPU:

| Local slots | 2 | 4 | 8 | 16 | 32 |
| --- | ---: | ---: | ---: | ---: | ---: |
| Median wall | 5.37 s | 3.38 s | 2.36 s | 1.82 s | **1.68 s** |
| Client CPU | 19.9 s | 21.2 s | 23.7 s | 26.9 s | 29.6 s |
