---
kind: report
topic: why workers supplied under 1% of a large Zig build
audience: users, contributors
date: 2027-01-03
---

# Why did four workers supply under 1% of 8,192 programs?

**The default job budget leaves workers almost nothing to do.** In three live builds with four workers, they supplied about 2% of 1,024 programs and saved no time. Allowing 128 jobs at once raised that to 28% to 35%, and the builds took about 27% less time than with workers off. [With 22 workers](#twenty-two-live-workers), the default reached 18% and 120 jobs reached 57%, in one build each.

Gust's default lets Zig start 36 jobs at once: 32 for the client and one for each of four workers. A *race* means a free client slot also compiles a job that a worker already holds. The first result counts.

**Racing wastes work but does not cause the 2%.** The client repeated every job that a worker held, yet at the default that was only 41 to 46 of 1,024 jobs. A *simulation* of the scheduler, run first, had suggested racing mattered more.

## Hypotheses and controls

The [protocol](../designs/scheduling-experiments.md#why-workers-supply-under-1) was committed before any run and lists what was already known. Its amendments are dated. The `-j128` route was added after seeing the simulation and before any live build.

| Explanation | Verdict from the live builds on four workers |
| --- | --- |
| **Budget.** 36 jobs expose too little work. | **Supported, though the registered prediction failed.** It said 64 jobs would bring workers to at least 25%. They reached 19.43% to 22.85%. 128 jobs brought them to 28.42% to 35.06%. |
| **Feeding.** Zig hands out work in waves. | **Supported in part.** At the default, jobs waited for a slot during 5% to 6% of the build while client slots were 73% to 77% busy. No steady feeder exists to compare with live. |
| **Racing.** The client repeats jobs that workers hold. | **Real, but not the cause.** Every held job was raced at 36 and 64 jobs. At 36 jobs, winning all of them would still have given workers under 5%. |
| **Connection and transfer.** | **Contradicted as registered.** Compiling took longer than all other steps together at 36 jobs. Those steps still add about 0.7 s per job, which decides many races. |
| **Worker limits.** Streams or compile slots are full. | **Contradicted at 36 jobs, true at 64.** At 64 jobs a raced job that the worker lost had waited a median of 0.68 to 0.88 s for a compile slot, because Gust opens eight streams on four CPUs. |
| **Slow workers.** | **Contradicted.** Workers compiled the jobs they lost in a median of 1.12 to 1.28 s. The client needed 1.33 to 1.47 s for jobs of its own. |

## Four live workers

1,024 programs with 66 JSON fields each, three blocks, values in block order. Every installed file matched plain Zig. There were no retries.

| Route | Results from workers | Elapsed seconds | Client CPU seconds |
| --- | ---: | ---: | ---: |
| Plain Zig | none | 52.4 / 52.5 / 53.0 | 1,139 / 1,130 / 1,145 |
| Workers off | none | 52.8 / 52.2 / 54.1 | 1,153 / 1,154 / 1,187 |
| 36 jobs, the default | 2.25% / 2.25% / 2.15% | 53.1 / 53.2 / 52.3 | 1,278 / 1,235 / 1,235 |
| 64 jobs | 22.85% / 21.78% / 19.43% | 46.4 / 46.9 / 45.9 | 1,257 / 1,234 / 1,232 |
| 128 jobs | 35.06% / 28.42% / 32.81% | 37.9 / 40.1 / 38.7 | 1,079 / 1,138 / 1,105 |

### What the duplicated work cost

| Jobs at once | Jobs a worker held | Also compiled by the client | Client finished first | Lost client CPU | Lost worker compile time |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 36 | 46 / 44 / 41 | 46 / 44 / 41 | 23 / 21 / 19 | 14.8 / 14.8 / 14.8 s | 26.5 / 26.4 / 22.9 s |
| 64 | 459 / 447 / 458 | 459 / 447 / 458 | 225 / 224 / 259 | 187.5 / 165.7 / 156.8 s | 251.9 / 252.1 / 296.0 s |
| 128 | 407 / 383 / 392 | 289 / 266 / 271 | 48 / 92 / 56 | 157.7 / 111.4 / 150.3 s | 54.6 / 109.7 / 61.3 s |

The worker had held a job for a median of about 1.2 s when the client started its copy at 36 and 64 jobs, and for 1.5 to 1.7 s at 128. Peak client memory stayed between 3.5 and 3.8 GiB on every route. The client never ran more than 32 numbered compilers.

**Where the 0.7 s goes.** The [observers](../designs/sustained-compilation.md#observer-evidence) measured a round trip of about 235 ms to these workers. A job needs three: one to learn which inputs are missing, one for the answer and one for the output. That accounts for the gap. It is an inference from the protocol, since no span measures a round trip.

## Twenty-two live workers

**One build per row.** 4,096 programs of the same kind on 22 workers, which offer 88 CPUs. Every installed file matched plain Zig. There were no retries, and every worker supplied results. The comparison [stopped early](../designs/scheduling-experiments.md#stage-3-more-workers), so budgets of 208 and 416 jobs have not run.

| Route | Results from workers | Elapsed seconds | Worker compile slots used | Client CPU seconds | Client load before |
| --- | ---: | ---: | ---: | ---: | ---: |
| Workers off | none | 229.7 | 0% | 5,032 | 9.0 |
| 54 jobs, the default | 18.04% | 196.2 | 13% | 5,179 | 49.0 |
| 120 jobs, client slots plus worker CPUs | 56.91% | 147.3 | 41% | 4,235 | 2.5 |

**A registered prediction just failed.** 120 jobs had to take at least 25% less time than the default. It took 24.9% less. The client load before the two builds differed a lot, so neither side of that line means much.

| Jobs at once | Jobs a worker held | Also compiled by the client | Client finished first | Lost client CPU | Lost worker compile time |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 54 | 1,685 | 1,685 | 946 | 651 s | 1,327 s |
| 120 | 3,372 | 3,326 | 1,041 | 1,752 s | 1,708 s |

**More jobs cost more duplicate work.** At 120 jobs, 43% of the CPU time of all client compilers went into copies that a worker finished first. At 54 jobs it was 13%.

**Ready jobs still limit the build.** Workers left more than half of their compile slots idle at 120 jobs, and the median job did not wait in a worker's queue. Workers also became slower when busier. Accepted jobs compiled in a median of 1.58 s, against 1.18 s at 54 jobs. The cause is unknown. Virtual machines that share a physical host would explain it.

Peak client memory was 4.0 GiB on both routes with workers and 3.6 GiB without. The client never ran more than 32 numbered compilers.

## Attempts kept apart

- **One worker, two pilots.** Workers supplied 4 and 1 of 1,024 programs. The first overlapped with a check of all workers, so its times are disturbed.
- **Four workers, one pilot.** Workers supplied 18 of 1,024 programs, and the client won 34 of 52 races.
- **A stopped block with one worker.** Its workers-off route finished. Its default route was stopped and left no timing.

## The simulation

It ran before the live builds and drives the real scheduler without compilers or a network. It cannot show a speedup.

| Explanation | Verdict from the simulation |
| --- | --- |
| **Budget.** 36 jobs expose too little work. | **Not enough by itself.** With 64 jobs, workers reached 25% in only 2 of 9 conditions, both with workers as fast as the client. With workers 1.5 times slower they supplied 0.29% to 6.54%. |
| **Feeding.** Zig hands out work in waves. | **Contradicted for the worker share.** A steady feeder at 36 jobs gave workers 0% to 0.98%, never more than Zig's waves did. Waves do leave 28% to 38% of the client idle, against 2% to 3%. |
| **Racing.** The client repeats jobs that workers hold. | **Supported.** With slower workers the client won 73% to 100% of races. Without races, the share at 36 jobs was 9.72% to 15.38%. It fell only where workers match the client and copying is nearly free. |
| **Connection and transfer.** | **Open.** Both are inputs to the simulation. More transfer time lowered the share. |
| **Worker limits.** Streams or compile slots are full. | **Contradicted at the default budget.** Workers left 34% to 78% of their compile slots idle. |
| **Slow workers.** | **Open.** Worker speed is an input here. A slower worker loses more races. |

### Simulated builds

2,048 independent jobs, 32 client slots, four workers with four compile slots each. *Worker time* is how long a worker needs for a job that takes the client one second. Times are simulated.

| Worker time | Copying per job | Results from workers at 36 jobs | At 64 jobs | At 128 jobs | Build at 36 jobs | At 64 jobs | At 128 jobs |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 1 s | under 1 ms | 22.31% | 27.73% | 33.01% | 85.0 s | 69.0 s | 57.4 s |
| 1 s | 0.1 s | 11.47% | 25.73% | 32.91% | 93.1 s | 70.7 s | 55.4 s |
| 1 s | 1 s | 0.00% | 4.69% | 26.07% | 102.2 s | 77.5 s | 58.4 s |
| 1.5 s | under 1 ms | 4.74% | 6.54% | 16.70% | 96.0 s | 76.9 s | 60.5 s |
| 1.5 s | 0.1 s | 3.32% | 4.93% | 17.63% | 101.1 s | 74.0 s | 63.3 s |
| 1.5 s | 1 s | 0.00% | 0.29% | 14.01% | 102.2 s | 74.7 s | 63.2 s |
| 3 s | under 1 ms | 0.00% | 0.00% | 1.17% | 102.2 s | 78.9 s | 68.9 s |
| 3 s | 0.1 s | 0.00% | 0.05% | 1.17% | 102.2 s | 79.9 s | 68.9 s |
| 3 s | 1 s | 0.00% | 0.05% | 0.68% | 102.2 s | 79.4 s | 66.9 s |

**Turning races off is not the fix.** It raised the share at 36 jobs, and with slower workers the build took 17% to 112% longer. Zig waits for one job before it hands out more, and without a race that job can sit on a slow worker.

**The client never ran more than 32 compilers**, its slot limit, in any of the 180 simulated builds. The [complete table](worker-share/simulated.csv) covers 1, 4, 16 and 64 workers and lists races, idle slots and work compiled twice.

## What the earlier live builds already showed

This is a retrospective reading of the [one-second samples](cache-discovery/observed-8-baseline.jsonl) from the [8,192-program builds](json-66.md).

| Route, without discovery | Scans with at least 32 compilers on the client | Median client CPUs compiling |
| --- | ---: | ---: |
| Plain Zig | 1.09% of 18,528 | 17.9 of 32 |
| Workers off | 0.51% of 18,066 | 18.2 of 32 |
| Automatic placement | 11.68% of 16,033 | 19.6 of 32 |

The client was rarely full, so few jobs ever overflowed. Workers spent 208 CPU seconds compiling, 2.8% of what their 16 CPUs offered during the build. That fits the idle client and worker slots in the simulation.

## Setup

**Live.** A Ryzen 9 7950X client with 32 logical CPUs and four identical virtual machines with four CPUs and 16 GB each, reached directly without a gateway. Zig 0.17.1, `-Doptimize=small`, Gust `bc12897`. Every build had a new seed, a new checkout, an empty client store and no open worker sessions. Workers kept their stores. The [manifest](worker-share/manifest.json) lists every route and seed, and the [runner](../../scripts/projectcheck/share_test.go) saves timings before it checks outputs. [Every build](worker-share/live-builds.jsonl) · [Every job](worker-share/live-jobs.csv.gz)

**Simulated.** The [test](../../internal/fleet/share_test.go) calls the same placement code as a real build, on Go's simulated clock. Compile times are seeded and uneven: half a second plus an exponential part averaging half a second. Copying varies by 10% around its setting. Each worker has eight open streams and four compile slots, the default for four CPUs. Streams are open from the start, which favors workers.

Zig's feeder follows the 0.17.1 sources. [`-j` sets a limit on concurrent steps](https://codeberg.org/ziglang/zig/src/tag/0.17.1/lib/compiler/Maker.zig), and [at that limit the next step runs on the thread that hands out work](https://codeberg.org/ziglang/zig/src/tag/0.17.1/lib/std/Io/Threaded.zig).

## Limits

- Three live blocks show direction and spread, not a typical speedup. Other programs used the client, and its load before a build ranged from 0.9 to 73, partly left over from the previous build.
- These workers are about 235 ms away. The [8,192-program builds](json-66.md) used workers behind a gateway on a nearby host, so the exact numbers may not carry over.
- The simulation sends 17% to 22% of jobs to workers at 36 jobs. The live builds sent 2.4%. It leaves out the time Zig spends between compilations, the result directory and the one-second wait for a cold gateway. All of them lower the number of jobs that overflow.
- Client compile times do not grow when the client is busy. Real ones do.
- The protocol asked for identical repeated runs. 19 of 180 conditions differed slightly, 18 of them with 64 workers, because simultaneous events can take turns in either order.
- One workload shape and one set of seeds.

## Reproduce

For the live builds, follow [the protocol's commands](../designs/scheduling-experiments.md#run-the-live-stages). Recount the published jobs:

```sh
scripts/headless.sh go test ./scripts/projectcheck -count=1 -v -run '^TestShareEvidence$'
```

Repeat the simulation:

```sh
scripts/headless.sh go test ./internal/fleet -count=1 -v -run '^TestSimulatedShare$' -args -share-csv="$PWD/.scratch/simulated.csv"
```
