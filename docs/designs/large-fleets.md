---
kind: design
topic: fleets of 100,000 machines and more
audience: contributors, operators
status: in progress
---

# One connection for any number of machines

## Goal

Serve 4, 100,000, or 1,000,000,000 workers with identical commands and no fleet-size cap: **a build pays only for the machines it uses, never for fleet size.**

## Current behavior

| Cost | Measured (2026-12-31) | Status |
| --- | --- | --- |
| SSH process/login per stream | 19/64 simultaneous logins refused | [Solved](#one-connection-many-streams): 1 SSH connection |
| `sortie exec` | ~3.5 s vs ~0.2 s SSH | Paid [once per worker](#one-process-per-machine) |
| Worker selection | ~6 µs/job at 100k and 1M workers | [Solved](#choose-without-looking-at-everyone) |
| Shared source upload | Once per worker from client | Client upload bottleneck (open) |
| Enrollment | Explicit list or one [numeric interval](#enroll-by-range) plus literal names | [One scan per pool](../reports/worker-setup.md#worker-command-preparation). [Numeric intervals](../reports/worker-setup.md#numeric-worker-enrollment) take constant space per interval. |

## Design

### Allocation under load

The [first allocation test](../reports/routing.md#automatic-allocation-with-a-full-client) found that the pool could use all one million ready streams, while the initial Zig build budget for one large range allowed one overflow job. Scaling requires exposing more independent work without starting a local process per enrolled worker. The [job limit](job-budget.md#job-limit) now gives workers at least three times the client's slots, also with a range. One client therefore still cannot keep a fleet of thousands busy.

When local slots are full and independent work is ready, which workers receive it? With enough ready jobs, use all healthy eligible workers. With fewer, use only those needed. Keep enrollment, reachability, assignment, actual compiler execution and accepted results separate.

For the [live pilot](sustained-compilation.md#follow-up-with-measurements-on-all-five-machines), measure the build initiator and each worker. A recorded race identifies a worker assignment even if the client supplies the result. A compiler observed running proves work began. Neither fact proves the result was used. The SSH gateway relays messages. The client makes placement decisions.

Separately exercise the actual scheduler with a full local allocation and ready worker slots at 2, 4, 256, 257, 1,000, 10,000, 100,000 and 1,000,000 workers. Compare the jobs the default build driver can expose with a backlog large enough for every worker. Report the number of ready workers used, unused and assigned twice before everyone received work. Compare numeric enrollment and explicit names. Test both sparse demand and excess demand. Preserve the distinction between connected streams and actual CPUs. Never turn a fleet count into an unbounded number of local compiler processes.

### One connection, many streams

**Implemented** ([relay/server.go](../../internal/relay/server.go), [gateway.go](../../internal/fleet/gateway.go), [decision 0005](../decisions/0005-relay.md)). Opens one SSH connection to the gateway running `gust __relay` (same verified binary upload as [workers](../architecture/build.md#worker-lifecycle), no open port, exits with connection), which runs the configured provider command per requested worker (`sortie exec` by default) and multiplexes numbered streams with per-stream receive windows. Worker bytes stay identical; the keeper holds the single SSH connection while the relay retains idle workers across clean handover frames. Active clients send keepalives every 15 s; silent relays/workers exit and release locks after 1 min, parked connections 1 min after idle timeout ([silence_test.go](../../internal/relay/silence_test.go)). Permanent SSH login errors abort that gateway immediately.

### One process per machine

**Implemented** ([worker-slots.md](worker-slots.md)). One worker process multiplexes all jobs per host over numbered streams, scaling slots with worker CPUs without a fixed cap.

### Send each file once

Client uploads missing blobs once to the relay's content-addressed cache; relay fans out to workers, which still verify SHA-256.

### Open only what the build needs

Open workers lazily one waiting job at a time (50 waiting jobs in a 100k fleet open ≤50 workers).

### Choose without looking at everyone

**Implemented** ([schedule.go](../../internal/fleet/schedule.go)). Only reserved workers need scheduling state. Active workers share one wait queue and group by load, comparing ≤16 tied workers for input affinity and failing over on open errors. The original [scheduler benchmark](../../internal/fleet/scale_test.go) measured 5.8 µs/job at both 1k and 1M workers (20k jobs on Ryzen 9 7950X, previously 60 µs at 10k). It excludes connection setup.

### Validate the selected worker

The [setup probe](../research/zig-and-scheduling.md#worker-reservations-and-enrollment) includes command preparation, which the scheduler benchmark excludes. Copy the ordered worker names into the pool at construction. Validate the entire private configuration once before the first connection, sharing the result across concurrent opens. Keep provider, gateway, name, duplicate and slot checks. An invalid unused name must reject the pool before any connection.

Resolve each reservation by comparing its name and position with the validated list. Reject invalid positions and mismatches before starting a direct or relay session. Standalone commands still validate their own configuration and membership. Test both routes, concurrent selection and caller mutation. Compare first and subsequent selections separately. Copying and validating an explicit list still costs time and memory proportional to enrollment size.

### Several gateways

One relay handles ~1,000 workers; partition larger fleets into gateway **groups** (1 connection/group), and chain relays hierarchically using the same protocol (1,000 fan-out → 10⁶ at 2 levels, 10⁹ at 3).

### Enroll by range

Use `gust workers set --ranges gust-01..gust-04 gust-spare` for one inclusive numeric range followed by optional literal names. Without the flag, dots [remain literal](../research/zig-and-scheduling.md#numeric-worker-suffixes). Never infer a range from an environment override or discover sessions. Encode the first entry as `[gust-01..gust-04]` in the trusted file. Older clients reject the brackets instead of silently using a different destination.

Validate both endpoints and every literal before saving. Require the same nonempty prefix, decimal suffixes in increasing order and matching widths when zero-padded. Reject extra ranges, malformed input, overflow and duplicate names, including literals inside the range. Compare membership by formatting the candidate number back to the exact text. Keep the original ordering and provider rules.

Native compiler pools compute a name from its index only when reserving it. Cache maintenance requires a single exact member. Avoid implicitly requesting billions of local graph jobs. For ranges above 256 entries, use the declaration count for the automatic job estimate, summarize the range in listings and require explicit names for bulk operations that materialize the whole list, including `workers check`, distcc and Rebrew. Existing explicit lists and native worker connections retain their existing behavior. Multiple ranges and groups remain future work.

## What more machines cannot do

**Parallelism is bounded by ready compilations** (e.g., 40 Zig artifacts use ≤40 workers); huge fleets benefit large C/C++/Rust builds, multi-target matrices, or shared fleets. Returning outputs also hits client bandwidth/disk (100k × 12.6 MB > 1 TB); remote-resident outputs require build-tool support and are separate.

## Settings

Accept ranges in worker names, group lists (`workers`/`via`/`sortie`) in `workers.json` (backward-compatible), and remove fixed caps on `GUST_WORKER_SLOTS`.

## Failure handling

An automatic pool stops requesting new connections after a shared enrollment or binary failure, a failed gateway login or a failure to start the local provider process, including its pipes and temporary log. Preserve the original failure, any connected streams, already reserved work and FIFO local fallback. Separate failures after a provider launches can depend on the chosen machine. Keep trying another worker for those. A new build retries setup.

Single-worker failures fail over and aggregate in summary; relay failures requeue all jobs, reconnect once, then continue on other groups/client; unrunnable relay falls back to per-stream SSH; slow workers are [overtaken](scheduling.md#overtaking-slow-workers); stalled readers block only their own stream window.

## Implementation steps

1. ~~O(1) load buckets + wait queue.~~ Done.
2. ~~Numbered stream multiplexer package + tests.~~ Done.
3. ~~Gateway relay + kept single SSH connection.~~ Done.
4. ~~Multi-job single worker process.~~ Done.
5. Relay content-addressed blob cache.
6. One numeric range implemented. Multiple ranges and groups remain open.
7. Relay-to-relay chaining.

(Coordinate steps 4–5 with Rust worker protocol changes.)

## Checks

Scheduler benchmark at 100k workers (≤O(log N)); 10k-worker offline relay test with seeded random faults (every job completes once); stalled stream does not block siblings; 1 SSH process regardless of fleet size; cancel leaves zero stray processes; corrupted relay byte detected; live parity check direct vs relay.

## Measurement

Compare direct vs relay on 4 workers at 4/16/64 streams (first/last start time, uploaded bytes, client procs, RSS, CPU); simulate 1k/10k/100k workers for scheduler/relay (label simulated vs live clearly).

## Out of scope

VM lifecycle management, listening daemons, remote-resident outputs.

## Open questions

- Why does `sortie exec` take ~3.5 s, and can Sortie keep it warm?
- Practical `sortie exec` concurrency per gateway (sets group size).
