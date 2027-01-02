---
kind: report
topic: why workers supplied under 1% of a large Zig build
audience: users, contributors
date: 2027-01-03
---

# Why did four workers supply under 1% of 8,192 programs?

**The small job budget is only half of the answer.** In a simulation of Gust's scheduler, the client repeated almost every job that a worker held and finished it first. Raising the budget from 36 to 64 jobs barely helped slower workers. With 128 jobs, workers 1.5 times slower than the client supplied 14% to 18%, and the simulated build took 37% to 38% less time. Workers three times slower still supplied about 1%.

**This is a simulation of placement. No compiler or worker ran, so it cannot show a real speedup.** The [live test](../designs/scheduling-experiments.md#stage-2-live) is registered and has not run yet.

Gust's default lets Zig start 36 jobs at once: 32 for the client and one for each of four workers. A *race* means a free client slot also compiles a job that a worker already holds. The first result counts.

## Hypotheses and controls

The [protocol](https://github.com/ywy50/gust/blob/9bc3163/docs/designs/scheduling-experiments.md#why-workers-supply-under-1) was committed before these runs. It lists what was already known. The `-j128` route was added after seeing the simulation and before any live build.

| Explanation | Verdict from the simulation |
| --- | --- |
| **Budget.** 36 jobs expose too little work. | **Not enough by itself.** With 64 jobs, workers reached 25% in only 2 of 9 conditions, both with workers as fast as the client. With workers 1.5 times slower they supplied 0.29% to 6.54%. |
| **Feeding.** Zig hands out work in waves. | **Contradicted for the worker share.** A steady feeder at 36 jobs gave workers 0% to 0.98%, never more than Zig's waves did. Waves do leave 28% to 38% of the client idle, against 2% to 3%. |
| **Racing.** The client repeats jobs that workers hold. | **Supported.** With slower workers the client won 73% to 100% of races. Without races, the share at 36 jobs was 9.72% to 15.38%. It fell only where workers match the client and copying is nearly free. |
| **Connection and transfer.** | **Open.** Both are inputs to the simulation. More transfer time lowered the share. |
| **Worker limits.** Streams or compile slots are full. | **Contradicted at the default budget.** Workers left 34% to 78% of their compile slots idle. |
| **Slow workers.** | **Open.** Worker speed is an input here. A slower worker loses more races. |

Two effects combine. The budget leaves at most four or five jobs for workers. Then any client slot that frees up, even for an instant, starts a copy of one of them.

## Results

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

### What the earlier live builds already showed

This is a retrospective reading of the [one-second samples](cache-discovery/observed-8-baseline.jsonl) from the [8,192-program builds](json-66.md).

| Route, without discovery | Scans with at least 32 compilers on the client | Median client CPUs compiling |
| --- | ---: | ---: |
| Plain Zig | 1.09% of 18,528 | 17.9 of 32 |
| Workers off | 0.51% of 18,066 | 18.2 of 32 |
| Automatic placement | 11.68% of 16,033 | 19.6 of 32 |

The client was rarely full, so few jobs ever overflowed. Workers spent 208 CPU seconds compiling, 2.8% of what their 16 CPUs offered during the build. That fits the idle client and worker slots in the simulation.

## Setup

The [test](../../internal/fleet/share_test.go) calls the same placement code as a real build, on Go's simulated clock. Compile times are seeded and uneven: half a second plus an exponential part averaging half a second. Copying varies by 10% around its setting. Each worker has eight open streams and four compile slots, the default for four CPUs. Streams are open from the start, which favors workers.

Zig's feeder follows the 0.17.1 sources. [`-j` sets a limit on concurrent steps](https://codeberg.org/ziglang/zig/src/tag/0.17.1/lib/compiler/Maker.zig), and [at that limit the next step runs on the thread that hands out work](https://codeberg.org/ziglang/zig/src/tag/0.17.1/lib/std/Io/Threaded.zig).

## Limits

- The simulation sends 17% to 22% of jobs to workers at 36 jobs. The live builds sent 2.4%. It leaves out the time Zig spends between compilations, the result directory and the one-second wait for a cold gateway. All of them lower the number of jobs that overflow.
- Client compile times do not grow when the client is busy. Real ones do.
- The protocol asked for identical repeated runs. 19 of 180 conditions differed slightly, 18 of them with 64 workers, because simultaneous events can take turns in either order.
- One workload shape and one set of seeds.

## Reproduce

```sh
scripts/headless.sh go test ./internal/fleet -count=1 -v -run '^TestSimulatedShare$' -args -share-csv="$PWD/.scratch/simulated.csv"
```
