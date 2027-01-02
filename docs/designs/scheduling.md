---
kind: design
topic: choosing between local and remote compilation
audience: contributors
status: implemented
---

# Compile where it finishes first

## Goal

Add worker capacity without ever making a build slower than compiling locally.

## Current behavior

[route.go](../../internal/fleet/route.go) defaults to `GUST_ROUTE=auto`: fills local slots first, opens workers asynchronously on overflow, dispatches waiting actions to the first free slot, and overtakes slow workers once the client runs out of new work (24 debug programs: [2.3 s vs 32.6 s](../reports/routing.md) for all-remote; a single 9.9 MB debug object takes [5.3–6.0 s remotely](../reports/sessions.md) vs ~1.5 s locally). `GUST_ROUTE=remote` queues every miss on workers; [worker-slots.md](worker-slots.md) caps streams on both routes.

## Design

### Routes

```mermaid
flowchart TD
    accTitle: Automatic placement of compile misses
    Miss([Cache miss]) --> Free{Free local slot?}
    Free -->|Yes| Local[Compile locally]
    Free -->|No| Queue[Queue action and open workers as needed]
    Queue --> First{First slot to free up}
    First -->|Client| Local
    First -->|Worker| Remote[Compile on worker]
    Remote -->|Remote failure| Retry[Retry or fall back locally]
    Remote -.->|Idle client and empty queue| Race[Race remote action locally]
    Local --> Done([Publish first verified result])
    Remote --> Done
    Retry --> Done
    Race --> Done

    classDef control fill:#e0f2fe,stroke:#0369a1,color:#0c4a6e,stroke-width:2px;
    classDef verified fill:#ccfbf1,stroke:#0f766e,color:#134e4a,stroke-width:2px;
    classDef worker fill:#ffedd5,stroke:#b45309,color:#78350f,stroke-width:2px;
    class Miss,Free,Local,Queue,First control;
    class Done verified;
    class Remote,Retry,Race worker;
```

