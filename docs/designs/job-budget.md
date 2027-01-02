---
kind: design
topic: how many jobs Zig may start and when the client repeats a worker's job
audience: contributors
status: in progress
---

# Give workers enough jobs without repeating them

## Goal

Use the spare capacity of every worker by default, from one worker to a whole fleet, without tuning. Keep the number of compilers on the client within its slots.

## Current behavior

`gust zig build` lets Zig start one job per client slot plus one per worker. In [live builds](../reports/worker-share.md) four workers then supplied 2% of the programs and 22 workers 18%. Larger limits raised the share and shortened the build. They also raised duplicate work: an idle client slot repeats a job as soon as a worker has it. With 22 workers and 120 jobs, 43% of client compiler time went into copies that a worker finished first.

## Design

### Job limit

**With workers, Zig may start four jobs per client slot.** A client with 32 slots gets 128 jobs, whether it has one worker or 22. The limit is never below one job per worker. Jobs beyond the client's slots wait in Gust for the first free client or worker slot.

- An explicit `-j` still wins. So do `--local` and `GUST_ROUTE=local`.
- A positive `GUST_WORKER_SLOTS` keeps its rule: client slots plus that number for every worker.
- CMake and Make keep their present limit. Nothing was measured for them.
- A project that starts many programs of its own keeps its present limit, as the next section explains.

