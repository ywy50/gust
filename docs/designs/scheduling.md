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
3. When local slots go idle with no waiting work, race outstanding remote actions locally and keep the first verified reply.
4. Retry failed remote actions locally.

Workers never block scheduling: they join once connected, abandoned if the build finishes first, and failed opens log `unavailable` once and skip for the build. Routing never alters action keys or validation.

### Zig worker cache affinity

**Superseded on 2027-01-01.** The [prototype](../reports/routing.md#zig-worker-cache-affinity) cannot discover which worker holds a result. Do not merge it.

Reuse the [portable action key](../research/zig-and-scheduling.md#finding-a-previous-zig-result) already calculated for the client lookup. On a miss that needs a worker, compute one preferred enrollment position before taking the scheduler lock. For up to 16 workers, use the largest hash of the key and worker name, stable across list permutations. Above that bound use jump consistent hashing on enrollment positions, including symbolic ranges. Appending positions preserves existing assignments except for keys that move to new positions. Reordering large lists or crossing the threshold can change assignments.

Keep local slots, gateway delay, FIFO, cancellation and retry rules. Prefer an idle connected stream over a new connection. Within a readiness class, choose minimum load, then the preferred worker, then known input bytes and enrollment order. Only when opening a worker anyway, choose the highest-ranked unused name in the small pool. For a collision in a larger pool, skip directly to the first unused position by tracking contiguous runs of used positions by their endpoints. Keep state proportional to workers touched. Bulk checks still report in enrollment order.

Route only through the pool's validated provider, gateway and worker name. No extra lookup messages or persistent placement files. A busy, failed or removed worker can cost a hit. Two jobs preferring the same worker can land differently on repeat builds. A worker validates its own cache and compiles on a miss. Preserve all input and output checks. A cached reply proves no input residency.

Test reversed worker and job order, cold and fresh clients in separate checkouts, input changes, eviction, worker loss, ties, cancellation and sparse ranges. Measure verified object bytes, source uploads, both wire directions, connections and elapsed time against the previous route. Keep timing outside correctness gates.

### Short Zig queues on a cold gateway

In automatic Zig builds over an SSH gateway, defer the first connection for up to [one second after first overflow](../research/zig-and-scheduling.md#short-queues-on-a-cold-gateway) while the queue fits one more batch of local work, capped at two waiting jobs. A longer queue starts workers immediately. This protects bursts of independent compilations even on a many-core client. The trade-off is up to one second later startup for a few long jobs.

Use a single cancellable timer per pool. Keep local requests live and preserve FIFO order. Never reset the deadline on new arrivals. On expiry, dispatch only remaining requests. Skip the window for existing worker reservations, a possible kept gateway session, direct connections, native compiler pools and forced routes. A keeper socket is only a hint to try connecting sooner. Retain every lease, handshake and output check.

Report the number of distinct workers reserved by the scheduler in Zig summaries with an enrolled pool. This counts cancelled attempts as well as successful ones. A zero proves no worker startup request. Verify actual SSH launches separately. Use the simulated clock for queue transitions and the live suite for placement and output parity.

### Local slots & parallelism

Default local slots = `max(1, min(CPUs, avail_GiB))`. Empirical 32-thread benchmark ([routebench](../cookbook/performance.md#3-compare-complete-builds), 32 debug programs, median of 3; [zig-and-scheduling.md](../research/zig-and-scheduling.md#zig)):

| Local slots | 2 | 4 | 8 | 16 | 32 (Zig default) |
| --- | ---: | ---: | ---: | ---: | ---: |
| Debug build | 5.37 s | 3.38 s | 2.36 s | 1.82 s | 1.68 s |

When no explicit `-j` is passed and `local_slots + workers > CPUs`, Gust passes that sum to Zig's runner (bounded by memory since tests/steps share `-j`); explicit `-j` always wins.

### Overtaking slow workers

Rule 3 eliminates tail latency from slow workers or large downloads without predictive models: idle local slots repeat in-flight remote actions (strictly lower priority than new queued actions), cancelling the loser and publishing only one result (the loser's busy session is dropped rather than returned to the keeper).

## Settings

`GUST_ROUTE` (`auto` default, `remote`, `local`), `GUST_LOCAL_JOBS` (positive integer), and `--local`. Overtaken `local` trace events record the reason (e.g., `finished before gust-2`).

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
