---
kind: report
topic: building 8192 Zig programs with 66-field JSON parsers
audience: users, contributors
date: 2027-01-02
---

# Does more code in each of 8,192 programs keep the workers busy?

**Measured compiler work rose by 93.23%, but the workers still supplied less than 1% of each build.** Gust accepted 77 numbered programs from workers without discovery and 70 with discovery. Each needed 2,048 to meet the worker-share condition. Neither qualifies the 100 pairs.

The two versions are development builds after v0.10.1. [Without discovery](https://github.com/ywy50/gust/commit/e84b9606fcc71e968751a863264f1da10906c3da), the worker Gust selects can reuse its own saved result. [With discovery](https://github.com/ywy50/gust/commit/4b3a39732bab0bec256472e16266194f8c478abd), Gust can first check which workers reported a copy. Both can reuse a result saved on the client.

Each build creates 8,192 independent Zig executables and six supporting jobs. Each executable parses one JSON object embedded in its source. The object has two identifiers and 64 measurements. The program checks a weighted sum of the measurements. Each numbered file contains 75 lines and 5,136 to 5,330 bytes. The [whole project's source](zig-workloads.md#source-size) totals 43,459,989 bytes. The clock measures the build. Afterwards we check every installed file against plain Zig and run each executable to check its answer.

## Hypotheses and controls

The [plan before collection](https://github.com/ywy50/gust/blob/396ebe7/docs/designs/sustained-compilation.md#more-work-at-the-original-width) held the number of programs and compiler optimization fixed. The [calibration](compilation-cost.md) suggested the extra parsing and checks would raise plain Zig CPU time. The [original two-field programs](live-load.md) used nine lines each. The new version of the workload increases the fields per record from two to 66.

The separate distribution question was whether this additional work kept all five machines compiling together. Each Gust version must receive new accepted programs from all four workers and at least 25% of the numbered programs from workers overall. At least half the full seconds in the compilation interval must meet all five CPU thresholds, with at least 30 full seconds observed. A long build can fail either requirement.

## Results

Mean plain Zig CPU time for the two inputs rose from 4,961.59 to 9,587.16 seconds. That is 0.61 to 1.17 CPU seconds per numbered program including shared work. The two conditions were measured at different times on shared machines. This is a descriptive comparison.

| Elapsed seconds | [Without discovery](cache-discovery/observed-8-baseline.jsonl) | [With discovery](cache-discovery/observed-8-candidate.jsonl) |
| --- | ---: | ---: |
| Plain Zig | 475.231 | 504.911 |
| Gust before worker support | 450.149 | 484.085 |
| Same version with workers off | 466.311 | 466.968 |
| Same version with automatic placement | 463.112 | 448.666 |

The earlier build took 3.20 seconds less with workers enabled, a 0.69% difference. The discovery build took 18.30 seconds less, a 3.92% difference. The client process tree used 6.67% and 3.26% more CPU respectively. One comparison cannot establish a typical speedup.

| Machine | Programs seen before discovery | Results used before | Programs seen with discovery | Results used with discovery |
| --- | ---: | ---: | ---: | ---: |
| Client | 8,192 | 8,115 | 8,192 | 8,122 |
| Worker 1 | 77 | 32 | 86 | 26 |
| Worker 2 | 57 | 20 | 60 | 19 |
| Worker 3 | 43 | 18 | 43 | 15 |
| Worker 4 | 20 | 7 | 27 | 10 |

Before discovery the client won 120 races. Workers supplied 0.94% of numbered programs. All 8,198 jobs missed the cache. With discovery the client won 146 races. Workers supplied 0.85% of numbered programs. The automatic build recorded 4 hits on supporting jobs and 8,194 misses. Neither version retried or passed through a job.

Gust looked up 8,164 keys and fetched four cached replies. Directory messages accounted for 1,808,522 bytes and accepted worker jobs for 368,807 bytes. The total was 2,177,329 bytes, 5.56 times the earlier 391,852 bytes. These counts exclude setup and losing attempts. The four hits tell us nothing about reuse of the numbered programs on a subsequent build.

## Setup

Use the [same client, four VMs and compiler versions](live-load.md#setup). This pair ran with discovery first using seed 800001477, then without discovery using seed 800001574. The 97 difference keeps program exit values equal and source keys distinct. Each route started with a new project and client store. Zig's global cache and the worker stores persisted. No worker results were placed in advance. The automatic build used normal scheduling, without a job-count override.

## Limits

| Version | Full seconds | All five showed activity | Client at 85% or more | All five CPU thresholds met | Late or partial samples |
| --- | ---: | ---: | ---: | ---: | ---: |
| Before discovery | 463 | 19 | 12 | 0 | 95 |
| With discovery | 448 | 33 | 17 | 1 | 25 |

Only one full second in the discovery build had the client at 85% of its 32 logical CPUs and every VM using at least half a CPU. Seeing a compiler process does not prove sustained use of a core. A submission that loses a race contributes no accepted program.

The protocol tests simultaneous use and accepted work. It cannot resolve which individual queue, transfer or compiler operation delayed an attempt. See the [separate scheduling comparison](../designs/scheduling-experiments.md) for a way to isolate those costs.

### Why 8,192 programs did not mean 8,192 simultaneous jobs

This is a follow-up calculation. The [old](https://github.com/ywy50/gust/blob/e84b9606fcc71e968751a863264f1da10906c3da/internal/fleet/route.go#L44-L57) and [new](https://github.com/ywy50/gust/blob/4b3a39732bab0bec256472e16266194f8c478abd/internal/fleet/route.go#L44-L57) versions both start with 32 client slots and budget one extra graph job per enrolled VM. With four workers, the default is 36 concurrent graph jobs. The [runner](../../scripts/projectcheck/instrumented_test.go) checks that capacity before measuring. Adding more files lengthens the queue without increasing that initial limit.

Suppose all 36 jobs were independent compilations, 32 ran locally and four ran remotely throughout, each finishing at the same rate. Workers would supply 4 of 36 results, or 11.11%. To deliver 25% under that particular split, each remote slot would have to complete jobs about 2.67 times as fast as each local slot. This is a simplified illustration. Actual availability changes, workers can open additional slots and the client can race a worker. There is no fixed 11.11% upper bound.

The measurements tell us when machines compiled and which results won. They do not give the ready queue length at each dispatch. A controlled follow-up should record that queue, connection waits and job lifetimes. Compare the same project under the default budget and a larger budget as a diagnostic. Keep any explicit job limit out of the automatic qualification sample.

## Rebuilding the same 8192 programs

**With discovery, all 70 programs previously supplied by workers came back from those workers’ caches. Without discovery, one of 77 came back.** This is a [single repeat per version](https://ywy50.github.io/gust/?tab=rebuilds&trial=8). The original version order was reversed. Every build below began without installed files or Zig’s project cache. The client kept its Gust results only on the last row.

| Build | [Without discovery](cache-discovery/replay-8-baseline.jsonl) | [With discovery](cache-discovery/replay-8-candidate.jsonl) |
| --- | ---: | ---: |
| Zig alone | 483.936 seconds | 483.294 seconds |
| Workers off | 464.912 seconds | 457.607 seconds |
| Automatic, client Gust cache empty | 446.604 seconds | 431.505 seconds |
| Automatic, client Gust cache kept | 85.441 seconds | 75.808 seconds |

Keeping the client's Gust cache restored **all 8,198 jobs locally** on both versions. There were no worker requests or observed numbered compiler processes. Even with every job reused, the build still had to restore and install the files. These timings include the entire build. They do not measure file copying in isolation.

Compared with the same version and input with workers off, automatic scheduling took 18.31 seconds less without discovery (3.94%) and 26.10 seconds less with discovery (5.70%). These differences include all scheduling, competing compilations and transfers. They cannot isolate the effect of discovery.

### When the client started empty

| Outcomes | Without discovery | With discovery |
| --- | ---: | ---: |
| Previously supplied by a worker and reused | 1 of 77 | 70 of 70 |
| Previously supplied by the client and reused from a worker | 1 of 8,115 | 2 of 8,122 |
| Numbered programs reused from workers | 2 of 8,192 | 72 of 8,192 |
| Numbered programs compiled on the client | 8,112 | 8,053 |
| Numbered programs compiled on workers | 78 | 67 |
| Races won by the client, included in client compilations | 122 | 121 |
| All jobs reused, including supporting jobs | 2 of 8,198 | 76 of 8,198 |
| All jobs compiled | 8,196 | 8,122 |

The directory returned 74 hits for 74 attempts to fetch a result, including four supporting jobs. Two more programs came from workers’ own caches when asked to compile. Without discovery both hits came from ordinary submissions. The first supplier tells us who won the original build. It cannot tell us every worker that still had a usable copy.

| Resource | Without discovery | With discovery |
| --- | ---: | ---: |
| Client CPU with workers off | 9,473.36 seconds | 9,441.55 seconds |
| Client CPU with automatic scheduling | 9,941.33 seconds | 9,646.38 seconds |
| Worker compiler CPU sampled across four VMs | 211.22 seconds | 198.92 seconds |
| Accepted worker jobs | 394,019 bytes | 561,810 bytes |
| Directory lookups | 0 bytes | 1,825,353 bytes |
| Total counted traffic | 394,019 bytes | 2,387,163 bytes |

The discovery rebuild exchanged **6.06 times as many counted bytes**. Connection setup and discarded attempts are excluded. Both automatic builds used more client CPU time than their workers-off comparisons. The [per-program download](https://ywy50.github.io/gust/?tab=rebuilds&trial=8#by-supplier) identifies each original supplier and rebuild outcome.

## Reproduce

Use the [trial 8 commands for both stages](../designs/sustained-compilation.md#more-work-at-the-original-width) with the measured limits of 12 GiB and 3,500 tasks. The [interactive report](https://ywy50.github.io/gust/?tab=sustained&trial=8) retains each verified time, worker breakdown and the sampled CPU history.

For the [same-input rebuild](../designs/sustained-compilation.md#rebuilds-after-distributed-compilation), keep the original workers, stores and directory. The runner reverses the order of the two versions, checks each installed file against plain Zig, and runs each program outside the build clock.
