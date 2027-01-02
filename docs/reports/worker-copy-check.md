---
kind: report
topic: worker cache availability before an automatic Zig rebuild
audience: users, contributors
date: 2027-01-02
---

# Which saved programs could Gust find?

The [original 100 pairs](worker-cache-discovery.md#which-results-could-have-been-reused) counted completed jobs. Workers returned 551 saved results out of 16,600 jobs with discovery. That is 3.32% of all jobs and 75.58% of the 729 results workers delivered. **Neither percentage tells us how many available copies Gust found.** Those builds did not record what was on each worker.

## Example from the 64-program rebuild

On the [input with discovery](cache-discovery/inventory-5-candidate.jsonl), workers 1 and 2 each had two verified programs. The other workers had none. The client accepted three saved programs and compiled `part11` even though worker 2 had its exact result. That is **3 of 4 available programs**, **3 of 64 numbered programs** and **3 of 70 jobs** including supporting work. Gust recorded 36 key lookups and three successful fetches. We cannot tell whether Gust would have saved time by fetching the fourth program.

| Program | Verified on | Result the build used |
| --- | --- | --- |
| `part0` | Worker 1 | Saved result from worker 1 |
| `part11` | Worker 2 | New compilation on the client |
| `part13` | Worker 1 | Saved result from worker 1 |
| `part39` | Worker 2 | Saved result from worker 2 |

## What counts as available

Suppose the client finished `part12` first. Worker 3 might have finished too and kept a copy. We include that program if we verify a copy before the next build. Conversely, if worker 3 supplied the original result and all copies disappeared, we exclude it.

We compare each program with its plain Zig executable. Count one opportunity per program with at least one verified copy. Count a success when one of those verified workers returns a cached result that the build accepts. Divide successes by opportunities. With zero opportunities the rate is undefined. A compilation on the client can be a reasonable choice even if we verified a copy. This test cannot tell which choice would have been fastest for an individual program.

## Method

The [plan committed before inspection](https://github.com/ywy50/gust/blob/67cbac1/docs/designs/sustained-compilation.md#measure-copies-independently-before-a-rebuild) predicts a higher recovery fraction with discovery on each project. Equal or lower recovery contradicts the prediction for that project. Compare each pair separately.

* Use the [64 and 309 program graphs](large-programs.md) in that order. Each executable parses a JSON record with a seed, a program number and 256 numbers. It checks their position-weighted sum. The compiler optimizes for speed. The six supporting jobs count toward time and whole-build totals only.
* Run [with discovery](https://github.com/ywy50/gust/commit/4b3a39732bab0bec256472e16266194f8c478abd) first, then [without discovery](https://github.com/ywy50/gust/commit/e84b9606fcc71e968751a863264f1da10906c3da). Each uses its own original seed. Keep the [same client, gateway, four VMs and worker caches](live-load.md#setup). Leave placement automatic and preserve the default 36 build slots. No copies are planted, listed in advance for Gust or removed.
* Verify plain Zig, then Gust with workers off. The [controller](../../scripts/projectcheck/copies_test.go) obtains every numbered action key from that local build. In batches of at most 128, the [observer](../../scripts/projectcheck/cpusample/copies.go) checks only those keys on each worker. It reads the action record, parses the Zig 0.17.1 reply, checks every output's size and content digest and requires an executable matching plain Zig.
* Start a separate automatic build with an empty client Gust cache. Match the keys and compare every installed file and program exit with plain Zig. Then clear Zig’s project cache and installed files, retain the local Gust store and verify a second automatic rebuild. Preserve the command clocks before checking outputs. Inspecting files, running executables and validating outputs are outside those clocks.

The inspection takes time. The four observations are sequential and can warm the operating system’s file cache. A copy can disappear, a connection can fail or a worker can become busy before dispatch. This measures saved files at inspection time. It cannot establish that every worker would respond at dispatch or that Gust should fetch every result. Starting stores, cache histories and seeds differ. The 309-program project already had an earlier [rebuild](large-programs.md#rebuilding-the-309-programs). One pair per project cannot establish a typical speedup or statistical significance.

## Read the evidence

The [importer](../../scripts/cache-collect.mjs) keeps the inspection between the local and automatic timings. Each of the four strings in `Stores` lists numbered programs starting at `part0`. A `+` means verified, `-` means absent and `!` means invalid. An incomplete inspection produces no rate. `InventoryUS`, `WallUS` and `CPUUS` are microseconds.

In the empty-client `Placement`, `L` means compiled locally. Digits 1 through 4 mean compiled on the corresponding worker. Letters A through D mean a cached result from workers 1 through 4 after a directory lookup. Lowercase letters mean a cache hit when sent to compile. A hit from a worker we did not verify is reported separately. The [report tests](../../scripts/cache-inventory.test.mjs) check that an unverified supplier cannot earn credit and that partial measurements cannot silently change earlier records.

## Reproduce

Follow the [study setup](../designs/sustained-compilation.md#measure-the-follow-up), including the two historical development builds and the observer built from this checkout. Use the four authorized workers with the original cache history. A new fleet measures a different starting state. For a new study, run the original trials and the earlier trial 7 rebuild first. Keep new observations separate from the published files.

Check trial 5 first. The two switches repeat the original inputs and inspect the worker files before automatic scheduling.

```sh
GUST_HEADLESS_MEMORY=26G GUST_HEADLESS_TASKS=3500 scripts/headless.sh go test -timeout 3h -count=1 -v -run '^TestInstrumentedLoad$' ./scripts/projectcheck -args -live-load="$PWD/.scratch/cache-study" -live-trial=5 -live-programs=64 -live-fields=256 -live-optimization=fast -repeat-cache -check-copies
```

Repeat with the 309-program project after both versions finish.

```sh
GUST_HEADLESS_MEMORY=26G GUST_HEADLESS_TASKS=3500 scripts/headless.sh go test -timeout 3h -count=1 -v -run '^TestInstrumentedLoad$' ./scripts/projectcheck -args -live-load="$PWD/.scratch/cache-study" -live-trial=7 -live-programs=309 -live-fields=256 -live-optimization=fast -repeat-cache -check-copies
```

In a separate study checkout without published inspection files, import the completed records. The importer refuses to replace a previously published measurement. Regenerate the page and check the evidence.

```sh
scripts/headless.sh node scripts/cache-collect.mjs .scratch/cache-study 5 --inventory
scripts/headless.sh node scripts/cache-collect.mjs .scratch/cache-study 7 --inventory
scripts/headless.sh node scripts/cache-report.mjs .scratch/site
make pagescheck
```
