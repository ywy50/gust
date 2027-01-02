---
kind: design
topic: concurrent Sortie worker streams
audience: contributors
status: implemented
---

# Run several jobs per worker

**One worker process per machine handles all its jobs** as numbered [streams](../../internal/relay/stream.go), paying ~3.5 s `sortie exec` once per host and opening extra slots in one RTT.

```mermaid
flowchart LR
    accTitle: One SSH connection carries multiple worker streams
    Client[Gust client] <-->|One SSH connection| Relay[Gateway relay]
    Relay <-->|One Sortie session| A[Worker A process]
    Relay <-->|One Sortie session| B[Worker B process]
    A --- A1([Stream 1])
    A --- A2([Stream 2])
    B --- B1([Stream 1])
    B --- B2([Stream 2])

    classDef control fill:#e0f2fe,stroke:#0369a1,color:#0c4a6e,stroke-width:2px;
    classDef worker fill:#ffedd5,stroke:#b45309,color:#78350f,stroke-width:2px;
    classDef stream fill:#ccfbf1,stroke:#0f766e,color:#134e4a,stroke-width:2px;
    class Client,Relay control;
    class A,B worker;
    class A1,A2,B1,B2 stream;
```

Workers report effective CPU count at slot start. The client assigns one slot per worker first, scaling on demand up to 2× worker CPUs by default (`GUST_WORKER_SLOTS`). Workers cap active compiles independently so transfers overlap compilation. A failed stream retires only its slot; a lost session ends all slots on that host.

Client ranks workers by active jobs first, then known input bytes (tracking verified inputs and outputs while workers still verify all inputs). Shared stores reserve missing blobs in digest order via [Linux OFD byte-range locks](https://man7.org/linux/man-pages/man2/F_OFD_SETLK.2const.html) on one FD (per-digest lock files on macOS); dying uploads release locks so waiters retry.

Gateways normally share [one SSH relay](large-fleets.md#one-connection-many-streams). If the relay cannot run and direct SSH hits OpenSSH's default `MaxStartups` (10), Gust retries rejected logins with randomized exponential backoff (fixing 7/32 local fallbacks in a 4-worker live test; higher `MaxStartups` speeds large fleets).

After a failed open, the client stops opening streams to that worker for the rest of the build. Existing healthy streams remain available. A transport failure can retry once on an already open free stream at a different worker before returning to the local compiler.

Each stream carries one action at a time. [Small files travel with the request and the answer](hot-path.md#round-trips-per-job), so a small job waits for one round trip. Weighted compile slots need separate measurements and protocol work.

For ordinary `gust zig build`, use configured local slots plus the sum of explicitly configured worker slots as the automatic Zig job budget, with Zig's normal CPU count as the minimum. With automatic worker limits, use [four jobs per local slot](job-budget.md#job-limit) and at least one per worker. Keep explicit Zig `-j` and local-only modes authoritative. The job budget controls available graph work. Worker health, compiler admission, client memory and compile slots still control where work runs.

For `gust cmake --build PATH` with native C/C++ worker routing, use local slots plus the configured worker slots, or one per worker. Supply a CMake child environment default for supported Ninja and Unix Makefiles graphs. Keep Ninja's normal estimated width as the floor. Respect explicit job flags, build presets, native options, the environment's CMake parallelism setting and an inherited GNU Make jobserver. A plain configuration run and a local-only build get no new job setting.

For a top-level `gust make` with an active native C/C++ worker route, offer the same budget with Make's normal `-j` flag. Apply it only to ordinary build invocations with no existing choice. Respect explicit jobs, inherited flags and jobservers, and keep diagnostic and dry runs as requested. Make still decides which targets can run concurrently.

Verify placement and stream failures with the [local protocol peer](../../internal/fleet/pool_test.go), shared transfers and compilation limits with the [worker tests](../../internal/worker/slots_test.go), and the end-to-end route with the [fleet checker](../cookbook/fleet.md).
