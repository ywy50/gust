---
kind: design
topic: comparing compilation and cache scheduling policies
audience: users, contributors
status: planned
---

# How should Gust choose between compiling and fetching?

## Goal

Find the quickest way to finish a correct build under a given workload and cache state. Report the extra processor time and network traffic it costs. A high cache-hit rate or a busy worker can accompany a slower build.

This is a **prospective experiment**, written on 2027-01-02 after the 309-program pilot and during trial 8. It makes no claim to have predicted those results. It does not change the [sustained compilation study](sustained-compilation.md) or qualify any existing run for its 100 pairs.

## Current behavior

The [current scheduler](scheduling.md#discover-verified-zig-results) accepts a verified client hit first. A free client can start compiling before opening an SSH gateway. Otherwise Gust may find a remote result, submit new work or race an outstanding worker. The [earlier measurements](../research/zig-and-scheduling.md#distinguishing-a-scheduling-change-from-cache-reuse) changed several things together. They can suggest explanations to test.

## Design

Change **one decision** at a time. Keep version, compiler arguments, input graph, machine assignment, client capacity, worker slots, transport, cache validation and fallback identical within a comparison. A control build with workers off estimates the local cost for the same code.

| Hypothesis | Comparison within a matched input | Evidence against the prediction |
| --- | --- | --- |
| Automatic distribution shortens the first build of new code. | Current automatic policy versus workers off, both without prior results for the numbered programs. | An equal or longer typical automatic build. Count where each result came from even if every result was local. |
| Looking up verified worker copies shortens a rebuild when the client store is empty. | Same automatic scheduler with directory reads enabled versus disabled. Preserve normal on-submission worker cache hits in both. | A higher hit rate with equal or longer typical rebuilds. Fewer hits also contradict the proposed reuse mechanism. |
| Opening a gateway to look for copies while a local slot is free pays for itself. | Current free-slot-first rule versus looking up a copy first. Compare an unopened gateway and an already connected one separately. | Extra setup or lookup time outweighs avoided compilation. Separately report the no-copy case. |
| Racing a worker reduces long waits at the end of a build. | Current idle-client race versus no speculative local copy. Keep ordinary local fallback enabled. | No decrease in the 95th percentile of build times, or no observed race to test the mechanism. Report duplicated CPU and transfer bytes even if the tail improves. |

Start with the first two questions. The **primary comparison** for a policy change is directory reads on versus off on an empty-client rebuild. The rest are diagnostic until separately registered for confirmation. Keep worker-first placement as a diagnostic and label it explicitly. It cannot establish how automatic mode behaves.

### Match the initial state

1. Use the [documented JSON parsers](../reports/zig-workloads.md). Vary program count with code per program fixed, then vary code at fixed count. Keep binary optimization identical within each contrast. Run a representative real project separately before making a general recommendation.
2. Let the unchanged automatic scheduler build each new input once. Record the accepted source of every action, observed losing attempts, actual worker cache contents and directory generation. Do not select favorable placements or place extra results on workers.
3. For a controlled comparison, preserve that naturally produced state in private study storage. Restore identical isolated copies for each variant. Check the per-worker key sets, directory and connection state before timing. Keep the shared toolchain state identical and preserve real user caches. If these conditions cannot be verified, report the difference and keep that observation exploratory.
4. Compare three cases separately. New code has no numbered copies anywhere. A new checkout has no client results and keeps the original worker copies. A local restore keeps Gust results and removes the project's Zig cache and installed outputs. A new checkout is not a first compilation.
5. Use a new input per pair. Randomize which variant runs first in balanced blocks and commit the order and random seed beforehand. Run one build at a time. Do not change the policy, workload or outcome definition after seeing timings.

## Settings

No user-facing flags change. Use an experimental build for comparisons that the shipped settings cannot isolate. Before collecting results, commit a run manifest with both Git revisions, the verified one-decision diff, compiler and tool versions, project generator and seeds, machine and connection settings, baseline cache inventories, measurement boundaries and analysis code. Keep private machine identities out of published data.

## Failure handling

Preserve every attempt, including timeouts, incorrect outputs, unexpected retries, missing counters and all-local builds. A wrong output disqualifies a policy. A missing observation is unknown. A build that never exercised the changed path cannot confirm the mechanism. Never silently substitute a new pair for a failed one. Continue investigating and collect new evidence with documented amendments.

## Implementation steps

1. Add isolated snapshots and a test-only switch for one policy difference. Verify that identical policies give identical scheduled inputs and valid outputs under a deterministic worker fixture.
2. Record queue time, connection setup, directory read, transfer, compile and restore spans per job. Count all traffic, including interrupted attempts. Keep the end-to-end clock independent of the sum of overlapping spans.
3. Publish the run manifest and analysis tests. Use pilots to estimate variability. Reserve new input seeds for confirmation and freeze the comparison before running it.
4. Publish the paired observations, uncertainties, unfavorable cases and the conditions where the policy changes the outcome.

## Checks

Require byte equality and matching program exits against plain Zig. Verify traces, per-worker execution, cache provenance and bytes from both endpoints. Exercise missing, damaged and stale copies, worker loss, empty directories, a full client and a newly free slot. Check the same inputs and starting state before comparing timings. Test that changing a policy cannot silently alter any other setting.

## Measurement

The observation is **one matched pair of whole builds**. A thousand programs inside one build still give one timing per variant. Use monotonic elapsed time from starting the build command through its exit. Record it before verification. Include scheduling and transfer time. Keep generation, restoration of the starting state and post-build correctness checks outside that interval.

For each pair report candidate seconds minus control seconds, so a negative difference favors the candidate. Report the median paired difference and its 95% interval, median and 95th percentile of each arm, wins, losses, ties and failed runs. Resample whole paired blocks within each workload and state, preserving order within blocks. Publish the resampling seed and replicate count. Do not pool different cache states or machines. If the interval crosses zero, report the direction as unresolved. Shared hosts and repeated cache history limit generalization.

Record full client and worker CPU seconds, peak memory, total bytes, retries, discarded CPU and results by machine. Give hits over all eligible actions, worker hits over worker completions and recoveries over the results originally supplied by workers. A zero denominator is unavailable. Preserve the counts behind every ratio.

Set the smallest useful time difference and resource budget in the manifest before confirmation. Estimate the required number of independent blocks from pilot variability and check sensitivity to order. The existing 100-pair discovery commitment is separate. No fixed count guarantees significance. If one policy is faster but uses more resources, report the trade-off explicitly and keep both available for evaluation. Timing never gates correctness.

## Why workers supply under 1%

**Registered 2027-01-03, before collecting any data for this section.** It explains the [8,192-program result](../reports/json-66.md), where four workers supplied 77 and 70 programs. It is a diagnostic. It cannot qualify the [100 pairs](sustained-compilation.md).

### Known before registration

These observations shaped the hypotheses, so they cannot confirm them.

- A 36-job budget with 32 client slots predicts up to 4 of 36 results from workers (11.11%) if every slot stays busy at the same rate. The builds reached 0.94% and 0.85%.
- In the published [one-second samples](../reports/cache-discovery/observed-8-baseline.jsonl), 32 numbered compilers were alive in about 1% of scans for plain Zig and workers off, and in about 12% for automatic routing. The client was rarely full.
- An earlier [`-j64` diagnostic](../reports/sustained-compilation.md#did-allowing-more-jobs-at-once-help) on 1,024 smaller programs sent far more jobs to workers, and the client won 336 and 334 of those races. Workers supplied 4.30% and 1.37%.
- Zig 0.17.1 limits concurrent steps with [`setAsyncLimit`](https://codeberg.org/ziglang/zig/src/tag/0.17.1/lib/compiler/Maker.zig). At the limit, [`groupAsync`](https://codeberg.org/ziglang/zig/src/tag/0.17.1/lib/std/Io/Threaded.zig) runs the next step on the thread that hands out work. No new independent step starts until that one ends.

### Hypotheses

| Explanation | Prediction | Evidence against it |
| --- | --- | --- |
| **Budget.** 36 graph jobs expose too little work. | Raising only Zig's job count raises the worker share to at least 25% of numbered programs. | The share stays below 25%, or the default budget already leaves jobs queued while worker slots are idle. |
| **Feeding.** Zig hands out work in waves, so client slots empty before new jobs arrive. | With the default budget, jobs wait for a slot only briefly and idle client slots coincide with an empty queue. A steady feeder at the same budget gives a much larger share. | The steady feeder gives a similar share. |
| **Racing.** A free client slot repeats a job that a worker already holds. | Most assigned jobs are raced and the client wins most races. Without racing, the share rises at the same budget. | Few assigned jobs are raced, or the share does not change without racing. |
| **Connection and transfer.** Setup and copying outweigh compilation. | Connection, send and receive spans exceed the worker's compile span for most assigned jobs. | Those spans are a minority of the time a worker holds a job. |
| **Worker limits.** Streams or compile slots on workers are full. | Jobs wait in the worker's compile queue, or no connected stream is free when a job is ready. | Connected streams are idle while jobs are queued. |
| **Slow workers.** A worker needs longer per compilation. | The worker compile span exceeds the client's for the same kind of program. | The spans are similar. |

Several explanations can hold together. Report each verdict separately.

### One change at a time

The primary contrast changes **only Zig's job count**, from the default to 64 through an explicit `-j64`. This equals 32 client slots plus the eight streams that Gust allows by default on each four-CPU worker. Client slots, routing, racing, worker streams, compiler arguments and inputs stay fixed. An explicit job count is a diagnostic and never qualifies default behavior.

Secondary contrasts run only in the simulation. One replaces Zig's wave feeder with a steady feeder. Another disables racing. Each keeps the other settings at their defaults.

### Stage 1, simulated

Run the real [pool](../../internal/fleet/route.go) on a simulated clock. No compiler, connection or network is involved, so it cannot show a speedup.

- **Inputs.** 2,048 independent jobs with seeded, uneven compile times averaging one unit. 32 client slots and 1, 4, 16 or 64 workers with four compile slots and eight streams each. Worker compile time is 1, 1.5 or 3 times the client's. Transfer adds 0, 0.1 or 1 unit.
- **Budgets.** The default, local slots plus eight per worker, and twice the second.
- **Report.** Worker share of accepted jobs, idle worker compile slots while the build runs, work compiled twice as a share of all compile time, and the peak number of client compilers. Every combination appears in the published table.
- **Repetition.** The clock and inputs are deterministic. Run each combination once and require an identical second run. *Deviation: goroutines waking at the same simulated instant can take turns in either order, so the test reports repeated runs that differ and does not fail.*

### Stage 2, live

**Amended 2027-01-03, before any live build.** Gust reaches the four workers directly from the client, without an SSH gateway. The [8,192-program builds](../reports/json-66.md#setup) used a gateway, so this stage tests the same explanations under a different connection. With a direct connection Gust searches the result directory before using a free client slot, and it opens workers without the [one-second gateway wait](scheduling.md#short-zig-queues-on-a-cold-gateway). Any build through a gateway is a separate exploratory condition and never joins these blocks.

**Second amendment 2027-01-03, after stage 1 and before any live build.** In the simulation, 64 jobs still gave slower workers almost nothing because the client repeated their jobs, while 128 jobs did help. Each block therefore gains a fifth route, automatic with `-j128`. The primary contrast stays the default against `-j64`. The same amendment adds the references and observers below.

- **Workload.** 1,024 programs with 66 JSON fields, `-Doptimize=small`, Zig 0.17.1, using the [generator](../../scripts/projectcheck/json_workload_test.go) of trial 8. Fewer programs than trial 8 keep each exclusive hold of the client under 15 minutes. Every build gets a new seed from 900,000,000 in steps of 97, a new checkout and an empty client store. Zig's global cache and worker stores persist.
**Third amendment 2027-01-03, before any live build.** More workers became available, so stage 3 adds the worker count as a separate factor. Blocks 1 to 3 still use four identical workers and remain the primary comparison. The first pilot runs on one worker, and a second pilot on four workers precedes block 1. Every build also records total client memory, the number of client processes and the bytes sent and received.

- **Pilot.** One automatic build with default settings. It must produce a complete trace with the new spans and outputs that match plain Zig. Worker compilations are counted for each enrolled worker. A build with none stays in the record.
- **Blocks.** Three blocks of four routes: plain Zig, workers off, automatic with the default budget and automatic with `-j64`. The first block uses that order, with `-j128` last, and each later block starts one route further along.
- **References.** A plain Zig build with the same seed follows each Gust build, and every installed file must match it. These references are timed and published too. They are not the plain route of the block.
- **Observers.** The [five observers](sustained-compilation.md#observer-evidence) sample compiler CPU on the client and on each worker during every build.
- **Record.** Before checking outputs, save elapsed time, CPU time, peak memory, I/O and exit status. Save the load averages of the client and, where readable, of each worker before and after each build. Other projects may use the same hosts, so **elapsed times are exploratory** unless every recorded load stays low.
- **Primary metric.** New worker compilations accepted by the build divided by 1,024 numbered programs, per build.
- **Per job.** Queue length on arrival, time waiting for a slot, connection, sending, worker queue, compile, receive and restore spans, whether the job was raced and who won.
- **Races.** For every job that a worker held: whether the client started a copy, how long the worker had the job by then, who finished first, and what the losing copy cost in client CPU time or worker compile time. Blame racing only after checking two simpler causes on the same jobs. Compare worker and client compile spans for slow workers. For late results, compare sending, staging, queueing and receiving with the compile span, and count lost jobs whose worker compile took no longer than the client's.
- **Analysis.** The block is the unit. Report all values, the three paired differences and their range. Three blocks cannot support an interval or a typical speedup. Keep failed and local-only builds.

**Deviation 2027-01-03.** The one-worker pilot, block 0, overlapped with a connection check of all workers and with VM launches from the same client. Its timings are disturbed and size nothing. Its placement, output and trace checks stand. It also predates the race spans above. Block 30 repeats it with a new seed.

### Stage 3, more workers

**Deviations 2027-01-03, before any stage 3 build.** This stage first declared 64 workers. The provider account reached its limit for running VMs, which leaves 22 identical workers. It then started with one worker. The owner wants the whole fleet used, so the largest size now runs first and one worker last. [Stage 2](../reports/worker-share.md) is complete, and its rates size the builds below. One block of the earlier plan, number 11 with one worker, started while it was being replaced. Its workers-off route and reference finished, and its default route was stopped before it left a timing. Other work used the client at the same time, so the attempt is published as incomplete and disturbed and sizes nothing. The first version of this paragraph wrongly said that no earlier block ran.

**Question.** Which default job budget is right from 1 to 22 workers without tuning, and what limits the build there? Each worker has four CPUs, so 22 workers offer 88 CPUs next to the client's 32.

- **Sizes and order.** 22, 16, 4, then 1 worker. Each smaller set is part of every larger one, and the four workers are those of stage 2.
- **Budgets.** Four rules, each starting from the 32 client slots. *Default* adds one job per worker. *CPUs* adds the workers' CPUs. *Slots* adds the jobs a worker may hold by default, twice its CPUs. *Double* is twice the *slots* budget. Each size also runs with workers off.

| Workers | Programs | Default | CPUs | Slots | Double |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 22 | 4,096 | 54 | 120 | 208 | 416 |
| 16 | 4,096 | 48 | 96 | 160 | 320 |
| 4 | 1,024 | 36 | 48 | 64 | 128 |
| 1 | 1,024 | 33 | 36 | 40 | 80 |

- **Demand.** In stage 2 a worker compiled a program in about 1.15 s and the client in about 1.45 s. 22 workers can therefore finish about 77 programs per second and the client 22. At 99 per second, 1,024 programs last about 10 s and 4,096 at least 41 s. Compare budgets within one size only, because the program count differs between sizes.
- **Order within a size.** Repetition 1 runs workers off, then the budgets from small to large. Repetition 2 reverses that.
- **Sharing the client.** *Deviation 2027-01-03, after two routes at 22 workers.* Several other projects need the client, and a reference build doubled each exclusive hold. Workers off and the default budget at 22 workers still ran together with their references. From the third route on, only the timed build runs alone. Its output check and its reference run next to other work, so those references have no usable times. At least 10 minutes of other work separate two timed builds. Every record keeps the client load before and after its build, and that load can be high because other work has just stopped.
- **Stopped early.** *Deviation 2027-01-03, during the third route.* This stage ends after workers off, the default and the *CPUs* budget at 22 workers, one build each. Other work needed the client, and two changes to worker jobs and Zig builds were about to merge. The *slots* and *double* budgets, the sizes 16, 4 and 1 and the second repetition never ran here. [Stage 4](#stage-4-the-same-question-with-shorter-trips) asks for them again. The finished builds stay published as they are, and no rule is chosen from them.
- **Prediction.** With 22 workers, *CPUs* takes at least 25% less time than the default, and *double* takes at least 10% less than *CPUs*, because Zig hands out work in waves and needs a longer queue than there are free slots.
- **Evidence against it.** A smaller gain in either comparison, or a slower build with the larger budget.
- **Choice.** Take the smallest rule whose elapsed time is within 10% of the fastest at every size, if the client never runs more compilers than its 32 slots. If no rule qualifies, report that and do not change the default.
- **What limits it.** For each build report the ready queue, client CPU time outside compilers, peak client memory and processes, bytes sent, connection setup, and the share of worker compile slots in use. Name a limit only if its measure grows where the gain stops.
- **Observers.** With more than four workers only the client is sampled. Worker use comes from the compile spans that workers report.

Two repetitions show direction and spread only. Report every build.

### Stage 4, the same question with shorter trips

**Registered 2027-01-03, before any build on the new revision.** Nothing here has run.

**Why again.** In stage 3 a worker job took about 0.74 s longer than its compilation, and the client won 56% of races at the default budget. [Pull request 163](https://github.com/ywy50/gust/pull/163) is meant to remove two of the three round trips per job. [Pull request 160](https://github.com/ywy50/gust/pull/160) changes how Gust runs Zig builds. Both can change which budget is right, so every budget has to run on one revision.

- **Revision.** [`6ec7f3c`](https://github.com/ywy50/gust/commit/6ec7f3cb00d8), recorded 2027-01-03 before the first build. It is `main` with pull request 163 merged, plus the tracing of this study, which `main` did not have yet. It changes no scheduling decision. It does not contain pull request 160. Workers speak protocol 10. All builds of this stage use that binary.
- **Blocks.** 61 to 64 repeat the sizes, programs, budgets and order of blocks 41 to 44 with new seeds: 22, 16, 4, then 1 worker. Each block runs workers off, the default, *CPUs*, *slots* and *double*. Workers off is included because the new revision needs its own baseline. Block 61 runs first and is reported alone as one round.
- **Main comparison.** The budgets within a block. The prediction, the evidence against it, the choice of a rule and the list of limits are those of stage 3.
- **Second comparison.** Block 61 against block 41 for workers off, the default and *CPUs*. These are single builds at different times on two revisions that differ in more than the round trips. Describe the difference and do not assign it to one change.
- **Prediction for shorter trips.** At 22 workers and the default budget, the median time a lost worker job spends outside compilation falls from 744 ms to under 350 ms, and the client wins fewer than 40% of races instead of 56%.
- **Evidence against it.** Either number stays above its limit.
- **Sharing the client.** As at the end of stage 3: only timed builds run alone, and references have no usable times.
- **Running and stopping.** The blocks take hours, so they run as one detached process group. Its number and a stop script stay with the private study files. Stopping ends the whole group and closes the worker sessions. A build that is cut off leaves no timing. Note it here as an incomplete attempt and repeat that route.

### Run the live stages

The [manifest](../reports/worker-share/manifest.json) fixes the worker count, routes and seeds of every block. The number of enrolled workers must match the block, each reached directly and with four CPUs. Every build starts without open worker sessions. Prepare the binary and the observer once:

```sh
mkdir -p .scratch/share
make build
CGO_ENABLED=0 go build -trimpath -o .scratch/share/cpusample ./scripts/projectcheck/cpusample
```

Run the pilot:

```sh
GUST_HEADLESS_MEMORY=10G GUST_HEADLESS_TASKS=6000 scripts/headless.sh go test ./scripts/projectcheck -count=1 -v -timeout 14m -run '^TestWorkerShare$' -args -share-live -share-block=0 -share-dir="$PWD/.scratch/share" -live-fields=64
```

Then run the other blocks one at a time by changing `-share-block`: 30 for the repeated pilot, 10 for the four-worker pilot, 1 to 3 for stage 2, 41 for stage 3 and 61 to 64 for stage 4. Add `-share-position=0` to run only the first route of a block, and so on, which keeps each hold of the client short. On a shared client, `-share-queue=COMMAND` names a program that waits for its turn and then runs its arguments. The runner passes it `--exclusive` for the timed build only. Use `-timeout 0` with it, since the wait counts towards the limit. The program count comes from the manifest. Each appends to `builds.jsonl`, `samples.jsonl` and `jobs.csv` in the study directory. A failed block stays in those files. Without `-share-live` the command uses stand-in workers on the client, which checks the runner and measures nothing useful.

### Decision

Change the scheduler only if one explanation survives its contrary evidence in both stages, and the change raises the worker share in the simulation without raising the peak number of client compilers above the local slots. Otherwise publish the diagnostic and stop.

## Out of scope

Inferring an optimal policy for unmeasured workloads or a million physical machines from four VMs. A simulated scheduler test measures a different question.

## Open questions

Which workloads represent the actual mix of builds? What additional CPU and network use is acceptable for a given reduction in waiting time? Until those choices are justified, show the fastest correct option at each observed resource cost without claiming a universal winner.