1. Take a free local slot if available.
2. Otherwise take the first free local or remote slot.
3. When local slots are idle with no waiting work, race remote actions whose worker is [overdue](job-budget.md#repeating-a-workers-job) locally and keep the first verified reply.
4. Retry failed remote actions locally.

Workers never block scheduling: they join once connected, abandoned if the build finishes first, and failed opens log `unavailable` once and skip for the build. Routing never alters action keys or validation.

### Discover verified Zig results

On a client miss, the [Zig scheduler](../../internal/fleet/discovery.go) checks for existing objects before scheduling a new compile. The [result directory](result-index.md) lists workers that previously returned the exact portable action key. This key covers the compiler, target, options and inputs. It never assigns a machine. [Protocol research](../research/zig-and-scheduling.md#finding-exact-worker-results) explains why ordinary submissions cannot safely probe caches.

#### When to look

1. A verified local hit ends the search. Skip discovery for local-only actions, explicit local mode, disabled caching and empty enrollment.
2. A direct provider can consult a private local directory even when the client has a free compiler slot. A known result can avoid that compile. Automatic routing keeps the [cold gateway window](#short-zig-queues-on-a-cold-gateway) and uses available local slots without starting SSH just to search. When remote work is needed, query the gateway directory over the existing relay. Forced remote mode checks before requesting a worker compile.
3. Group concurrently ready misses for 4 ms. Deduplicate exact keys and query up to 256 at a time. Share a successful transfer among requests for the same key. Never hold the pool lock during directory I/O, connection setup or result transfer. Cancel pending work with the build.
4. Scope each answer to the current provider and gateway. Accept only names in the validated enrollment. Index explicit names once per pool. Resolve numeric ranges arithmetically and allocate scheduling state only for machines touched. A directory cannot introduce a new destination.

Read up to 16 locations per key initially. Before matching competing requests, read up to 16 additional pages across the batch, one per affected key in turn. This can reveal an alternative to a busy or contested holder or an enrolled copy behind a page of removed workers. A better assignment deeper in the directory can be missed. The limit applies only to advance planning. If no copy succeeds, keep reading pages for that key while other requests proceed. Stop on success, exhaustion, timeout or cancellation. Release the cursor when the batch finishes.

#### When jobs compete

| Known copies | Two ready requests | Placement |
| --- | --- | --- |
| A and B hold `add.o`. Only B holds `mul.o`. | `add` first, then `mul`, or the reverse | A returns `add.o`. B returns `mul.o`. |
| Only B holds both results | `add` and `mul` | B returns both, in sequence if needed. A compiles neither. |
| A and B hold both results | `add` and `mul` | Use both when free. Prefer less busy holders. |
| A lost its copy. B still holds it. | `add` | Try B before authorizing any compile. |

Match each batch against free holders. Start with jobs having the fewest choices. Reassign a flexible job within the batch when that frees a needed worker. Break equivalent choices by current load and enrollment order. A job whose only copies are busy waits for a transfer instead of compiling on an idle nonholder. Never preempt a transfer already sent or wait for a future job to appear. Independent builds and later batches can observe different loads.

#### Fetch and recover

Open a [cache-only stream](../../internal/worker/result.go) over the selected trusted worker connection. Send the action digest, with no source data or command to execute. The worker checks the record and referenced blobs. A miss ends the request without starting Zig or asking for inputs. Reuse the existing output transfer and hash verification. Validate the Zig reply against the original plan on the client, recheck current inputs, restore verified files and refresh the directory only on success. Count an accepted copy as `remote` with `cached=true`, `discovered=true` and zero input bytes. Never record a failed or overtaken result.

Each worker serves one cache-only transfer at a time alongside ordinary compiler slots. Each attempt has a 15-second context within a 45-second batch budget. These deadlines limit discovery waits, including contention for that worker. A slow or large transfer can exhaust its budget.

A stale record cannot authorize a compile. Invalidate a confirmed missing or damaged copy only if its directory version still matches. A timeout, disconnect or permission error leaves the advertisement intact. Try other enrolled holders. If no usable copy remains, return to ordinary local and remote scheduling with its existing retry and cancellation rules.

An empty directory cannot discover a cache populated before registration, outside this route or by a different user of a direct provider. Normal submissions can still hit such a cache and register it. Never broadcast a miss or require manual worker inventory. See [acceptance checks](../roadmaps/plan.md#discover-verified-zig-results).

### Short Zig queues on a cold gateway

In automatic Zig builds over an SSH gateway, defer the first connection for up to [one second after first overflow](../research/zig-and-scheduling.md#short-queues-on-a-cold-gateway) while the queue fits one more batch of local work, capped at two waiting jobs. A longer queue starts workers immediately. This protects bursts of independent compilations even on a many-core client. The trade-off is up to one second later startup for a few long jobs.

Use a single cancellable timer per pool. Keep local requests live and preserve FIFO order. Never reset the deadline on new arrivals. On expiry, dispatch only remaining requests. Skip the window for existing worker reservations, a possible kept gateway session, direct connections, native compiler pools and forced routes. A keeper socket is only a hint to try connecting sooner. Retain every lease, handshake and output check.

Report the number of distinct workers reserved by the scheduler in Zig summaries with an enrolled pool. This counts cancelled attempts as well as successful ones. A zero proves no worker startup request. Verify actual SSH launches separately. Use the simulated clock for queue transitions and the live suite for placement and output parity.

### Local slots & parallelism

Default local slots = `max(1, min(CPUs, avail_GiB))`. Empirical 32-thread benchmark ([routebench](../cookbook/performance.md#3-compare-complete-builds), 32 debug programs, median of 3; [zig-and-scheduling.md](../research/zig-and-scheduling.md#zig)):

| Local slots | 2 | 4 | 8 | 16 | 32 (Zig default) |
| --- | ---: | ---: | ---: | ---: | ---: |
| Debug build | 5.37 s | 3.38 s | 2.36 s | 1.82 s | 1.68 s |

With workers and no explicit `-j`, Gust passes local slots plus one job per worker to Zig's runner if that exceeds the CPU count. On Linux with Zig 0.17.1 it passes [four jobs per local slot](job-budget.md#job-limit) unless the build starts [more programs than the lower limit](job-budget.md#tests-and-other-programs-of-the-project). Explicit `-j` always wins.

### Overtaking slow workers

Rule 3 limits tail latency from slow workers or large downloads: idle local slots repeat in-flight remote actions once a worker takes [twice its usual time](job-budget.md#repeating-a-workers-job) (strictly lower priority than new queued actions), cancelling the loser and publishing only one result (the loser's busy session is dropped rather than returned to the keeper).

### Show one build on GitHub Pages

Use the [calculator](../research/zig-and-scheduling.md#one-calculator-build) as an illustration. Show the complete graph at rest and let readers play, pause, step or reset it. Keep both independent objects visible as they return to the client for verification and linking. Show the program's output as a separate run. Make the controls keyboard accessible and skip movement with reduced motion.

Offer three placements for uncached jobs. Start with the guide's explicit worker route, two ready workers and one slot each. Show an automatic example with one available client slot and a worker that finishes the overflow job first. Keep both jobs on the client in local mode. An edit to addition keeps the client's multiplication object and changes the output. Switching settings updates the paths and explanation together. Keep simulated steps separate from measurements and never infer durations from playback.

Test the built offline page against the sources, placement check and route settings. Exercise playback and route changes, check phone and desktop layouts and verify the deployed link.

## Settings

`GUST_ROUTE` (`auto` default, `remote`, `local`), `GUST_LOCAL_JOBS` (positive integer), and `--local`. Overtaken `local` trace events record the reason (e.g., `finished before gust-2`).

### Interactive routing guide

Two tabs answer two questions. **Caching** asks whether somebody already has a file. **Scheduling** shows who compiles the files nobody has.

[Scheduling](https://ywy50.github.io/gust/?tab=scheduling) plays a whole build on a timeline with four local places and up to four workers. Its [model](../../scripts/cache-scheduling.js) applies the rules under [Routes](#routes), including second attempts and the number of files Zig asks for at once. [TestPagesScheduling](../../internal/fleet/pages_schedule_test.go) runs the same builds through `Pool.do` on a simulated clock and compares every start and winner. Lengths are examples and never measurements. The short wait before opening a cold gateway is explained in the text.

[Caching](https://ywy50.github.io/gust/?tab=routing) follows an eligible `add.zig` call through to its `add.o` object. The [model](../../scripts/cache-routing.js) assumes an empty Zig project cache, one enrolled worker and the [scheduler’s decision order](../research/zig-and-scheduling.md#which-choice-sends-a-zig-job-to-a-worker). Only the [route setting](../contracts/configuration.md) changes the trace command. Load, cache contents, connection state and race winners illustrate possible conditions. See [measured builds](../reports/worker-cache-discovery.md) for actual placement and timing.

Rebuild the offline page and check the [1,080 combinations and playback controls](../../scripts/cache-routing.test.mjs) with the Pages tests.

```sh
scripts/headless.sh node --test scripts/cache-*.test.mjs
scripts/headless.sh node scripts/cache-report.mjs .scratch/site
```

On Caching, readers pick one of seven named situations and who should compile. **Mix your own situation** exposes every condition. `--local` and `GUST_WORKERS=off` follow the same path as `GUST_ROUTE=local`, so the page names them in the text instead of offering them as choices. Picking an option plays its path. With reduced motion the picture changes without playback.

Open `.scratch/site/index.html?tab=routing` offline in headless Chromium. Pick **The worker deleted it**, then under **Mix your own situation** let worker A's file be unusable. The new path starts at step one, rejects the result and compiles locally. Check keyboard selection with the arrow keys, pause and resume, 320 px and desktop widths, and a client copy combined with **Workers first**.

### Cancellation after dispatch

The [queued handoff](../research/zig-and-scheduling.md#worker-reservations-and-enrollment) transfers ownership when the scheduler delivers a reserved slot. If the receive wins and cancellation is visible before submission, return the unused slot exactly once, without retiring its connection. A failed selection can carry the last failed slot for diagnostics. It grants no reservation. Keep local slot handling independent. Test cancellation on either side of dispatch and verify stream, host and pool counts after shutdown.

## Failure handling

Lost workers retry locally within local slot limits; cancellation stops waiters/compilers and drops mid-message sessions; low memory reduces local slots (min 1) while workers absorb overflow.

## Implementation steps

All six steps complete: split local/worker slots in `internal/fleet`, added `GUST_ROUTE`/`GUST_LOCAL_JOBS`, implemented local-first overflow, raised default runner `-j`, added idle overtaking, and defaulted to `auto`.

## Checks

Deterministic tests (simulated clock + gated compilers) verify: single miss opens no worker; 2 local + 4 workers fill all 6 slots; blocked workers never delay local work; failed worker retries once within limits; cancellation leaves zero processes/busy sessions; explicit `-j`/`--local`/`GUST_WORKERS=off` preserved; idle overtake beats hung workers without starving waiters; `-race` passes on 100 seeded fault-injected actions.

## Measurement

Interleaved `local`, `remote`, and `auto` on 4 workers (1/4/16/64 misses, small & debug outputs, cold & open sessions): `auto` matches the better fixed route within noise.

## Out of scope

Speculative racing while work waits (wastes CPU); splitting single Zig compiles ([Decision 0001](../decisions/0001-compiler-boundary.md)).

## Open questions

- Multi-action concurrency per worker (addressed in [worker-slots.md](worker-slots.md)).
