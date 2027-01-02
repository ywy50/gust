---
kind: design
topic: sustained distributed Zig compilation
audience: users, operators, contributors
status: in progress
---

# Can one build keep the client and four workers compiling together?

## Goal

Find a workload that naturally distributes a substantial share of new compilation. Only then measure how often discovery helps another checkout of the same code. Publish the [pilot](https://ywy50.github.io/gust/?tab=sustained) before the first run.

**Collect the evidence from the first build.** A failed threshold means increase demand and measure again. The thresholds govern only the 100-pair comparison. This follow-up supersedes the old rule that delayed CPU measurement and ended the pilot at a fixed size.

## Current behavior

The [earlier study](../reports/worker-cache-discovery.md#where-the-work-ran) completed new work on multiple VMs in some first builds. With discovery, workers produced 229 of 16,282 newly compiled results. [Job capacity and CPU accounting](../research/zig-and-scheduling.md#measuring-simultaneous-compilation) explain why a bigger project alone may leave the distribution unchanged.

## Design

### Follow-up with measurements on all five machines

**Question.** When one ordinary Zig build has more work ready than the client can process, are the client and all four workers compiling together, and do the workers deliver at least one quarter of the new programs that the build uses?

1. **Measure before placing work.** Start a separate observer on the 7950X client and each of the four Sortie VMs on the X570 host. Verify that all five observers respond and can distinguish a numbered Zig compiler from unrelated processes. Keep them running from before each Gust invocation through its last result. Record zero activity as zero and a missing observation as missing. No worker result is needed to collect or publish data.
2. **Size the first build.** The [calculation](../research/zig-and-scheduling.md#measuring-simultaneous-compilation) gives at least 4,387 programs for two minutes at the fastest previously observed rate. Start at 8,192 independent JSON programs. This is the first data point. There is no final size or maximum number of attempts.
3. **Keep the comparison fair.** Run a pair at each load, alternating which version goes first. Use the same graph and input complexity on each version, distinct seeds 97 apart and new keys each time. Use the versions and cache policy below. Keep all scheduling settings at their defaults. Check installed files and exits against plain Zig. Never slow the client, force placement, preload results or discard runs. Record failures separately and repair instrumentation if needed.
4. **Measure the full build.** Report each machine's compiler CPU in common one-second intervals, the number of distinct numbered compilers observed, accepted client and worker results, client wins against workers, hits, misses, retries, bytes, CPU time and elapsed time. Include per-machine zeroes. A compiler seen running on a worker and a worker result accepted by the build answer different questions. Preserve both.
5. **Increase the load.** When either build runs out of work before the target observation time, at least double the program count and recalculate from the faster measured rate. When both have long queues but still miss the requirements, increase the useful computation in each program. Scale the number of independent programs as needed to sustain the observation time. Measure each change on both versions. If the number of simultaneously ready jobs is limiting, test more independent ready work within one project. Record any change to project structure separately. An explicit job count is a diagnostic only. Never use one to qualify default settings.
6. **Verify the result repeatedly.** At a qualifying workload, run three additional matched pilot pairs with new inputs. A miss returns to workload development with all observations preserved. When all six builds pass, freeze the workload for the 100 fresh pairs. A clock deadline per command protects the machines. If a command times out, preserve the partial evidence and address the cause before continuing. A timeout cannot complete the study.

### Register the prediction before a new pilot

The first eight [workloads](../reports/cache-discovery/workloads.jsonl) predate the structured hypothesis field. Retain their recorded definitions. For the questions and the limits of interpreting them after the fact, see [what the comparisons test](../reports/zig-workloads.md#what-the-comparisons-test).

Beginning with the next trial, append a `plan` object to the workload row. Write a testable `hypothesis`, its `alternative`, the single `change`, the `controls` held fixed, the primary `metric` with a unit and denominator, the expected `prediction`, the `contrary` result and the `analysis` including repetitions, ordering and uncertainty. The common protocol above supplies hardware, compiler revisions, seeds, timing and validity checks. Commit the declaration before starting the build. A changed hypothesis takes a new trial number. Keep earlier observations intact.

The live runner reads the committed declaration and checks its workload against the command before starting a compiler. The publication checks require the same fields and regenerate source sizes from both seeds. Reviewers still assess whether the comparison actually isolates the proposed cause. A structured declaration alone cannot establish that.

### Measured baselines

The [old pilot](../reports/sustained-compilation.md) discarded plain Zig timings. They cannot be reconstructed from its Gust timings. Remeasure from the start. Use the same Zig 0.17.1 tool and optimization on a new checkout with new project and Gust caches for every route. Retain the shared global Zig cache and enrolled workers' stores. Run sequentially on the same initiator. Capture command time before checking files. Store verification separately. Check the installed bytes and all program exits against plain Zig. Record any incompatibility of a historical version.

| Comparison | Question |
| --- | --- |
| Plain Zig and [03b9bde](https://github.com/ywy50/gust/commit/03b9bdea11bb2672c3e779efd9ae6751a252966c) | What is the cost without Gust and on the last Gust version before distributed compilation? |
| Local-only and automatic on each of [e84b960](https://github.com/ywy50/gust/commit/e84b9606fcc71e968751a863264f1da10906c3da) and [4b3a397](https://github.com/ywy50/gust/commit/4b3a39732bab0bec256472e16266194f8c478abd) | How much time did distribution save on the same revision and identical inputs? |
| Automatic on the two discovery revisions | How does discovery change placement and traffic with equivalent, distinct input keys? |

For each version's inputs, time plain Zig, historical Gust, local-only Gust and then automatic Gust. Use the historical binary only on the client. Never prime worker caches with any reference run. Keep the plain reference and local controls separate from the automatic qualification checks. Report baseline elapsed divided by automatic elapsed. One observation measures one build and cannot establish a typical speedup. A missing or unverified baseline blocks a speed claim, never the collection of other measurements.

### Observer evidence

The [observer](../../scripts/projectcheck/cpusample/main.go) reads process counters on the client and the four enrolled VMs. It identifies numbered Zig executable compilations by command, program name, compiler file size and process lifetime. It emits program numbers and counts. No arguments, paths or machine identities leave the observer. Do not run another copy of the numbered fixture on the same machines at the same time.

Each controller request marks one second. The client samples for 950 ms. Each VM samples for 650 ms because the [observer connection](../../scripts/projectcheck/instrumented_test.go) took about 250 ms for a round trip during setup. These are separate measurement connections. Their latency does not measure Gust's worker protocol. Between requests each observer continues to sample. It separates those extra ticks from ticks inside the request. The process scan interval is about 20 ms plus the cost of a scan. All five systems report 100 CPU ticks per second.

Report both the elapsed time of each command and the time covered by the samples. Track CPU over the entire command with the child process accounting on the initiator. Sampled compiler CPU includes only increments from processes seen in successive scans, so it can undercount short jobs and the first and last fractions of a job. Use all increments including the ones between requests for per-machine totals. Count only increments inside the bounded requests toward simultaneous use. If any response misses its one-second deadline, that interval earns no credit. Keep the measurements visible. A scan showing 32 concurrent numbered compilers and 85% CPU use over a second describe different things.

Track client saturation and allocation separately. For each worker report jobs won, observed compilations and jobs that the client finished first. Check for ready work waiting when all local slots are occupied. The separate [allocation experiment](large-fleets.md#allocation-under-load) measures whether ready jobs reach available machines as the fleet grows.

Count CPU time for the trial's numbered Zig compiler processes. Identify each process by process ID and start time. Compare samples using elapsed monotonic time, with request and reply bounds for alignment. Count only work attributable to the same one-second window on the controller. Sampling can miss short jobs and partial lifetimes. Report those limits and keep uncertain time out of the qualifying count. Reject a missing observer or a trace that disagrees with output verification.

For each build, use the complete numbered-compilation interval. At least 30 full seconds must be available. In at least half of all full seconds the client must use 85% of 32 logical CPUs for compilation and each VM must use at least half a CPU for compilation **in that same second**. Each VM must also supply a new accepted program, with workers supplying at least 25% of the numbered programs together. Apply the requirements separately to both versions. Never add together different machines' busiest seconds, different trials or different versions.

### Increase work per program

Keep input size and project width separate. The initial workload parses a two-field JSON record. If it lasts at least two minutes but misses the requirements, add typed numeric fields to that record. Parse each field and check a weighted sum against an independent value generated by Go. Keep the shared imports and exit values. This adds real parser and validation code to compile. Use the same settings and check every output for each version.

Start with 64 additional fields. Calibrate with plain Zig outside the comparisons. Size the project for at least two minutes of ready work, using the measured cost per action and the full CPU count. Require at least one build's worth of work for the client and workers together. Keep the calibration costs, exact field count, program count and total input bytes. Increase the field count further if the individual jobs are still too light. No calibration, explicit job setting or smaller control qualifies a previous workload.

Use the [cost probe](../../scripts/projectcheck/json_workload_test.go) to compare the original and larger programs on an otherwise idle client. The probe records timing before checking every program exit. It has no workers. The subsequent measured pair uses the full four-route protocol, with `-live-fields=64` and a new `-live-trial` number.

```sh
for fields in 0 64
do
  GUST_HEADLESS_MEMORY=12G GUST_HEADLESS_TASKS=3500 scripts/headless.sh go test -timeout 20m -count=1 -v -run '^TestCalibrateLoad$' ./scripts/projectcheck -args -calibrate-load -live-programs=128 -live-fields="$fields"
done
```

### More work at the original width

Trial 8 repeats the first timed project's 8,192 independent programs and small optimization with 66 fields instead of two. The [calibration](../reports/compilation-cost.md) indicated about 1.73 times as much CPU work on a second machine. Measure the actual increase on this client. The same [four routes](#measured-baselines) run on each version with new inputs, first with discovery and then before discovery. Do not alter the scheduling defaults.

In the [prepared study directory](#measure-the-follow-up), run and import the initial comparison. Measure each version on the five machines and check all outputs. At least 2,048 numbered results must come from workers on each version to meet the share requirement. Keep the [simultaneous CPU requirement](#observer-evidence) independent of that count.

```sh
GUST_HEADLESS_MEMORY=12G GUST_HEADLESS_TASKS=3500 scripts/headless.sh go test -timeout 3h -count=1 -v -run '^TestInstrumentedLoad$' ./scripts/projectcheck -args -live-load="$PWD/.scratch/cache-study" -live-trial=8 -live-programs=8192 -live-fields=64
scripts/headless.sh node scripts/cache-collect.mjs .scratch/cache-study 8
```

After both initial observations pass output verification, measure the [same inputs again](#rebuilds-after-distributed-compilation) in reverse version order. The two cache states test reuse regardless of the worker share on the first build. Only the initial builds contribute to pilot qualification.

```sh
GUST_HEADLESS_MEMORY=12G GUST_HEADLESS_TASKS=3500 scripts/headless.sh go test -timeout 3h -count=1 -v -run '^TestInstrumentedLoad$' ./scripts/projectcheck -args -live-load="$PWD/.scratch/cache-study" -live-trial=8 -live-programs=8192 -live-fields=64 -repeat-cache
scripts/headless.sh node scripts/cache-collect.mjs .scratch/cache-study 8 --replay
make pagescheck
```

### Fewer large programs

**Do workers help when a project has fewer, more expensive programs?** Keep this comparison separate. The [older test](../research/zig-and-scheduling.md#measuring-simultaneous-compilation) used a different client limit. Use normal automatic scheduling and all 32 logical CPUs. Start with 16 independent programs parsing 66 typed JSON fields, using Zig's fast release optimization. A project narrower than the client may leave all workers idle. That is a result worth measuring.

Use the same two revisions, four timed routes, five observers and output checks. Measure one pair at 16 programs, then a second pair at a size calculated from measured plain Zig CPU. Estimate the cost of adding one program from plain builds at two widths, including the same six supporting jobs in each. Target the CPU seconds of the 8,192-program plain build, allowing at least one full wave of client and worker jobs. Report the actual CPU difference instead of assuming the workloads match. Keep an unreliable estimate visible and recalibrate with a larger sample. If measured duration is too short to assess overlap, scale up.

Compare the fraction of programs used from each worker, CPU activity together, client wins, hits, misses, both kinds of traffic, elapsed time and peak memory. A change of optimization mode affects code generation, so attribute speed differences between worker settings only within the same workload. Do not pool these builds with the original pilots.

The [cost calibration](../reports/compilation-cost.md#calibration-for-fewer-large-programs) showed that the first 66-field choice was still relatively inexpensive. Keep that 16-program control. Also run 16 programs with 256 additional fields. Use that heavier shape to size the overflow case. The peak observed in calibration was 635,168 KiB. With 32 local slots that projects to about 19.4 GiB before other processes. Use a 26 GiB headless scope for all routes in the 256-field comparison while keeping the 3,500-task limit. Check available memory before launch. Preserve ordinary compiler parallelism. This changes the safety limit for this separate workload only.

Trial 4 measures the same large programs at 32, one per client slot, with the same six supporting jobs. This is the second calibration width on the actual client. Keep the complete set of controls and observations, including any brief spillover from supporting jobs. Estimate incremental cost from the difference between the mean plain CPU times at 32 and 16, divided by 16. Subtract the implied fixed CPU cost from the two-field 8,192-program mean, divide by the incremental cost and round up. Use at least 48 programs for the overflow case. Compare measured costs after the run.

The measured means at 16 and 32 were 183.451 and 490.573 CPU seconds. The linear model gives 19.195 seconds per additional program with a physically impossible negative fixed cost of −123.671 seconds. Retain those measurements. Trial 5 doubles the width again to 64 programs and repeats all controls. That puts more ready work in the graph than the initial budget of 36 jobs. For the matched case, use total mean CPU time per program at 64, including overhead, and round the resulting count up. Compare the actual difference to the 4,961.595 CPU seconds of the 8,192-program reference.

The [first](../reports/cache-discovery/observed-5-baseline.jsonl) and [second](../reports/cache-discovery/observed-5-candidate.jsonl) plain builds at 64 programs took 1,133.583 and 925.197 CPU seconds. Their mean of 1,029.390 divided by 64 gives 16.084 CPU seconds per program including overhead. Trial 7 therefore uses ceiling(4,961.595 / 16.084) = 309 large programs. Measure the actual cost ratio and leave both estimates visible. Trial 8 keeps 8,192 programs with 64 additional fields each to compare complexity at a fixed width. Both workloads use the same measurement controls as the earlier builds.

### Multiple records per program

Give each program four independently typed JSON records, each with 256 distinct metric fields plus the seed and program number. Check every record against its own expected weighted sum. This is one compiler invocation per program. Compiling four programs that each parse one record would test a different graph.

Calibrate one and two programs on the X570 host using fast release optimization. Compare incremental CPU seconds and source bytes with the single 256-field record. If the calibration succeeds, measure a small project using all four timing controls and five observers. Choose the width from peak compiler memory with room for supporting jobs. Keep a 26 GiB scope on the initiator and do not throttle the scheduler or overcommit the host. Keep the failed flat-record attempt in the report. Increase the work per invocation if the CPU cost does not rise.

The two calibration builds succeeded. The highest observed peak was 943,916 KiB. Sixteen compilers at that peak would use about 14.4 GiB, leaving room for the rest of the build inside the 26 GiB scope. Trial 6 keeps the same 16-program width as the single-record comparisons. It changes only the record count from the 256-field case.

```sh
GUST_HEADLESS_MEMORY=26G GUST_HEADLESS_TASKS=3500 scripts/headless.sh go test -timeout 3h -count=1 -v -run '^TestInstrumentedLoad$' ./scripts/projectcheck -args -live-load="$PWD/.scratch/cache-study" -live-trial=6 -live-programs=16 -live-fields=256 -live-records=4 -live-optimization=fast
```

### Rebuilds after distributed compilation

**Can a worker send back a result faster than the client can rebuild it?** Test both revisions on exactly the sources of the 309-program builds in trial 7, then repeat on the 8,192-program 66-field workload in trial 8. Preserve the ordinary distribution and retained worker stores from each corresponding first build. Do not preload, clear or arrange any worker results. Retain both old and new misses even if one version makes no connections. These are paired diagnostics. They cannot qualify the 100-pair sample.

For each revision, keep the original program count, seed, optimization, fields, compiler, four workers, gateway and default routing. A client store means the directory of Gust results. The Zig project cache and installed output directory are separate. Keep the global Zig toolchain cache and the worker result directory throughout.

| Order | What changes | What this measures |
| --- | --- | --- |
| 1. Original automatic build | New program inputs and empty client result store | Which worker actually supplied each result under load |
| 2. Plain Zig reference | Same code, separate empty project directory | Elapsed time and reference bytes for verification |
| 3. Workers off | Same code, another new checkout and empty client result store | Cost of local compilation without worker traffic |
| 4. Empty client | Same code, new checkout, empty client store, new sessions and retained worker caches | Which exact results automatic routing gets from workers and which jobs it recompiles |
| 5. Delete only the project's Zig cache and installed files | Keep the client store populated by step 4 and rebuild in the same checkout | Which outputs come directly from the client store as in the README |

Run steps 2 through 5 sequentially, first on the version that ran second in the original pair. Supply all timing and machine counters from the start. Preserve time before output checks. Compare every installed byte and exit to step 2. Retain the historical implementation timing from the first pair alongside its original conditions. The four-step follow-up tests a distinct cache state. It does not replace the original timing controls.

Measure hits and misses over all jobs and separately for numbered programs. For each numbered program compare the original supplier with the new outcome. Report client hits, worker hits found through the directory, ordinary worker hits, new local compilations, new worker compilations and races. Keep per-worker counts and record recovered results by original supplier. A worker may have completed and cached a job after losing the race on the first build. Count those observations separately from known accepted worker results.

Require the last build to restore all eligible programs locally, with no worker requests. Record any deviation. Never infer a directory miss from a client compile alone. A disconnected gateway can be skipped, and entries can go stale. A higher hit rate can still cost time. Compare the measured elapsed time, client and worker CPU and bytes with local-only compilation. Do not infer individual transfer speed from an entire build. Keep slower builds and missing results visible on the [public report](https://ywy50.github.io/gust/?tab=sustained).

### Measure copies independently before a rebuild

**Question.** Among numbered programs with a verified output on an enrolled worker immediately before a rebuild, how many does automatic routing recover from a worker cache? A program that previously finished on the client may qualify. A previous worker result that disappeared cannot qualify.

This is a separate prospective diagnostic, registered on 2027-01-02 after the trial 7 rebuild and before checking any worker stores. It tests the [availability gap](../reports/worker-cache-discovery.md#which-results-could-have-been-reused). It cannot reconstruct historical availability.

**Hypothesis.** The discovery revision recovers a higher fraction of programs with a verified copy than the earlier revision. The alternative is that ordinary submissions recover as many or that local execution wins despite a saved copy. Compare the fractions within each project. An equal or lower fraction contradicts the directional prediction for that project. If a version has no verified copies, its rate is undefined. Report each project separately even if they disagree.

**Controlled inputs.** Repeat the exact [64 and 309 executable graphs](../reports/zig-workloads.md) of trials 5 and 7. Each program parses 258 JSON values and checks 256 of them in a weighted sum. Use the same optimization for execution speed, Git revisions, seeds, compiler, client, four VMs, gateway, normal parallelism and timing controls. Run one diagnostic pair per graph in increasing program count, discovery first on both, reversing the original order. Trial 7 has already had another rebuild. Preserve all existing copies, including those left after a lost race. Do not fill, clear, pin or advertise any entry for this diagnostic.

**Procedure.**

1. Time plain Zig and workers-off Gust as usual. Verify bytes and program exits. Use the full key for each local compiler action, the plain executable digest and the four running observers. Keep keys and digests private.
2. Immediately before launching automatic scheduling on an empty client, ask each worker to check only these keys. Verify the stored action, compiler reply and output content against the reference. Preserve which of the four stores had each program. A damaged or missing entry is unavailable. A failed observer or unreadable store makes the inventory incomplete. Preserve the error and make no recovery claim.
3. Record the inventory outside the build clock. Run the unmodified Gust binary. Require identical action keys on the rebuild, verified outputs, no retries or pass-throughs and five-machine CPU observations. Then remove only the generated project's Zig cache and installed files, retain the client Gust store and measure restoration as before.
4. Count a program with multiple verified copies once. Divide the number served from a verified holder's cache by the number in that set. Report the rest by new client compilation, new worker compilation or a hit on a worker outside the snapshot. Separately count hits with no prior observed copy. Publish the per-program outcomes alongside the timing controls.

**Limits.** A verified byte match is an opportunity at inspection time. A worker can subsequently disappear, become busy or evict a file. A free client may start first. The inventory is not a simultaneous snapshot of all hosts and cannot show whether fetching would have been faster. Inspection can warm the filesystem cache. Compare these counts descriptively. The starting sets, seed, revision and cache history can differ. One pair per graph cannot establish significance. Keep measured times separate from the uninspected runs, and keep this diagnostic out of the 100 pairs.

### Original pilot, retained for reproduction only

The procedure below explains the [first measurements](../reports/sustained-compilation.md). Its final size and decision to defer CPU accounting do not apply to the follow-up.

1. **Screen useful work.** Use the Linux Ryzen 9 7950X client with the existing SSH gateway to the four Sortie VMs on the X570 host. Run the [JSON workload](../../scripts/projectcheck/json_workload_test.go) at 512, 1,024, 2,048 and 4,096 independent programs in one Zig build. Use the generator directly in the test so the ordinary project's CLI limit stays intact. Run one first build per revision per size, baseline first at 512, reversing order at every size. Stop at the first size that passes on both revisions. Always finish both sides of a size.
2. **Count accepted work.** Every numbered program must yield exactly one new compile result and match plain Zig. Count an uncached, accepted worker completion once. Divide by all numbered programs. Require at least 25% and at least one such completion from each of the four VMs in each build. Exclude the six other graph actions from this ratio. Report their outcomes in the full totals. Hits, reservations, work overtaken by the client and requests that fail cannot earn credit. Equal-sized actions are a proxy for useful work. CPU cost can vary.
3. **Verify sustained use.** Only for a size passing step 2, repeat three new pairs with concurrent compiler CPU measurements. Use consecutive one-second intervals on the controller's monotonic clock. Require at least 30 complete intervals during the numbered builds. In at least half, Zig compiler work must occupy at least 85% of the client's available logical CPUs and at least half a CPU on each VM in the same interval. Use isolated CPU accounting with bounded sampling times. Count ambiguous intervals as failures. Require step 2 and this check in all six builds. Keep these pilots separate from the final sample.
4. **Diagnose a rejection.** If no default size passes, run one separate pair of 1,024-program builds with Zig's explicit `-j64`. This widens the queue while leaving placement automatic. Never use it to unlock the main comparison. Keep all rejected sizes visible. A failed confirmation ends the study without choosing another sample.

## Settings

### Measure the follow-up

Use the two [comparison binaries](../reports/worker-cache-discovery.md#compare-the-same-work) in a fresh private study directory. Build the pre-distribution control from the parent of the first distributed implementation. Build the observer without embedding local paths. It runs only on the same Linux x86-64 platform as the client.

```sh
mkdir -p .scratch/cache-study/historical
git archive 03b9bdea11bb2672c3e779efd9ae6751a252966c | tar -xf - -C .scratch/cache-study/historical
scripts/headless.sh make -C .scratch/cache-study/historical build REVISION=03b9bdea11bb
scripts/headless.sh env CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o .scratch/cache-study/cpusample ./scripts/projectcheck/cpusample
```

Set `GUST_CONFIG` to the absolute path of the four-VM gateway configuration. Check all five observers and their clocks before starting any work.

```sh
scripts/headless.sh go test -count=1 -v -run '^TestInstrumentedLoad$' ./scripts/projectcheck -args -live-load="$PWD/.scratch/cache-study" -probe-only
```

Start with this measured pair. Each trial uses new input keys and refuses to overwrite evidence. Increment the trial number for each subsequent pair and adjust the workload according to the measurements.

```sh
GUST_HEADLESS_MEMORY=12G GUST_HEADLESS_TASKS=3500 scripts/headless.sh go test -timeout 3h -count=1 -v -run '^TestInstrumentedLoad$' ./scripts/projectcheck -args -live-load="$PWD/.scratch/cache-study" -live-programs=8192 -live-trial=1
```

The [workload registry](../reports/cache-discovery/workloads.jsonl) fixes the number of programs, additional fields and optimization mode for each trial before launching any compiler. Trial 1 uses the original JSON schema. Use fresh files for trials 2 and 3. Both compile 16 independent programs. The second uses 64 extra fields and the third uses 256. Execute each route on the same client, one at a time.

```sh
GUST_HEADLESS_MEMORY=12G GUST_HEADLESS_TASKS=3500 scripts/headless.sh go test -timeout 3h -count=1 -v -run '^TestInstrumentedLoad$' ./scripts/projectcheck -args -live-load="$PWD/.scratch/cache-study" -live-trial=2 -live-programs=16 -live-fields=64 -live-optimization=fast
GUST_HEADLESS_MEMORY=26G GUST_HEADLESS_TASKS=3500 scripts/headless.sh go test -timeout 3h -count=1 -v -run '^TestInstrumentedLoad$' ./scripts/projectcheck -args -live-load="$PWD/.scratch/cache-study" -live-trial=3 -live-programs=16 -live-fields=256 -live-optimization=fast
```

Run the [importer](../reports/worker-cache-discovery.md#publish-each-batch) after each verified route. A timing, output verification and automatic placement are separate records. The time is the build command's own duration, even if a sampling response arrives later.

### Reproduce the original screen only

Use the same [baseline](https://github.com/ywy50/gust/commit/e84b9606fcc71e968751a863264f1da10906c3da) and [discovery build](https://github.com/ywy50/gust/commit/4b3a39732bab0bec256472e16266194f8c478abd) as before, with embedded shims, Go 1.27.5, Zig 0.17.1 and small optimization. Use normal slots, parallelism, session lifetime and automatic placement. No client throttling, artificial delays, preloading or cache clearing. Isolate checkout, client result cache and runtime. Keep the Zig global cache and real worker stores. Pair distinct input seeds 97 apart as in the earlier study, from a separate range starting at 600,000,000. Give each command a timeout, at most 12 GiB and 3,500 tasks.

Follow the [binary preparation instructions](../reports/worker-cache-discovery.md#compare-the-same-work) in a new private study directory. Set `GUST_CONFIG` to the absolute path of the four-VM gateway configuration. The [runner](../../scripts/projectcheck/sustained_test.go) checks versions, default capacity and enrollment. Each size uses seeds 600,000,000 + 211 × the zero-based step and 97 above that, in execution order. The diagnostic is step 4. Run the screen with a fresh output file.

```sh
GUST_HEADLESS_MEMORY=12G GUST_HEADLESS_TASKS=3500 scripts/headless.sh go test -timeout 2h -count=1 -v -run '^TestSustainedPilot$' ./scripts/projectcheck -args -sustained-pilot="$PWD/.scratch/cache-study"
```

`sustained.jsonl` records one verified build per line. Each position in `Placement` corresponds to a program, starting at `part0`. The letter L denotes the client and digits 1 through 4 identify anonymous worker positions. `LocalOvertakes` counts numbered local completions whose trace explicitly says they finished before a worker. The other counters cover the entire graph. A successful test means that the evidence is complete for the screen, even if every build falls short. This command cannot start the 100 pairs.

## Failure handling

| Observation | Decision |
| --- | --- |
| Missing trace, altered defaults, primary hit, retry, pass-through, wrong bytes or exit value | Stop and record the invalid attempt. |
| Insufficient useful work | Publish placement and CPU observations and increase demand. |
| Missing CPU evidence, too short or insufficient simultaneous use | Repair the gap or increase demand and measure again. The 100 pairs must wait. |
| Either version fails | Never pool the arms to claim success. |

## Implementation steps

1. Publish the conditions and a separate overview of prior costs on GitHub Pages.
2. Verify the live pilot tab, instrument all machines before the first follow-up build and publish sanitized evidence for every attempt.
3. Increase demand until both versions qualify. Require checked confirmation data before enabling the full runner or publishing its results.

## Checks

Reject duplicate or missing actions, simulated placement, unrecognized workers, hits presented as compilation, combined counts across trials and a passing diagnostic used as a default. Recompute eligibility from the committed data in CI. Cross-check every installed file and program exit against plain Zig. Keep time out of correctness checks.

## Measurement

On [Bigger builds](https://ywy50.github.io/gust/?tab=sustained), **Download this pilot as CSV** exports the pilot in execution order. Client and VM columns cover numbered programs. Hits, misses, directory traffic, accepted worker action bytes and resource counters cover each entire Gust invocation. The plain reference is a correctness check. Dividing client CPU microseconds by elapsed microseconds and 32 logical CPUs gives mean occupancy of the client and child processes over the build. It cannot establish simultaneous compiler use.

Only after both versions qualify, freeze the workload for 100 new matched pairs. Use the [four phases and paired analysis](../reports/worker-cache-discovery.md#primary-comparison). Alternate which version starts each ten-pair block. Compare clean-checkout hits and misses over **all** eligible actions, plus worker-only hits, accepted work per machine, traffic, CPU, memory, median and p95 duration. Retain every pair. Recheck the first-build participation and CPU thresholds per pair. Report a missed threshold as inconclusive for sustained distribution. Shared hardware and cache history limit statistical independence.

## Out of scope

Changing scheduler policy, forcing remote placement or inferring capacity for larger fleets. The earlier direct client and this gateway differ in hardware and transport.

## Open questions

[The first pilot](../reports/sustained-compilation.md) rejected every default size. Widening the queue engaged all four workers on both versions while leaving the shares below 25%. Which stage of a worker request accounts for the client wins? Can the workers sustain simultaneous CPU use once they receive enough work?