*The factor of four is a proposal. [Stage 4](scheduling-experiments.md#stage-4-the-same-question-with-shorter-trips) has to confirm it on live workers.* In the simulation below it is as fast as or faster than a limit that grows with the number of workers.

### Tests and other programs of the project

Zig's job limit covers everything a build starts, also tests and code generators. Those never pass through Gust, so Gust cannot hold them back. **Enrolling a worker must not run more of them at once.**

Gust therefore asks Zig for the build graph before it chooses the limit. It counts the steps that start a program and that the requested build can reach. **If there are no more of them than today's limit, the larger limit is safe**, because that many programs is all there is. If there are more, the limit stays where it is today.

With 32 client slots and four workers, today's limit is 36. A build with one code generator and thousands of compilations gets 128 jobs. `zig build test` with 200 test programs keeps 36.

- Zig 0.17.1 writes the graph to a file and prints its path with `--print-configuration-path`. Zig keeps that file and uses it for the build itself, so `build.zig` runs once. A build script that Zig never caches runs twice.
- The question took about 10 ms with 4,096 programs.
- Gust reads the file itself and knows only the format of Zig 0.17.1. For Zig 0.16, a later version, or a file it does not understand, today's limit stays.
- Steps that only compile or handle files do not count. Any step type Gust does not know counts as a program.

Other ways do not work. Zig's memory limit covers only steps that declare their memory use. Zig starts test programs directly, without the compiler path that Gust replaces. Holding back compiler results until earlier tests end would miss tests that need no compilation.

### Jobs that Gust hands back to Zig

Gust cannot run some compiler calls and lets Zig run them. Today they do not count towards the client's slots, so a larger limit could start 128 compilers at once. **Each such call now waits for a client slot and keeps it until its compiler exits.** On Linux, Gust watches the compiler process through a [pidfd](https://man7.org/linux/man-pages/man2/pidfd_open.2.html). Other systems cannot do this yet and keep the present job limit. A call with `-fincremental` can stay alive between builds, so it takes no slot.

### Repeating a worker's job

**An idle client slot repeats a job only when its worker is overdue.** Overdue means twice the average time that workers of this build needed for a job. Until a first worker result exists, the client repeats a job at once, as today. A stuck or very slow worker therefore still cannot hold up the build.

Native compiler pools, such as Rust, keep their fixed delay of one minute. Both use the same timer, so [a fix for the Rust race](https://github.com/ywy50/gust/issues/196) changes only what happens after it fires.

## Settings

No new setting. `-j` sets the limit, `GUST_LOCAL_JOBS` the client's slots and `GUST_WORKER_SLOTS` the jobs per worker. Each overrides the automatic value.

## What the limit does not cover

A project with more test programs than today's limit gets no extra jobs in `zig build test`, so its workers stay less busy there. Compile the tests first with a step that does not run them, or pass `-j`.

A client with few slots cannot fill a large fleet. With four slots the limit is 16 jobs for up to 12 workers and one job per worker beyond that.

## Simulated effect

The [scheduler simulation](../../internal/fleet/share_test.go) runs no compiler, so it shows placement and not speed. Workers compile in 0.85 times the client's time, and copying adds 0.17 or 0.5 times. Each value averages both, with three sets of job lengths. The client repeats overdue jobs only. [All 432 rows](../reports/worker-share/budget.csv) also cover eight client slots, limits that grow with the workers, and repeating at once.

| Client slots | Jobs | Workers | One job per worker | Four jobs per slot | Six jobs per slot |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 32 | 36 | 1, 4 or 22 | 3.4 s | 3.4 s | 3.4 s |
| 32 | 192 | 1 | 10.2 s | 7.5 s | 7.0 s |
| 32 | 192 | 4 | 10.0 s | 6.0 s | 5.9 s |
| 32 | 192 | 22 | 7.1 s | 4.8 s | 4.4 s |
| 32 | 2,048 | 1 | 97.7 s | 65.9 s | 64.6 s |
| 32 | 2,048 | 4 | 90.8 s | 52.7 s | 48.6 s |
| 32 | 2,048 | 22 | 62.6 s | 29.5 s | 24.8 s |
| 4 | 256 | 4 | 46.5 s | 26.9 s | 20.5 s |
| 4 | 256 | 22 | 17.4 s | 26.9 s | 18.2 s |

**Small builds do not change.** When nearly all jobs fit on the client, every limit gives the same time.

**The limit never falls below today's.** A client with four slots and 22 workers gets 26 jobs today, and four per slot would be 16. Gust keeps the 26, so the last row stays at 17.4 s.

**Waiting for overdue workers cuts duplicate work.** With 32 slots and 2,048 jobs, compile time spent twice fell from between 3% and 30% to at most 3%. Build times changed by between 8% less and 4% more. The worst cases were 8% more with 192 jobs and 9% more with four client slots. In shorter builds more of it remains, because Gust first has to see a worker's usual time. With 192 jobs and 22 workers, four jobs per slot still spend 14% twice, down from 24%.

Recreate the table:

```sh
scripts/headless.sh go test ./internal/fleet -count=1 -run '^TestSimulatedBudget$' -args -budget-csv="$PWD/.scratch/budget.csv"
```

## Failure handling

A worker that fails still returns its job to the client at once. A client that loses its coordinator, or a cancelled build, releases every slot. If Gust cannot watch a compiler process, it releases the slot immediately and the build continues as it does today.

## Checks

- The limit for 1, 4, 22 and 300 workers, a small client, explicit `-j`, explicit worker slots and local routes.
- 200 small tests record how many run at once. With an enrolled worker that must match plain Zig at today's limit. Three programs next to a compilation get the larger limit. [The test](../../internal/app/job_limit_test.go) uses the real Gust and Zig.
- Gust's count of programs matches the graph that Zig prints as text. Damaged files change nothing.
- Never more compilers than client slots, counting calls that Gust hands back.
- A worker that never answers is overtaken after twice the average. A worker on time is not.
- The [Scheduling page](https://ywy50.github.io/gust/?tab=scheduling) replays the same decisions as the scheduler.
- Live builds on 1, 4, 16 and 22 workers before the default changes.

## Implementation steps

1. ~~Hold compiler calls that Gust hands back within the client's slots.~~ Done on Linux.
2. ~~Repeat a worker's job only when it is overdue.~~ Done, simulated only.
3. ~~Start four jobs per client slot, unless the project starts many programs itself.~~ Done. The factor is simulated only.
4. Confirm or change the factor of four with live builds.
5. Publish the live result on the Pages experiment tabs, then merge.

## Measurement

**Registered 2027-01-03. Nothing here has run.**

- **Which limit.** [Stage 4](scheduling-experiments.md#stage-4-the-same-question-with-shorter-trips) compares fixed limits on a revision without this change. Keep the factor of four if 120 jobs on 22 workers, and the nearest measured limits on 16, 4 and 1 workers, are within 10% of the fastest limit there. Otherwise choose the factor that is, or keep today's default.
- **Which repeat rule.** Compare this change with the stage 4 binary, both with an explicit `-j128`, on 22 and then 4 workers. Only the repeat rule and the hold on returned compiler calls differ, and this project returns none. Two pairs per size, the second in reverse order.
- **Prediction.** Lost client compiler time falls below 5% of all client compiler time. It was 43% at 120 jobs. Elapsed time changes by less than 10%.
- **Evidence against it.** At least 5% is still lost, or a pair takes at least 10% longer. Then the client keeps repeating at once.
- **The default itself.** One build per size with no `-j`. Its trace must show 128 jobs offered, no more than 32 client compilers and files that match plain Zig.

## Out of scope

Limits for CMake and Make, Zig's own tests, and cancelling a worker's compiler after the client won.
