---
kind: report
topic: timed 8192-program builds on the client and four workers
audience: users, contributors
date: 2027-01-02
---

# Did workers speed up the build of 8,192 two-field JSON parsers?

**Both automatic builds finished sooner in this pair. We cannot credit that difference to the workers.** Of 16,384 new programs across the two builds, workers supplied just one. The client finished first in 169 recorded races. The newer version also reused four supporting jobs from workers.

The client is the computer that starts the build. We measured it and all four workers from the first build, including the controls. Both versions requested all four workers. Compiler activity appeared on all five machines in three one-second intervals with the old version and seven with the new version. **Zero seconds met the simultaneous CPU requirement.** The 100-pair comparison has not started.

[Interactive measurements](https://ywy50.github.io/gust/?tab=sustained#measured-load) · [Old version observations](cache-discovery/observed-1-baseline.jsonl) · [New version observations](cache-discovery/observed-1-candidate.jsonl)

## Results

Each [numbered program](zig-workloads.md) is one Zig executable. When run, it parses an embedded JSON object with two named values, a seed and a program number. Its source is nine lines, 449 to 557 bytes. We time the whole build, then check the files and run the programs separately.

The old version predates the worker cache directory. The new version can find which worker has a matching result. Each column had its own inputs. Each row used a new checkout and an empty client result cache. Within a column the inputs were identical.

| Elapsed time for one build | Old version inputs | New version inputs |
| --- | ---: | ---: |
| Plain Zig | 284.173 s | 288.512 s |
| Gust before distributed compilation | 278.005 s | 274.186 s |
| Same revision with workers off | 277.259 s | 268.723 s |
| Same revision with automatic placement | 260.225 s | 257.109 s |
| Time difference with workers enabled | 17.033 s less (6.14%) | 11.615 s less (4.32%) |

Client CPU time **rose** 2.67% and 3.80% respectively when workers were enabled. Each build produced the same installed bytes and exit values as plain Zig. These new measurements cannot recover the discarded plain Zig timings of the earlier, smaller pilot.

<details>
<summary>What did each worker do?</summary>

| Machine | Old programs seen | Old results used | New programs seen | New results used |
| --- | ---: | ---: | ---: | ---: |
| Client | 8,192 | 8,191 | 8,192 | 8,192 |
| Worker 1 | 36 | 0 | 35 | 0 |
| Worker 2 | 24 | 1 | 26 | 0 |
| Worker 3 | 16 | 0 | 11 | 0 |
| Worker 4 | 14 | 0 | 8 | 0 |

Observers tracked distinct numbered compiler jobs on each machine. A program may be seen on two machines. Gust uses one result. Extra work can consume CPU even if its result gets discarded. The four workers registered a combined 53.21 and 46.98 sampled compiler CPU seconds respectively.

</details>

<details>
<summary>Activity, reuse and network cost</summary>

| Automatic build | Old version | New version |
| --- | ---: | ---: |
| Sample intervals with all 32 client compiler slots observed | 60 | 60 |
| Full seconds with measured client compiler CPU at least 85% | 0 | 0 |
| Seconds with measured activity on all five machines | 3 | 7 |
| Seconds meeting all CPU requirements / full seconds | 0 / 260 | 0 / 257 |
| Late or partial samples | 23 | 11 |
| Client wins against workers | 89 | 80 |
| Hits / misses including the six supporting jobs | 0 / 8,198 | 4 / 8,194 |
| Accepted worker action bytes | 1,615 | 72,758 |
| Directory bytes | 0 | 1,796,376 |
| Client CPU seconds including child processes | 5,113.15 | 5,069.77 |
| Mean client CPU use including coordination | 61.40% | 61.62% |

The four cache hits were all supporting jobs. No numbered program was reused. Accepted worker traffic omits setup and the cost of discarded work. The new version spent more bytes looking for existing results than it spent exchanging accepted jobs.

</details>

## Setup

Linux x86-64, Ryzen 9 7950X client with 32 logical CPUs, SSH gateway to four Sortie VMs with four CPUs each on the X570 host, Zig 0.17.1 and Go 1.27.5. The 8,192 independent programs parsed two-field JSON records. The project included six additional jobs. The older input seed was 800,000,000 and the newer seed was 800,000,097. Small optimization, default job count and ordinary worker placement. Each run used a 12 GiB, 3,500-task headless scope. The global Zig cache and VM stores persisted.

We ran the older revision first. For each input the table gives the execution order. The four controls use [the last local-only implementation](https://github.com/ywy50/gust/commit/03b9bdea11bb2672c3e779efd9ae6751a252966c), [Gust before discovery](https://github.com/ywy50/gust/commit/e84b9606fcc71e968751a863264f1da10906c3da) and [Gust with discovery](https://github.com/ywy50/gust/commit/4b3a39732bab0bec256472e16266194f8c478abd), plus plain Zig. The clock covers the command, excluding generation and verification. Every command's captured timing precedes its separate verification record.

## Limits

The hosts were shared. Background checks and separate small calibration work took place during parts of the controls. The order and cache history can affect elapsed time. A single observation per combination cannot separate those effects. The client can change concurrency as well as placement when workers are enabled. A compiler process may be waiting. Seeing 32 processes does not establish full CPU use. The [observer method](../designs/sustained-compilation.md#observer-evidence) can undercount short work. Late and partial intervals cannot qualify. The [next workloads](compilation-cost.md) increase cost per program.

## Reproduce

Use the [trial 1 commands](../designs/sustained-compilation.md#measure-the-follow-up) and [verified importer](worker-cache-discovery.md#publish-each-batch). Use a new directory and keep historical observations intact.
