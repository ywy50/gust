---
kind: cookbook
topic: Sortie workers
audience: operators
---

# Distribute Zig compilations with Sortie

Gust connects to running Sortie shell sessions via `sortie exec`. The client owns the build graph, package manager, and tests; workers compile independent artifacts. Enroll only trusted workers (they receive sources and return code executed locally).

## Enroll sessions once

```mermaid
flowchart LR
    accTitle: Enroll, verify, and use Sortie workers
    Reserve([Reserve trusted capacity]) --> Start[Start an allocated gust session]
    Start --> Save[gust workers set]
    Save --> Check[gust workers check]
    Check -->|Verified toolchain| Build([Run a build with Gust])

    classDef control fill:#e0f2fe,stroke:#0369a1,color:#0c4a6e,stroke-width:2px;
    classDef verified fill:#ccfbf1,stroke:#0f766e,color:#134e4a,stroke-width:2px;
    classDef worker fill:#ffedd5,stroke:#b45309,color:#78350f,stroke-width:2px;
    class Save control;
    class Reserve,Start worker;
    class Check,Build verified;
```

First reserve capacity with the fleet owner. For an allocated Grok slot, start a fresh session from a clean, pushed Gust repository the provider can access. Sortie sends that repository identity to the provider. Sortie 0.51.0 includes the `gust` profile, which prepares a Linux worker with Bubblewrap. Launch one session at a time. Gust accepts [any valid session name](../contracts/configuration.md#worker-names). Sessions for work on Gust itself use the `gust-` prefix. Use a no-turn keepalive service while the workers are in use.

```sh
sortie run --backend=grok --rendezvous=tailcat --no-hold --keep -d --name gust-1 gust
```

Save and verify existing sessions (persisted per user):

```sh
gust workers set gust-1
gust workers check
```

Reach Sortie through an SSH gateway (`--via`):

```sh
GUST_SORTIE=go/bin/sortie gust --via=buildhost workers set gust-1 gust-2 gust-3 gust-4
gust workers check
```

`workers check` uploads Gust's Linux x86-64 worker and checks for a matching Zig toolchain, downloading and SHA-256-verifying pinned official 0.16.0, 0.17.0, or 0.17.1 Linux x86-64 archives (`curl`, `tar`, `xz`) if needed before accepting sources. Matching requires the same Linux x86-64 Zig distribution on the client; other clients compile locally.

If a worker's archive download times out, provision the matching portable Zig distribution in `~/.cache/gust/worker/tools/<version>/` on that worker, with `zig` and `lib` side by side. Transfer only those toolchain files and confirm the fingerprint with `gust workers check` before submitting builds.

## Build normally

```sh
gust --trace zig build
gust --trace zig build test
```

Local CPUs run first; workers receive overflow, and an idle client repeats a job whose worker takes twice as long as usual. Zig may start [four jobs per client slot](../designs/job-budget.md#job-limit) so that workers have enough to do. A build with many tests or code generators [keeps the lower limit](../designs/job-budget.md#tests-and-other-programs-of-the-project), so they never run more at once. Force remote placement with `GUST_ROUTE=remote` or tune local concurrency with `GUST_LOCAL_JOBS` ([routing measurements](../reports/routing.md)). Cargo follows the same rule—[pass `-j` above local CPUs](traditional.md#cargo-and-rustc).

```sh
GUST_ROUTE=remote gust --trace zig build
```

Client hits need no network; failed workers retry on another connected worker before falling back locally. Force local execution with `gust --local zig build`.

## Keep sessions open

Verified sessions remain open for 10 idle minutes (`gust workers check` pre-opens them). Set `GUST_KEEPALIVE` to `off` or a duration such as `1h`. [Worker status](../contracts/cli.md#worker-status) follows the selected provider and gateway. A keeper from an earlier release can report no matching sessions until it exits. Use `gust workers disconnect` to close all kept routes before checking again.

```sh
gust workers list
gust workers disconnect
export GUST_KEEPALIVE=off
```

Each host runs one worker process for all its jobs, so only the first waits on `sortie exec`. Gust spreads across idle workers first, then prefers workers already holding inputs; workers cap parallel compiles to CPU count while preparing queued jobs (override with [`GUST_WORKER_SLOTS`](../contracts/configuration.md)). Unreachable workers are skipped for the rest of the build.

## Manage worker storage

Use the name of an enrolled worker. The example uses `gust-1`. Check usage before choosing a budget.

```sh
gust cache stats --worker gust-1
```

Preview what would be reclaimed with a 10 GiB target. This leaves the worker's action records and blobs unchanged.

```sh
gust cache prune --worker gust-1 --max-size 10G --dry-run --json
```

To evict older results on that worker, apply the one-time target explicitly.

```sh
gust cache prune --worker gust-1 --max-size 10G
```

The command can bootstrap the Gust binary and initialize missing directories. It needs no project or compiler. Recent blobs may keep usage above the target. See [cache maintenance](../contracts/cli.md#cache-maintenance) for scope and [fleet checks](fleet.md#check-worker-cache-care) for safe verification.

## Stop using workers

Clear enrollment (closes kept sessions, leaves VMs running—Sortie owns VM lifecycle):

```sh
gust workers clear
```

Run [fleet checks](fleet.md) to verify placement, outputs, and fallback. C/C++ can reuse enrolled sessions via opt-in [distcc over Sortie](distcc.md) (not enabled by Zig enrollment alone).
