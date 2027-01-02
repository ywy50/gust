---
kind: report
topic: automatic allocation of Zig programs that parse JSON
audience: users, contributors
date: 2027-01-02
---

# Do more expensive JSON parsers use more workers?

**All four workers contributed at 309 programs.** They supplied 38 programs before discovery and 43 with discovery. Both builds finished sooner than their local-only controls. Neither reached 25% worker participation. No cache hit contributed to either timing.

One build produces separate Zig executables. Each parses an embedded JSON record and checks its values when run. A field is one named value. We time compilation and then run the executables to verify them. See [the source sizes and hypotheses](zig-workloads.md) for all eight workloads.

With 64 programs parsing 258 fields each, both versions used four worker results. Neither version used any at 16 or 32 programs. At 16 programs, moving from 66 fields to 258 and then to four records of 258 fields each raised average plain Zig cost from 23.28 to 183.45 and then 702.71 CPU seconds. It kept each compiler busy longer without making more independent jobs ready.

## Results

These projects used fast release optimization. Each row gives seconds for one build of the same inputs on each route. The old version predates worker cache discovery. The new version can look up exact results. The historical version predates distribution itself.

| Programs | JSON fields per program | Version | Plain Zig | Historical Gust | Workers off | Automatic | New results from workers |
| ---: | ---: | --- | ---: | ---: | ---: | ---: | ---: |
| 16 | 66 | [Old](cache-discovery/observed-2-baseline.jsonl) | 3.978 | 4.282 | 4.185 | 4.099 | 0 |
| 16 | 66 | [New](cache-discovery/observed-2-candidate.jsonl) | 4.163 | 6.610 | 4.057 | 4.030 | 0 |
| 16 | 258 | [Old](cache-discovery/observed-3-baseline.jsonl) | 13.789 | 14.288 | 13.870 | 13.966 | 0 |
| 16 | 258 | [New](cache-discovery/observed-3-candidate.jsonl) | 13.620 | 14.326 | 13.663 | 13.897 | 0 |
| 16 | 1,032 | [Old](cache-discovery/observed-6-baseline.jsonl) | 46.067 | 48.318 | 48.070 | 47.212 | 0 |
| 16 | 1,032 | [New](cache-discovery/observed-6-candidate.jsonl) | 46.080 | 46.665 | 46.323 | 46.318 | 0 |
| 32 | 258 | [Old](cache-discovery/observed-4-baseline.jsonl) | 27.179 | 31.109 | 22.311 | 28.563 | 0 |
| 32 | 258 | [New](cache-discovery/observed-4-candidate.jsonl) | 27.347 | 27.797 | 29.816 | 22.415 | 0 |
| 64 | 258 | [Old](cache-discovery/observed-5-baseline.jsonl) | 47.421 | 46.550 | 47.953 | 44.725 | 4 |
| 64 | 258 | [New](cache-discovery/observed-5-candidate.jsonl) | 49.970 | 46.358 | 45.671 | 47.585 | 4 |
| 309 | 258 | [Old](cache-discovery/observed-7-baseline.jsonl) | 213.078 | 218.173 | 232.539 | 194.766 | 38 |
| 309 | 258 | [New](cache-discovery/observed-7-candidate.jsonl) | 224.524 | 236.132 | 240.046 | 211.440 | 43 |

No worker compiler was observed in the eight automatic builds of 16 or 32 programs. The new 32-program build exchanged 871 directory bytes without using a worker result. Timing varied in both directions even when all work finished locally.

At 64 programs automatic placement took 6.73% less time on the old version and 4.19% more time on the new one. Both used 6.25% of programs from workers. Neither reached 25%. No job was reused. These are individual observations on shared machines.

<details>
<summary>Were all four workers active while the client was busy?</summary>

Both builds recorded 13 seconds with at least 85% client CPU use by numbered compilers. The table counts how many workers used at least half a CPU during those same seconds.

| Version | None | One | Two | Three | Four |
| --- | ---: | ---: | ---: | ---: | ---: |
| Old | 2 | 0 | 1 | 10 | 0 |
| New | 4 | 0 | 9 | 0 | 0 |

Observers saw the four workers compiling 3, 2, 1 and 1 programs on the old version. The build used 2, 1, 1 and 0 results respectively. The client finished first on the remaining three. The new version used every observed worker result, two each on workers 1 and 2. It recorded no compilation on workers 3 and 4. We cannot infer that they were connected and ready from process counts alone.

