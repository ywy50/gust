---
kind: report
topic: worker cache discovery before and after
audience: users, operators, contributors
date: 2027-01-02
---

# Worker cache discovery

The [interactive report](https://ywy50.github.io/gust/?tab=cache) tracks the comparison as verified batches arrive. It calls the two revisions “old version” and “new version” and explains every term it uses. **Save this page for offline use** downloads the complete study as a single HTML file. **Download this test as CSV** exports the selected experiment. The [directory design](../designs/result-index.md) defines the behavior under test. The earlier experiment predicting a worker from the key is excluded from the new implementation's results.

## Automatic distribution under load

Open [Costs and limits](https://ywy50.github.io/gust/?tab=caveats) for the traffic increase, the fraction compiled on workers, slower builds and the limits of earlier implementation measurements.

The [sustained load pilot](https://ywy50.github.io/gust/?tab=sustained) is a separate experiment. Its [protocol](../designs/sustained-compilation.md) requires at least a quarter of new numbered programs from the four workers, with CPU overlap checked separately. The earlier sample below measured accepted actions.

**[All 100 matched pairs](https://ywy50.github.io/gust/?route=natural) completed on four live Sortie VMs.** The Ryzen 9 5950X client ran the 160-program JSON build directly on the Sortie host. Both revisions used default scheduling. On a clean checkout of the same code, Gust restored **551 of 16,600 actions** with discovery, up from **23**. The client still compiled 95.61% of the actions with discovery. Median elapsed time fell 2.54%, while accepted worker protocol traffic increased 8.54×.

### Where the work ran

Each build had 160 generated Zig programs and six other compiler actions. Each revision ran 100 trials with four measured steps per trial. All 800 measured builds matched their plain Zig references, including installed bytes and program exit values. There were no retries, pass-throughs, omitted trials or restarted measurements. The 12 pilot workloads are separate.

| Proof of automatic distribution | [Before](cache-discovery/natural-baseline.jsonl) | [With discovery](cache-discovery/natural-candidate.jsonl) |
| --- | ---: | ---: |
| Step 1 builds with new compilations on a VM | 69 / 100 | 68 / 100 |
| Step 1 builds with new compilations on at least two VMs | 59 / 100 | 53 / 100 |
| Step 1 new compilations on VMs 1, 2, 3 and 4 | 76, 77, 72, 56 | 67, 68, 51, 43 |
| Step 3 builds with a completed worker result of either kind | 82 / 100 | 100 / 100 |
| Step 3 hits on VMs 1, 2, 3 and 4 | 7, 7, 4, 5 | 245, 140, 52, 114 |
| Step 3 new compilations on VMs 1, 2, 3 and 4 | 92, 68, 63, 54 | 72, 43, 40, 23 |

The counts above come from accepted actions. If the client and a worker raced, only the winning result counts. These traces do not establish the total number of compiler processes started. The [separate compiler-start check](routing.md#two-isolated-workers) covers the controlled two-worker fixture.

### Which results could have been reused?

**The 3.32% figure describes the whole rebuild.** It cannot tell us how often Gust found a copy that was actually available on a worker. The original experiment has totals for each build and worker. It did not retain the identity of each job or independently inspect the worker stores.

| Question about the 100 clean checkouts | Before discovery | With discovery |
| --- | ---: | ---: |
| How much of the entire build came from worker caches? | 23 of 16,600 jobs | 551 of 16,600 jobs |
| Of the results workers delivered, how many were hits? | 23 of 300 | 551 of 729 |
| How many directory fetch attempts returned a verified result? | No directory | 547 of 547 |
| How many exact jobs originally supplied by workers came back from cache? | Unknown | Unknown |
| How many eligible jobs had a usable copy at decision time? | Unknown | Unknown |

We checked the first and third build of each trial again. On the first builds with discovery, the client supplied 16,053 results and the workers supplied 547. Workers newly compiled 229 and reused 318. The cache can already contain supporting jobs. On the clean checkouts, the directory found 547 results. Each trial's first-build worker total equals its count of successful directory reads on the rebuild. Four additional jobs hit a worker cache during ordinary submission. Equal counts cannot identify individual files.

The [newer experiments](https://ywy50.github.io/gust/?tab=rebuilds) match each numbered program on the same input and revision. Among programs whose first accepted result came from a worker, count a recovery when **any** worker returns the program from cache. Show new local and worker compilations separately. Track hits on programs originally supplied by the client in a different group. A worker can save a copy even if the client wins a race. The six supporting jobs are excluded from the program comparison and included in whole-build totals.

Previously supplying a program does not prove a worker still has it, is reachable or should win a scheduling decision. Entries can disappear and local compilation can be faster. A free client can start before opening a gateway. The [separate check of all four worker stores](worker-copy-check.md) measures which numbered programs had a verified copy just before rebuilding. It includes programs Gust never requested. It cannot establish availability at the exact scheduling decision or prove an optimal placement.

### Clean checkout after building the same code

**Step 3** starts with no local Gust results. A worker may still have an object from step 1 or a prior trial. A fully cold system cannot supply a result that has never been built. All 100 pairs showed higher overall hit rates. The median paired gain was 3.01 percentage points, ranging from 0.60 to 8.43. There were no ties or losses. The two-sided exact sign test gives p ≈ 1.58 × 10⁻³⁰ under the independence assumption. Shared caches and host load limit that interpretation.

| Step 3 measurement | Before | With discovery |
| --- | ---: | ---: |
| Hits / all eligible actions | 23 / 16,600 (0.14%) | 551 / 16,600 (3.32%) |
| Hits / completed worker actions | 23 / 300 (7.67%) | 551 / 729 (75.58%) |
| Misses requiring a new result | 16,577 | 16,049 |
| Client / worker compilations | 16,300 / 277 | 15,871 / 178 |
| Directory requests / keys looked up | 0 / 0 | 4,568 / 16,400 |
| Verified hits through discovery / ordinary worker hits | 0 / 23 | 547 / 4 |
| Source bytes sent | 125,154 | 81,239 |
| Output bytes received | 12,330,770 | 28,346,320 |
| Worker action protocol bytes | 991,239 | 8,463,239 |
| Median client CPU, seconds | 157.98 | 152.54 |
| Median peak RSS, KiB | 208,346 | 209,124 |
| Filesystem input / output blocks | 0 / 800 | 0 / 2,240 |
| Median elapsed, seconds | 7.964 | 7.761 |
| 95th percentile elapsed, seconds | 9.141 | 9.241 |

The hit rate uses **all** eligible actions as its denominator. The worker-only rate excludes thousands of locally compiled actions. The direct directory lives on the client and used no network bytes. It still consumed CPU and filesystem resources. Protocol counters exclude connection setup and unaccepted work. Reported client CPU includes concurrent child processes. Worker CPU was not measured.

**The tradeoff.** Discovery avoided 528 newly compiled results. Median client CPU fell 3.45% and source uploads fell 35.09%. More results came back over the worker connections. Elapsed time increased in 39 pairs and the 95th percentile rose. One generated workload on this client cannot establish a general speedup. The original 7950X client reached the same VMs via SSH and did not pass the selection checks. The direct result does not establish a benefit for that gateway setup.

The per-trial observations of the other three steps are also in the [interactive report](https://ywy50.github.io/gust/?route=natural). Step 1 had 6 → 318 worker hits, including shared inputs. Step 2 restored all 16,600 results locally on both revisions. In step 4 each version restored 16,400 locally and compiled 200 locally. Across the equal mix of four steps, overall reuse was 33,029 → 33,869 of 66,400 (49.74% → 51.01%).

### Plan recorded before measurement

**Plan recorded before the new runs, 2027-01-02.** Does discovery improve fresh-client reuse when an ordinary Zig build already distributes compilation? The original eight-program sample never completed a worker action. The forced route and X570 control answer different questions. Keep all three unchanged.

Use the same Linux x86-64 client, four enrolled Sortie VMs, gateway, Zig 0.17.1 and Go 1.27.5. Use the embedded-shim builds of `e84b960` and `4b3a397` under test. The latter has the same production code as `523e39c`. Leave routing, local concurrency, worker slots, job count and session lifetime at their normal defaults. Remove inherited overrides, including the fleet fixture's remote setting. Keep real worker stores and the shared Zig global cache intact. Do not delay local jobs, preplace objects, throttle the client or choose holders. Use isolated client stores and runtime directories. Limit the headless scope to 12 GiB and 3,500 tasks.

1. Use the generated project and small optimization mode. Try 64, 128, 256, then 512 numbered programs in order. For each size run two separate pilot trials on each revision. In each arm require at least one first build with new compilations on two distinct enrolled VMs and at least one fresh-client build returning worker results. Only count completed `remote` events with `cached=false` as new worker compilations. Keep the first qualifying size. Stop and document a new protocol if no size qualifies. Retain all pilots separately. Do not select on hit rate or duration.
2. Freeze that size and measure 100 new pairs in blocks of ten, alternating which revision runs first in each block. Keep the first checkout, warm rebuild, separate fresh client and edit phases. Use distinct paired seeds as in the [primary comparison](#primary-comparison), with a new range per size and separate pilot keys. Check installed bytes and program exits against plain Zig in every phase. Record local actions, worker hits and compilations per anonymized worker, retries, passes, directory activity, bytes, CPU, memory, block I/O and elapsed time.
3. Fail early if either version completes five trials without a single new worker compilation on a first build. Verify the complete sample again. On each version require new worker compilations in at least half the first builds, at least one first build compiling on two or more VMs and worker participation on fresh clients. Count all trials, including local-only results. Require the same sample, evidence and routing checks in CI before presenting the result as a distributed comparison.
4. Compare the fraction of all eligible fresh-client actions restored, using the paired sign test below. Also report worker hits against completed worker actions separately. Time is descriptive. The synthetic graph, shared machines and cache history limit generalization. Any pilot or sampling failure stays visible.

### Pilot outcome and second workload

On 2027-01-02 the first [pilot driver](https://github.com/ywy50/gust/commit/067a27e) rejected all four sizes. Across 16 first builds, neither revision completed a new compilation on any VM. Some builds found existing shared results. Those hits could not meet the prerequisite. The driver stopped before collecting any of the 100 pairs. Keep [all pilot observations](cache-discovery) including the rejected sizes.

**Second protocol, recorded before running it.** Keep the same compiler, machine settings, output checks, four phases, first qualifying workload rule, seeds, repetitions and thresholds. Vary the work in each compiler invocation. Each numbered Zig program now decodes a structured JSON document using Zig's standard library and computes its checked exit value from the parsed fields. This remains a generated build, with no delay loops, worker priming or artificial client limits. Try 48, 96, 192, then 384 programs in that order, identified by `automatic.Workload=json`. Only this second workload can qualify after all four earlier sizes have been rejected. A comparison against the original tiny programs would mix workloads.

### Larger JSON graphs

At 384 programs, the second baseline build distributed four new compilations over two workers. Both step 3 rebuilds still completed entirely on the client. That fails the predeclared requirement for worker participation on a clean checkout. The smaller JSON graphs had no new worker compilations on the baseline.

**Extension recorded before further pilots.** Keep the JSON workload and every acceptance condition unchanged. Try 768 programs next, then the [project generator's](../../scripts/projectcheck/main.go) maximum of 1,024 if needed. No per-worker job settings, dispatch overrides or client delays. Preserve both attempts at each smaller size. Stop at the first qualifying size. Allow a longer total run timeout for the larger graphs without changing the timeout of any individual build.

At 768 programs the [baseline](cache-discovery/pilot-768-baseline.jsonl) qualified. In one step 1 build two VMs completed three new compilations between them, and both step 3 builds received results from workers. The [candidate](cache-discovery/pilot-768-candidate.jsonl) failed. Its two step 1 builds received eight previously compiled results and only one new compilation from a worker. One qualifying version cannot start the measured comparison. The [selection table](https://ywy50.github.io/gust/?route=natural#pilots) shows both versions separately.

### Direct access to the same VMs

The 1,024-program baseline returned newly compiled work in both step 1 builds, but only one VM did so in each build. It failed the multi-worker check. A worker count across several builds cannot satisfy the requirement within a single build.

**Separate topology, declared before testing.** Run both revisions on the Ryzen 9 5950X host running Sortie. Use the same four real VMs directly, without the original client's SSH hop. This differs from the earlier X570 simulation, which ran four ordinary processes with private local stores. It changes both the client and transport, so it cannot isolate a transport speedup or substitute for the original client's rejected pilots.

Use the same JSON program generator with 80, 160, 320, 640 and then 960 programs. The distinct sizes keep the paired key ranges apart. Mark these observations with `Workload=json-direct`. Require all earlier rejected pilots and the same two-revision, multi-worker and step 3 checks. Keep automatic routing and client concurrency at their ordinary defaults. The only allowed provider is the live Sortie executable with four enrolled sessions. No simulated worker homes. Use a private client directory for the index. Leave the VM caches untouched. Run the same 100 matched pairs on the first qualifying workload. Include the host and connection type on the page.

### Selected workload

The 80-program direct pilot failed because neither version compiled on a VM during step 1. The **160-program JSON graph** was the first qualifying workload. The client ran on the X570 host and talked directly to the same four Sortie VMs. Both versions used default scheduling. We did not configure a job count, limit the number of local compilers, assign results or clear worker caches.

| Step 1 of each direct pilot | VM 1 compiled | VM 2 compiled | VM 3 compiled | VM 4 compiled | Local compilations |
| --- | ---: | ---: | ---: | ---: | ---: |
| [Before](cache-discovery/pilot-160-baseline.jsonl), trial 1 | 0 | 0 | 0 | 0 | 166 |
| Before, trial 2 | 1 | 2 | 0 | 0 | 163 |
| [With discovery](cache-discovery/pilot-160-candidate.jsonl), trial 1 | 0 | 0 | 0 | 0 | 166 |
| With discovery, trial 2 | 2 | 3 | 1 | 2 | 158 |

Both step 3 builds on both versions received worker results. Both revisions also had a local-only first build. These pilots establish that the workload can exercise the required path. They contribute **zero pairs** to the 100-pair study. The full study must demonstrate distribution again.

### Participation during measurement

The publication check rejected the first ten pairs as a standalone comparison. The baseline had a new worker compilation on four out of ten step 1 builds. The candidate had one on nine out of ten. Each version needed at least five. The runner retained all ten pairs, including the six baseline builds that compiled only on the client. Continuing to 100 pairs was planned in advance. Every subsequent check includes the entire prefix. No pilot or measurement was repeated to replace a local-only outcome.

**[First 20 pairs](https://github.com/ywy50/gust/commit/331c26e), including all ten original pairs.** New worker compilations occurred in 11 of 20 initial builds before discovery and 16 of 20 with discovery. Seven and fourteen builds respectively used multiple VMs for new compilations. Both passed the independent publication check at this point.

In step 3 the original route restored 2 of 3,320 actions (0.06%). With discovery it restored 80 (2.41%). The client still compiled 3,199 of those 3,320 actions on the new version. The median duration rose from 7.91 to 8.46 seconds. Keep this experiment separate from the forced remote and simulated results.

**[Halfway, trials 1–50](https://github.com/ywy50/gust/commit/17dfdc7).** The baseline completed new compilations on VMs in 32 initial builds, including 24 with at least two VMs compiling. The candidate did so in 36, including 29 with multiple VMs. The client still handled most of each build.

In the clean checkout, worker hits increased from 10 to 250 of 8,300 eligible actions (0.12% → 3.01%). The rate improved in all 50 pairs. Client compilations fell from 8,159 to 7,950 and worker compilations from 131 to 100. The worker protocol exchanged 430,867 → 3,210,645 bytes. Median elapsed time was 7.96 → 7.97 seconds. All rows from these interim reports remain unchanged in the completed sample.

## What each build starts with

The **client** is the machine running the build. It has its own Gust cache. Each **worker** keeps a separate cache of results it compiled. An empty client cache says nothing about the workers. If nobody has ever compiled the exact inputs with the same compiler and settings, Gust must compile them.

Each numbered trial measures these four builds in order. The machine stays the same throughout. The worker caches and Zig global cache persist. **None of these four steps empties every cache.**

| Step and CSV phase | Source and checkout | Client Gust cache at the start | Worker caches at the start |
| --- | --- | --- | --- |
| 1 · Build this version (`first`) | New numbered program inputs, checkout A | Empty | Earlier trials can supply results for unchanged shared inputs |
| 2 · Rebuild in place (`warm`) | Same source, same checkout A | Keeps step 1 | Kept |
| 3 · Rebuild with an empty client cache (`fresh`) | Same source copied into clean checkout B | Empty, separate from A | Can supply matching results from step 1 or earlier trials |
| 4 · Rebuild after an edit (`edit`) | Change one embedded value in checkout B | Keeps step 3 | Kept |

For example, if a worker compiles an object in step 1, the client in step 3 can fetch it. If the client alone compiled that object and nobody else had a copy, step 3 must compile it again. Plain Zig reference builds verify outputs separately and do not populate Gust worker caches.

## Matched results

**Primary outcome, all 100 pairs.** With [four live VMs available](cache-discovery/fleet-candidate.jsonl), fresh-client reuse was 0 of 1,400 actions on both versions. All 100 pairs tied. The median, minimum and maximum change were zero. No non-tied pairs remain for the sign test. **There is no evidence of better reuse on this automatic workload.** The client completed every compilation. Discovery cannot find a worker copy that was never created.

| Fresh-client measurement | Before | With discovery |
| --- | ---: | ---: |
| Local compilations | 1,400 | 1,400 |
| Completed worker actions | 0 | 0 |
| Worker counts reserved, summed over builds | 393 | 136 |
| Directory requests / keys looked up | 0 / 0 | 255 / 618 |
| Directory payload sent / received, bytes | 0 / 0 | 63,336 / 45,006 |
| Median client CPU, ms | 4,407 | 4,315 |
| Median peak RSS, KiB | 209,086 | 209,214 |
| Input / output blocks | 163,976 / 1,472 | 179,664 / 512 |
| Median / 95th percentile elapsed, ms | 3,243 / 3,531 | 3,154 / 3,450 |

The candidate exchanged 108,342 directory bytes without a fetch. A lower median duration alone cannot establish an improvement. On both versions the first build compiled all 14 actions locally, the warm phase restored all 14 locally and the edit restored 12 while recompiling two. There were no dropped live trials, retries or pass-throughs. One hundred repeated builds of this graph are not a representative sample of every project.

**Control interruption.** On the X570 host, the first attempt at candidate trial 58 stopped at the 120-second timeout during fresh-client configuration. The summary showed a cancelled configurer, zero directory requests and zero worker reservations. The child exited with status 137. The harness also reported a nonempty temporary directory during cleanup. The underlying cause is unknown. The [two completed phases from that attempt](cache-discovery/control-interrupted.jsonl) are kept outside the analysis. Trial 58 restarted from its plain reference with the original seed. The new process used fresh private stores and worker processes for the remaining trials. The first 57 trials share the original stores. This break in cache history matters when interpreting the control. The live automatic run continued without a restart.

In the [X570 control](cache-discovery/control-candidate.jsonl), the full 100 pairs saw 230 → 665 worker hits out of 1,400 fresh-client actions, or 16.43% → 47.50%. Compilations fell from 1,170 to 735. There were 98 improvements, one tie and one loss. The paired median change was +35.71 percentage points, ranging from −28.57 to +50. The descriptive two-sided sign test gives p ≈ 3.16 × 10⁻²⁸. Removing the restarted pair leaves 98 improvements and one tie, 16.31% → 47.98%. The 57 pairs before the interruption went from 15.79% to 48.50%.

**The control traded more traffic for less compilation.** Source uploads fell from 44,082 to 12,012 bytes, while action protocol traffic rose from 5,070,479 to 8,722,667 bytes. Median client CPU fell from 4,844 to 2,752 ms. The separate local directory needed 1,092 requests. There were 664 accepted discoveries plus one ordinary worker hit. These are four local worker processes sharing a host. Do not extrapolate their hit rate to the four VMs.

The [first 50 pairs](https://github.com/ywy50/gust/commit/4f611bb) are unchanged in the completed sample. For partial samples the interactive report compares only the matching prefix. All published baseline trials stay available in the CSV.

## First 100 trials before discovery

On 2027-01-02, both baselines completed 100 trials, each containing four measured builds and two plain Zig reference builds. No trials were dropped. The client kept all work on its own machine in the primary sample, even though four workers were configured. On a fresh checkout, the sum of reserved worker counts was 393 across the 100 builds. **Zero workers returned an action in those builds.** The separate host control did complete remote actions using worker processes.

| Phase | Four VMs available, client hits / worker hits / misses | Four processes on X570, client hits / worker hits / misses |
| --- | ---: | ---: |
| First build | 0 / 0 / 1,400 | 0 / 153 / 1,247 |
| Unchanged rebuild | 1,400 / 0 / 0 | 1,400 / 0 / 0 |
| Fresh client | 0 / 0 / 1,400 | 0 / 230 / 1,170 |
| Edit | 1,200 / 0 / 200 | 1,200 / 0 / 200 |

The [primary client](cache-discovery/fleet-baseline.jsonl) used an AMD Ryzen 9 7950X with a shared SSH gateway to four Sortie VMs. The [X570 control](cache-discovery/control-baseline.jsonl) ran on a Ryzen 9 5950X. Both ran on shared Linux x86-64 hosts. No pass-throughs or retries occurred. Worker and Zig caches could persist. The headless runner requested 8 GiB and 2,800 tasks locally and 8 GiB and 2,000 tasks on the second host. Enforced systemd limits could not be verified. The first measurements overlapped other checks. Timing and resource counters describe the observed conditions. Do not infer a speedup from them alone.

## Publish each batch

For the [8,192-program follow-up](https://ywy50.github.io/gust/?tab=sustained#measured-load), timings and verification are two separate records. Use the [importer](../../scripts/cache-collect.mjs) on the private study directory. It accepts only the expected numeric samples and route names, refuses changes to existing observations and cross-checks the final automatic trace against every earlier clock reading. While the pilot is running, pending routes stay blank. An incomplete timing never earns a speedup claim.

Append the next project size, extra field count and optimization mode to the [workload list](cache-discovery/workloads.jsonl) before running it. The importer defaults to trial 1. Pass the trial number as its second argument for later measurements. The page lists workloads as their results arrive and keeps the same four timing controls for each one.

[Bigger builds](https://ywy50.github.io/gust/?tab=sustained) lists every project in one table with workers off and on. Choose a project there to see elapsed times, all five machines and traffic. [How much work was each program?](https://ywy50.github.io/gust/?tab=sustained#load-summary) shows the CPU cost of each program beside the complete project cost. Only a pair of verified plain Zig builds contributes to that table.

```sh
scripts/headless.sh node scripts/cache-collect.mjs .scratch/cache-study
scripts/headless.sh node --test scripts/cache-*.test.mjs
```

### Rebuild the same inputs

The [Rebuilds tab](https://ywy50.github.io/gust/?tab=rebuilds) compares retained worker results with retained client results. Choose a workload and a version. The bar lengths show elapsed time for each build. Open the supplier section to download the original and new source of every numbered program.

First collect and import both initial builds for the selected workload. Keep the same worker stores and directory. The [rebuild runner](../../scripts/projectcheck/rebuild_test.go) checks the seed, graph, build status and verification markers from both original records. It runs the second version first on the repeat. It removes only the generated project's local Zig cache and installed files between the last two phases.

This is the 309-program sequence. The first command reproduces the original comparison in a new study directory prepared with [both revisions and the historical binary](../designs/sustained-compilation.md#measure-the-follow-up). Skip that first build and import when replaying an existing comparison. Use the original client and worker configuration.

```sh
GUST_HEADLESS_MEMORY=26G GUST_HEADLESS_TASKS=3500 scripts/headless.sh go test -timeout 3h -count=1 -v -run '^TestInstrumentedLoad$' ./scripts/projectcheck -args -live-load="$PWD/.scratch/cache-study" -live-trial=7 -live-programs=309 -live-fields=256 -live-optimization=fast
scripts/headless.sh node scripts/cache-collect.mjs .scratch/cache-study 7
```

This follow-up measures plain Zig, local-only Gust, automatic scheduling with an empty client Gust store and a second automatic build retaining that store. Run the importer after each measurement. Check the generated page before publishing.

```sh
GUST_HEADLESS_MEMORY=26G GUST_HEADLESS_TASKS=3500 scripts/headless.sh go test -timeout 3h -count=1 -v -run '^TestInstrumentedLoad$' ./scripts/projectcheck -args -live-load="$PWD/.scratch/cache-study" -live-trial=7 -live-programs=309 -live-fields=256 -live-optimization=fast -repeat-cache
scripts/headless.sh node scripts/cache-collect.mjs .scratch/cache-study 7 --replay
make pagescheck
```

Each position in `Placement` corresponds to the same numbered program on both builds. `L` means local compilation, `H` a client hit and digits 1 to 4 new worker results. Letters a through d mean an ordinary hit after submitting a job to workers 1 through 4 respectively. Uppercase A through D mean a directory lookup found the copy. The [report tests](../../scripts/cache-rebuilds.test.mjs) check counts, worker identities, command timings and the CSV against the journals.

### Original cache study

Commit only complete, verified four-phase trials in [the public data directory](cache-discovery). The [Pages workflow](../../.github/workflows/pages.yml) rejects removal or replacement of prior observations and revision IDs. It [checks the pilot sequence, trial order, per-worker totals and actual distribution](../../scripts/cache-report.mjs) before building one self-contained page when report inputs land on main. Upload both arms in matching blocks of ten. The site keeps pilot data separate and labels fewer than 100 pairs as incomplete. Pull requests run the same checks without publishing. Only the finished HTML goes into the deployment. A failed check leaves the previous site online. Open the live site and compare the revision, trial counts and totals with Git after each deployment.

Use [the two-worker view](https://ywy50.github.io/gust/#placement) to follow both object files back to the client. The [scale view](https://ywy50.github.io/gust/#scale) reads the numeric range measurements from the [scheduler report](routing.md#matching-with-simulated-enrollment). Neither view contributes a trial to the ordinary hit rate.

The [Pages API](https://docs.github.com/en/rest/pages/pages#create-a-github-pages-site) and [custom workflow guide](https://docs.github.com/en/pages/getting-started-with-github-pages/using-custom-workflows-with-github-pages) were checked on 2027-01-01. The repository uses the workflow publishing source. To preview the same file locally with Node.js 22 or newer, run the checks and build the page. Open `.scratch/site/index.html` offline.

```sh
scripts/headless.sh node --test scripts/cache-*.test.mjs
scripts/headless.sh node scripts/cache-report.mjs .scratch/site
```

## Compare the same work

Use [the measurement harness](../../scripts/projectcheck/measure_test.go) on Linux x86-64 with Zig 0.17.1 and Go 1.27.5. Build the exact embedded-shim binaries into separate folders. This keeps the tested code independent of changes to this report. Use an empty scratch directory for a new comparison.

```sh
mkdir -p .scratch/cache-study
for spec in baseline=e84b9606fcc71e968751a863264f1da10906c3da candidate=4b3a39732bab0bec256472e16266194f8c478abd
do
  side=${spec%=*}
  revision=${spec#*=}
  destination=.scratch/cache-study/$side
  mkdir "$destination" || exit 1
  git archive "$revision" | tar -C "$destination" -xf -
  (cd "$destination" && GUST_BUILD_SHIM=on REVISION="${revision:0:12}" scripts/headless.sh scripts/build.sh bin/gust) || exit 1
done
```

### Verify default scheduling first

Use a private `GUST_CONFIG` selecting exactly four trusted Sortie workers through one gateway. Use a new directory for a new experiment. With both binaries built above, run the [automatic distribution check](../../scripts/projectcheck/automatic_test.go) as a background task. The driver starts the [pilots](#automatic-distribution-under-load) before starting either measured arm. It validates prior observations when resuming. Remove inherited scheduler settings. Supply no worker overrides or worker-specific binaries. The actual build is `gust --trace=json zig build -Doptimize=small`.

```sh
GUST_HEADLESS_MEMORY=12G GUST_HEADLESS_TASKS=3500 scripts/headless.sh go test -timeout 8h -count=1 -v -run '^TestAutomaticDistribution$' ./scripts/projectcheck -args -automatic-study="$PWD/.scratch/cache-study"
```

Append `-automatic-pilots` to stop after the pilot checks. The driver writes separate JSONL files for each attempted size, then `natural-baseline.jsonl` and `natural-candidate.jsonl` under the study directory. Each `automatic` field records the build mode, revision label, graph size, pilot status and two arrays of four counts. Each position identifies one VM in enrollment order. `Compiles` counts accepted uncached remote actions. `Hits` counts accepted cached remote actions. They must agree with the trace totals and number of distinct workers. Never infer that a VM ran the compiler from a reservation, a cache lookup or an upload.

If the gateway workloads all fail, run the same driver on the Linux x86-64 machine with direct access to the same Sortie sessions. Its private configuration must contain the same four workers in the same order and an absolute path to the installed `sortie`, without a gateway field or a slot override. Use the same binaries. Carry only the sanitized, complete gateway pilot files across to the second study directory. Set `XDG_CACHE_HOME` to a private directory while retaining the populated `ZIG_GLOBAL_CACHE_DIR`. The runner checks that the earlier attempts failed before allowing direct trials. A simulated provider, route override or missing earlier size blocks the run.

To run without a checkout on the second host, compile the driver on the original client. Transfer the driver, the two versioned Gust binaries, the [headless wrapper](../../scripts/headless.sh) and the pilot files to the study directory on the second host. Keep the `baseline/bin/gust` and `candidate/bin/gust` paths. Keep machine-specific configuration private on each client.

```sh
scripts/headless.sh go test -trimpath -c -o .scratch/cache-study/meter ./scripts/projectcheck
```

Run from that directory on the second host after setting the private paths above. Save the log separately and use a bounded background task.

```sh
GUST_HEADLESS_MEMORY=12G GUST_HEADLESS_TASKS=3500 ./headless.sh ./meter -test.timeout=7h55m -test.v -test.run '^TestAutomaticDistribution$' -automatic-study="$PWD"
```

Each size uses a separate seed range. Start with 130,000,000 plus 100,000 times the program count plus 211 times the trial number. Add 50,000 for pilot builds only. Add 97 to the candidate on odd trials or the baseline on even trials. Both programs in each pair have the same expected values. A new key for the numbered programs does not clear the shared caches.

If a process stops, wait for it and its child builds to exit before resuming. The runner accepts a complete prefix of the declared sequence. It refuses to skip, reorder or silently reuse part of a trial. If an interrupted trial left a partial file, preserve the entire attempt privately outside the study directory. Restore only the verified prefix through the last complete four-phase trial under the original filename, or leave it absent if no trial finished. Record the failure, partial observations and any worker cache history that could affect the rerun. Never discard a complete local-only trial. A failed distribution check is a result and cannot be retried as an interruption.

### Reproduce the original eight-program control

This command explicitly opts into a workload that can run entirely locally. It cannot establish that automatic distribution occurred. Use the same private configuration. The small control sets a one-minute session lifetime, checks the names of machines returning a result and disconnects its own sessions at exit. Each trial checks output hashes and program exit values against plain Zig outside the timed interval. Use Bash in a background task with a log and timeout per run. The log appends to allow a restart with `-measure-first` and `-measure-last`. Preserve failures, resume only at complete trial boundaries and never include duplicate numbers.

```sh
for side in baseline candidate
do
  GOMAXPROCS=4 scripts/headless.sh go test -timeout=75m -count=1 -run '^TestCacheComparison$' ./scripts/projectcheck -args -measure-live -measure-small-control -measure-gust="$PWD/.scratch/cache-study/$side/bin/gust" -measure-side="$side" -measure-log="$PWD/.scratch/cache-study/fleet-$side.jsonl" || exit 1
done
```

For the independent host control, remove both `-measure-live` and `-measure-small-control` on the second machine, using `control-` for the file prefix. This selects four separate worker processes with private stores on that host. For the forced comparison, keep `-measure-live`, replace `-measure-small-control` with `-measure-remote` and use `remote-` as the prefix.

### Primary comparison

Run 100 numbered trials on the old binary and the same 100 trial numbers on the candidate. Each trial uses the [generated Zig project](../cookbook/verification.md#generated-zig-projects), Zig 0.17.1, eight numbered programs, eight build jobs, four client Go threads and the same four enrolled live workers. Leave automatic routing in control. Do not pin objects, manipulate worker contents, force remote compilation or discard local-only runs. Treat a trial as one observation. Individual actions share inputs and are correlated.

Measure the first checkout, a rebuild retaining the client store, a fresh checkout with a separate client store and a normal source edit. The primary metric is the fraction of eligible compiler actions restored from either cache in the **fresh-client** phase. Report the other phases separately. Check installed bytes against plain Zig and validate program exit values. Run an independent host control separately. The four live workers remain the same four even if each runs multiple jobs.

Use reproducible seeds. For each pair, vary the generator's numeric seed by 97, alternating which arm gets the higher value. The [generator](../../scripts/projectcheck/generate.go) computes values modulo 97, so paired programs have the same expected behavior and size of source text. This prevents the second version from inheriting the first version's exact numbered program keys. The remaining shared inputs and any pre-existing worker cache state can persist. Record actual initial hits. Keep the compiled baseline at `e84b960`, before the index code, and run it before the candidate. A sequential comparison remains vulnerable to changes in host load and cache history.

### Statistical interpretation

For each paired trial subtract the old hit rate from the new one. Show the distribution, median, range and wins, ties and losses. For a two-sided [exact sign test](https://itl.nist.gov/div898/software/dataplot/refman1/auxillar/signtest.htm), remove ties and double the smaller binomial tail under equal win probability, capped at one. With 100 non-tied independent pairs, at least 61 wins are needed at the 5% level. At a true win probability of 65%, power is about 83%. Ties reduce the effective sample. Always report their count. With no differences, report no evidence of a change. Shared machines, changing traffic and run order limit independence. This test is descriptive when those assumptions are uncertain. Do not generalize to all Gust users.

### Distributed comparison

**[100 matched distributed pairs](https://ywy50.github.io/gust/?route=remote).** All four VMs returned results in every first and fresh build. Fresh-client discovery returned all 1,200 portable actions from worker caches. The previous version restored 626 and compiled 574 on workers. Both versions compiled the remaining 200 actions on the client. The first [50 baseline trials](https://github.com/ywy50/gust/commit/2de281a) and [50 pairs](https://github.com/ywy50/gust/commit/6d58934) are unchanged.

| Fresh clients on the remote route | [Before](cache-discovery/remote-baseline.jsonl) | [With discovery](cache-discovery/remote-candidate.jsonl) |
| --- | ---: | ---: |
| Hits / all eligible actions | 626 / 1,400 (44.71%) | 1,200 / 1,400 (85.71%) |
| Hits / completed worker actions | 626 / 1,200 (52.17%) | 1,200 / 1,200 (100%) |
| Local / worker compilations | 200 / 574 | 200 / 0 |
| Source bytes sent | 76,023 | 0 |
| Output bytes received | 19,668,600 | 19,668,600 |
| Action protocol bytes | 10,051,584 | 9,298,477 |
| Directory payload bytes | 0 | 512,496 |
| Directory requests / keys / verified discoveries | 0 / 0 / 0 | 1,542 / 1,200 / 1,200 |
| Median client CPU, ms | 1,551 | 1,559 |
| Median peak RSS, KiB | 209,686 | 209,650 |
| Input / output blocks | 52,464 / 96 | 64 / 544 |
| Median / 95th percentile elapsed, ms | 4,041 / 5,058 | 5,097 / 7,119 |

Reuse improved in all 100 pairs. The median change was +42.86 percentage points, with a range from +21.43 to +64.29. The descriptive two-sided sign test gives p ≈ 1.58 × 10⁻³⁰. Both arms completed without retries or pass-throughs. No stale replies were observed in these runs. [Separate damage and outage tests](routing.md#two-isolated-workers) exercise those paths.

**Higher reuse did not shorten these builds.** Action and directory bytes together fell 2.39%, yet the fresh-client phase took longer in 95 of 100 pairs. Its median elapsed time rose 26.15%. The process still retrieved the same amount of output and the client still compiled two actions per build. The study cannot isolate a cause from transport startup, protocol waits, transfer concurrency, filesystem state and unrelated host work. Worker CPU was not measured. Do not equate fewer compilations with a measured fleet-wide CPU saving.

The first builds saw 397 → 400 worker hits, including common inputs. Warm rebuilds restored all 1,400 actions locally in both versions. The edit phase had 1,200 client hits, 100 worker hits and 100 worker compilations in each version. No forced-distribution observations enter the automatic sign test.

In the first 34 complete baseline trials the client did every compilation despite four configured workers. A free client slot can beat gateway setup. Measure the cost of sending work to the fleet separately. Use the same four machines and four phases with `GUST_ROUTE=remote`, which sends portable jobs to workers and keeps local-only steps on the client. Use a separate seed range for this comparison. Do not assign objects to machines or prefill individual stores. Keep all trials including retries. Compare end-to-end times as well as hit rates against the automatic route. Each route has its own cache history. Forcing a route changes the experiment, so keep these figures outside the primary test.

Wait for both automatic samples to finish first. The worker stores are shared, and starting the distributed run early could place reusable objects there during the primary test. Use 100 trials per version in the same order with a seed offset of 9,700,000, a multiple of 97. Seeded programs change keys while retaining the same behavior. Leave shared inputs and worker caches intact. Observe how often ordinary submission to the selected worker already finds a result. That can happen even without a directory.

```sh
for side in baseline candidate
do
  GOMAXPROCS=4 scripts/headless.sh go test -timeout=75m -count=1 -run '^TestCacheComparison$' ./scripts/projectcheck -args -measure-live -measure-remote -measure-gust="$PWD/.scratch/cache-study/$side/bin/gust" -measure-side="$side" -measure-log="$PWD/.scratch/cache-study/remote-$side.jsonl" || exit 1
done
```

### Controlled diagnostics

Use the same compiler, target, flags, source sizes, job limits, worker slots and starting cache contents. Build a plain Zig reference. Record exact revisions, allocation, sample count and whether the worker processes run on the test host or on separate machines. Keep private paths, hostnames, credentials and raw traces out of Git. These diagnostic cases deliberately place particular results. Do not pool them with the primary sample.

| Case | Setup | What to count |
| --- | --- | --- |
| First build | No client or worker has the new keys. | New object compilations, initial setup, indexing and transfer costs. |
| Client replay | Client retains the results. | Verified client hits, directory requests and worker contacts. |
| Only B holds both | Fresh checkout and client artifact store. List A before B. | Which machine returns each result, source uploads and duplicate compiles. |
| Both hold addition | A and B have addition. B alone has multiplication. | Hits per object, work on each worker, retries and actual compilations. Repeat with reversed job and worker order. |
| Edited source | Change one input without changing its length. | Only the affected object should need a new result. Verify new bytes against plain Zig. |
| Lost or broken copy | Evict, damage or disconnect one holder. Include a newer publication racing with an older miss. | Stale reports, surviving copies, rejected bytes and fallback. |

## Read the numbers

### Compare routes

The [route comparison](https://ywy50.github.io/gust/#routes) keeps both versions and both live routes visible for the selected phase. The automatic and distributed experiments use separate keys for the numbered programs and run at different times. Read them as observations of two policies. Only before and after trials within the same experiment form statistical pairs. The X570 control uses different hardware and stays out of this table.

For an overall view, sum hits and misses over all four phases on a single route. That gives the same weight to first builds, unchanged rebuilds, clean clients and edits. It describes this particular mix. A developer who mostly rebuilds in one checkout can see very different rates.

| Equally weighted phases | Before, hits / misses | With discovery, hits / misses | Overall reuse |
| --- | ---: | ---: | ---: |
| Four VMs, automatic | 2,600 / 3,000 | 2,600 / 3,000 | 46.43% → 46.43% |
| Same four VMs, remote | 3,723 / 1,877 | 4,300 / 1,300 | 66.48% → 76.79% |
| X570 control, four processes | 2,983 / 2,617 | 3,627 / 1,973 | 53.27% → 64.77% |

For the new version, the fresh-client median was 3.154 seconds on the automatic route and 5.097 seconds on the remote route. The corresponding median client CPU times were 4.315 and 1.559 seconds. Distributing work freed client CPU on this workload. Forcing remote execution to chase a higher hit rate is not a general speed recommendation.

### Two live workers

One deliberately arranged run per version on two different pairs from the four allocated VMs. Same calculator source, seed 26181501, Zig 0.17.1, two jobs, one slot per worker, remote route and session reuse off. For each pair the harness builds on B, tries a new client with A listed first, then builds a second source version on B and adds its addition object to A. Both versions checked the installed calculator against plain Zig and ran it. A and B identify roles within each pair. The setup is a diagnostic of placement. It cannot estimate the normal hit rate or a speedup.

| New client | Before discovery | With discovery | Source bytes before → after | Action protocol bytes before → after |
| --- | --- | --- | ---: | ---: |
| Only B has both objects | B returned addition. A compiled multiplication. | B returned both objects. | 104 → 0 | 8,312 → 4,361 |
| Both have addition, only B has multiplication | B returned addition. A compiled multiplication. | A returned addition. B returned multiplication. | 104 → 0 | 4,965 → 7,737 |

**The second case used more action protocol bytes.** That counter excludes directory messages, relay setup, worker installation and SSH. The two live cases together went from two worker hits and two new compilations to four hits and zero compilations. The unchanged client restored both locally. After editing addition, only addition recompiled. See the [original observations](cache-discovery/before.json), [candidate observations](cache-discovery/after.json) and [separate isolated-worker checks](routing.md#two-isolated-workers) for damaged files, reversed enrollment and actual compiler starts. The live JSON metrics are seconds elapsed, user seconds, system seconds, peak KiB, input blocks and output blocks.

The [live harness](../../scripts/fleetcheck/discovery-live.sh) requires two private configuration files, each selecting a different pair. Set `BEFORE_CONFIG` and `AFTER_CONFIG` to their paths. Use an unused numeric seed for a new run to avoid prior copies. The original seed is shown here for reproducibility.

```sh
scripts/headless.sh bash scripts/fleetcheck/discovery-live.sh --live .scratch/cache-study/baseline/bin/gust "$BEFORE_CONFIG" 26181501
scripts/headless.sh bash scripts/fleetcheck/discovery-live.sh --live .scratch/cache-study/candidate/bin/gust "$AFTER_CONFIG" 26181501
```

The [full four-worker check](../cookbook/fleet.md#check-enrolled-sortie-workers) passed on `4b3a397`. It verified native execution, four tests, AArch64 output, client and worker reuse, session reuse, the retry path and C objects including edits and diagnostics. In its separate automatic case three worker cache hits and one local action completed. The unchanged case restored all four actions locally.

### Metric definitions

**Count work first.** Keep the pairs together when measuring changes. A hit rate can improve while CPU time, disk activity or network traffic rises. A faster elapsed time can also reflect a quieter host. The site reports the median and linearly interpolated 95th percentile of the individual durations. For each metric, sort the values and interpolate between neighbors at zero-based index `p × (n − 1)`. Durations come from Go's monotonic elapsed clock. The Linux process counters include waited-for children. Neither worker CPU nor all SSH overhead can be inferred from them. File-system input and output are the Linux resource-usage block counts, not application bytes or hardware I/O measurements.

Count each eligible object request once. A client `hit` reuses the local result. A `remote` completion with `cached=true` reuses a worker result. A fresh local or remote compile is a result miss. Count rejected directory suggestions, retries, pass-throughs and the final link separately. A missed directory lookup followed by a normal worker hit is still a worker hit. Do not infer compilation from a worker reservation. Report actual compiler starts separately if there is a race or a retry.

Compare wall time, client CPU, peak resident memory, block I/O, requested source and output bytes, protocol bytes and worker contacts. Specify what the transport counters exclude. Show cold-path overhead and regressions as well as improvements. Present the comparison as an offline, accessible HTML5 page with labeled charts, a data table, methodology and links to the tests.

## Scale

Read [the scheduler and directory measurements](routing.md#matching-with-simulated-enrollment) separately. The scheduler chose the right two holders through a simulated billion positions. A real directory read with three published copies used one request over the same range sizes. Scanning every copy of a heavily replicated key can require many page requests. The [raw lookup samples](result-directory.csv) show that cost without worker or network latency.

Hold requested objects and number of copies fixed while increasing simulated enrollment from 2 to 10,000, 100,000, 1 million, 10 million, 100 million and 1 billion. Record lookup and scheduling work separately from one-time enrollment. Then vary the number of copies for a single key and put a valid copy beyond the first page. Report live host counts separately. Simulated positions are distinct from live machines.