The old and new versions had 7 and 16 late or partial samples respectively. Neither build recorded a full second meeting all five CPU requirements. See [the individual timelines](https://ywy50.github.io/gust/?tab=sustained&trial=5#load-traces) and [sampling limits](../designs/sustained-compilation.md#observer-evidence).

</details>

## Similar total compiler work

[Compare the two workloads](https://ywy50.github.io/gust/?tab=sustained&trial=7#similar-work). Mean plain Zig CPU time was 4,913.77 seconds for 309 programs parsing 258 fields each and 4,961.59 for 8,192 parsing two fields each. The 258-field programs cost 26.26 times as much per program, with 0.96% less CPU time overall. Both the code and optimization mode changed. This compares workloads, without isolating the effect of either change.

| Version | Worker results with 2 fields | Worker results with 258 fields | Seconds saved with workers on the 258-field build |
| --- | ---: | ---: | ---: |
| Old | 1 of 8,192 | 38 of 309 (12.30%) | 37.77 |
| New | 0 of 8,192 | 43 of 309 (13.92%) | 28.61 |

On the 309-program build, workers 1 through 4 supplied 13, 13, 7 and 5 results on the old build and 14, 13, 9 and 7 on the new one. The client won another five races on each. All 315 actions missed the cache on each version. These individual timings cannot establish a speedup from discovery.

| Version | Full seconds | Client at 85% or more | CPU activity on all four VMs | All five CPU thresholds met | Late or incomplete samples |
| --- | ---: | ---: | ---: | ---: | ---: |
| Old | 194 | 18 | 31 | 3 | 61 |
| New | 211 | 13 | 40 | 1 | 66 |

The [compiler timelines](https://ywy50.github.io/gust/?tab=sustained&trial=7#load-traces) show how briefly the client and workers met the CPU requirements together. Late or incomplete observations cannot establish simultaneous use. The next comparison keeps 8,192 programs and increases the work inside each.

## Rebuilding the 309 programs

[The discovery build](https://ywy50.github.io/gust/?tab=rebuilds&trial=7&version=candidate) retrieved all 43 numbered results the workers supplied the first time. Each came from its original worker. That is 43 of 309 numbered programs and **43 hits out of 315 jobs** including the six supporting jobs. A worker copy can only help with a job for which the worker has a matching result.

| Version | Plain Zig | Local compilation | Empty client Gust store | Retained client Gust store |
| --- | ---: | ---: | ---: | ---: |
| [Before discovery](cache-discovery/replay-7-baseline.jsonl) | 216.413 s | 225.278 s | 204.346 s | 0.356 s |
| [With discovery](cache-discovery/replay-7-candidate.jsonl) | 225.855 s | 216.781 s | 173.406 s | 0.339 s |

Before discovery, workers 1 and 2 each returned one cached program on submission. That recovered 2 of the 38 programs workers originally supplied. Across 315 jobs there were 2 hits and 313 misses. The four workers supplied 10, 11, 9 and 8 newly compiled programs. The client compiled 269, winning nine races. The rebuild took 20.93 seconds less than its local control.

With discovery and an empty client, the four workers returned 14, 13, 9 and 7 cached programs through the directory. They also compiled 5, 5, 2 and 1 new results. The client compiled 253 programs, winning four races. There were 43 hits and 272 misses. The build took 43.37 seconds less than its local control. These timing differences combine cache reuse, remote compilation and timing variation.

Gust looked up 281 keys and made 43 result reads. None returned a missing record. Directory traffic was 58,751 bytes and accepted actions transferred 545,065 bytes. The combined 603,816 bytes exceeded the earlier version's 551,436 by 9.50%. This count excludes setup and losing races. Deleting only the project's `.zig-cache` and `zig-out` left every client result intact. Both versions then served all 315 jobs without asking any worker.

Follow the [same-input procedure](worker-cache-discovery.md#rebuild-the-same-inputs) to reproduce these conditions. The global Zig cache and worker stores persisted. Each verified build used newly installed files and matched its own plain Zig reference.

## Four records in one compilation

On the 7950X client, [16 programs with four records each](https://ywy50.github.io/gust/?tab=sustained&trial=6) kept as many as 16 numbered compilers active. That left room for more jobs on the client. No worker was requested. Both versions compiled all 22 jobs locally. Each of the four records has 258 fields including two metadata fields, giving 1,032 fields per program.

The [single 1,024-field attempt](compilation-cost.md#calibration-for-fewer-large-programs) exceeded Zig's evaluation limit. The larger variant parses and checks four separate typed records in one executable. Each record has 256 distinct metrics, a seed and a program number. All four checks must pass. Plain Zig on the X570 host completed both calibrations and every program returned its expected value.

| Programs | Source bytes | Wall µs | CPU µs | Peak KiB | Input / output blocks |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 84,560 | 40,177,902 | 41,642,163 | 943,916 | 0 / 96 |
| 2 | 169,481 | 40,961,301 | 79,699,365 | 927,052 | 0 / 0 |

The extra program added 38.057 CPU seconds, compared with 11.063 for the single 256-metric record. This is a cost estimate on a different machine. The calibration did not involve workers.

## Setup and limits

The [same client, four VMs, compiler versions and timing controls](live-load.md#setup) were used for each full comparison. The client had 32 slots. The six supporting jobs and program dependencies were unchanged. Projects with 64 extra fields used a 12 GiB headless scope. Projects with 256 extra fields used 26 GiB to accommodate the observed compiler memory, with the same limit of 3,500 tasks. Initial builds used an empty local project and Gust store. Zig's global cache and worker caches persisted. All installed bytes and program exit values matched plain Zig. One run per combination is a pilot. Compare worker effects within a row only.

## Reproduce

Use the [declared workloads](cache-discovery/workloads.jsonl) and [timing commands](../designs/sustained-compilation.md#measure-the-follow-up). For trial 4 use the trial 3 command with `-live-trial=4 -live-programs=32`. For trial 5 use `-live-trial=5 -live-programs=64`. To repeat the four-record cost probe, use the [calibration command](compilation-cost.md#calibration-for-fewer-large-programs) with `-live-records=4` and each of the two program counts. The [trial 6 command](../designs/sustained-compilation.md#multiple-records-per-program) includes all four timing controls.
