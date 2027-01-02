---
kind: cookbook
topic: Zig fleet verification
audience: contributors, operators
---

# Verify distributed Zig builds

[scripts/fleetcheck/main.go](../../scripts/fleetcheck/main.go) verifies placement and outputs on Linux x86-64 by cross-checking Gust's JSON trace against installed binaries, test results, and ELF headers (catching hidden local retries).

## Check offline first

Requires Go 1.27.5+, Zig 0.17.1 or 0.16.0, `gzip`, and `sha256sum`; run [headlessly](headless.md):

```sh
make build
scripts/headless.sh go run ./scripts/fleetcheck
```

Exercises real worker binaries, compiler, and protocol through a local `sortie exec` stand-in with private worker homes/caches (refuses SSH and downloads, ignores enrolled sessions/env, copies only [examples/zig/build.zig](../../examples/zig/build.zig) and `src`; launcher keeps its Zig global cache).

Test Zig 0.16 (`zig16`) or an installed `gust` binary:

```sh
scripts/headless.sh env GUST_ZIG=zig16 go run ./scripts/fleetcheck --workers=gust-1,gust-2
scripts/headless.sh go run ./scripts/fleetcheck --gust "$(command -v gust)"
```

## Check worker result discovery

The [controlled comparison](../reports/routing.md#discovering-zig-results) runs real worker executables with private caches. It requires Linux x86-64, Bash, `tee`, Zig 0.17.1 and Go 1.27.5. The test suite also runs this fixture when `GUST_TEST_ZIG=zig` is set.

The two-object replay makes two publications. With three directory requests, both lookups shared one batch. Require addition from A and multiplication from B. Four requests mean two independent batches. If B is first in the worker list, an earlier addition request can finish on B before Gust sees multiplication. In either case both results must be verified, have no source uploads and match the plain objects. [The deterministic scheduler check](../../internal/fleet/discovery_test.go) exercises both arrival patterns without depending on process timing.

For a comparison, build the original binary from the exact Git tree at `e84b960` in a new private directory. The current test driver can then measure that executable without changing the checkout.

```sh
mkdir -p .scratch
baseline=$(mktemp -d "$PWD/.scratch/worker-before.XXXXXXXX")
git archive e84b960 | tar -x -C "$baseline"
(cd "$baseline" && REVISION=e84b9606fcc7 scripts/headless.sh scripts/build.sh gust)
```

Measure the earlier route. The baseline mode reports the actual placement and skips the new discovery assertions.

```sh
scripts/headless.sh env GOMAXPROCS=3 GUST_TEST_ZIG=zig go test -count=3 -v ./scripts/fleetcheck -run '^TestDiscoverZigResults$' -args -discovery-gust="$baseline/gust" -discovery-baseline
```

Build the candidate and verify fresh-client discovery, stale-copy recovery and clean reuse.

```sh
make build
scripts/headless.sh env GOMAXPROCS=3 GUST_TEST_ZIG=zig go test -count=3 -v ./scripts/fleetcheck -run '^TestDiscoverZigResults$' -args -discovery-gust="$PWD/bin/gust"
```

For independent compiler-start counts, repeat each command with `-count=1` and append `-discovery-exec` to its arguments. This requires `strace` and permission to trace child processes. Keep its times separate. To capture [the CSV columns](../reports/zig-discovery-offline.csv), append `-discovery-csv="$PWD/.scratch/controlled.csv"` to every invocation, starting with an absent file. Run the three timed baseline trials and the traced baseline first, then the three candidate trials and the traced candidate. Remove the temporary baseline directory after saving the sanitized evidence.

Measure assignment to two known holders in symbolic ranges, excluding directory I/O and worker connections.

```sh
scripts/headless.sh go test ./internal/fleet -run '^$' -bench '^BenchmarkResultMatching$' -cpu 1 -benchtime=100ms -count=3
```

## Check enrolled Sortie workers

Trusted workers only (receives fixture inputs, may bootstrap Zig, returns native executables run locally). Inspect enrollment, then run against 1–4 enrolled `gust-*` sessions (this project's live checks refuse other Sortie names, which [Gust itself accepts](../contracts/configuration.md#worker-names); keeps saved Sortie path/gateway, never manages VMs; final outage checks stay offline):

```sh
scripts/headless.sh bin/gust workers list
scripts/headless.sh go run ./scripts/fleetcheck --live
```

Narrow to specific already-enrolled sessions (unknown names fail pre-connect):

```sh
scripts/headless.sh go run ./scripts/fleetcheck --live --workers=gust-1,gust-2
```

Compare 1 vs 4 streams on one worker (fresh keys, verified placement/outputs; timing reported separately):

```sh
scripts/headless.sh go run ./scripts/fleetcheck --live --workers=gust-1 --compare-slots=4
```

## Measure worker setup

Measure [command preparation](../reports/worker-setup.md#worker-command-preparation) for four, 100,000 and one million simulated names. This compares a standalone command, the first worker in a fresh pool and another command after validation. No worker starts.

```sh
GOMAXPROCS=3 scripts/headless.sh go test ./internal/fleet -run '^$' -bench '^BenchmarkWorkerCommand$' -benchtime=300ms -count=5
```

[BenchmarkWorkerSetup](../../internal/fleet/bootstrap_test.go) opens a fresh worker session and compiler slot over an existing in-memory gateway. It counts both directions including the bootstrap script, handshakes and stream closes. Allocation totals include both peers. The worker binary is present and the fixture checks protocol framing without invoking Zig. Measure real process and network costs separately with the [paired startup check](verification.md#compare-worker-startup).

```sh
GOMAXPROCS=4 scripts/headless.sh go test -run='^$' -bench='^BenchmarkWorkerSetup$' -count=5 -benchtime=500x ./internal/fleet
```

For the cold client cache, use a packaged Linux amd64 executable. The benchmark removes only its temporary copy between iterations and checks its digest outside the timer.

```sh
GOMAXPROCS=4 GUST_WORKER_BIN="$PWD/bin/gust" scripts/headless.sh go test -run='^$' -bench='^BenchmarkBootstrapCache$' -count=5 -benchtime=12x ./internal/fleet
```

## Verify C objects in Zig builds

The normal fleet check also runs the [C object fixture](../../scripts/fleetcheck/cobjects.go). To run only that fixture against simulated workers, build Gust and run the following commands.

```sh
make build
scripts/headless.sh go run ./scripts/fleetcheck --c-objects
```

The generated project builds stripped AArch64 Linux musl objects at four-way concurrency. It mixes Zig and C, includes a bundled header and a project header, and uses a numeric macro. Every object must match plain Zig byte for byte. Each selected worker must serve at least one initial action. A clean client rebuild must hit every action, then editing the header must invalidate only its consumer. A direct x86-64 musl compile checks a second client gets a worker hit with no source upload. A library search directory stays local. After removing a required header the worker's failure must lead to one retry on the client and Zig's own diagnostic. No foreign output runs.

The [program test](../../scripts/fleetcheck/clink_test.go) links a whole program from C, assembly, Zig and a static library on a simulated worker. It compares the bytes with plain Zig after each edited, added and removed header, and searches the worker's files for the project directory.

```sh
for z in zig zig16; do
    scripts/headless.sh env GUST_TEST_ZIG="$z" go test ./scripts/fleetcheck -run '^TestPortableCLink$' -count=1 -v || exit 1
done
```

For live placement use the [enrolled sessions](#check-enrolled-sortie-workers) above. To compare with the previous client-only route, install Gust 0.10.0 into an isolated directory and pass its path with `--baseline`.

```sh
baseline=$(mktemp -d)
BINDIR="$baseline" scripts/headless.sh scripts/release-install.sh v0.10.0
scripts/headless.sh go run ./scripts/fleetcheck --live --c-objects --baseline "$baseline/gust"
```

Set `GUST_ZIG=zig16` for Zig 0.16.0. Each graph phase reports elapsed time, client CPU, largest process RSS and block I/O for plain Zig and Gust. Gust also reports worker assignments, worker hits and transfer bytes. Simulated workers contribute to client accounting. Existing live worker caches can answer even the first request.

## Check other providers

Run offline suite via a [custom provider](providers.md) or real throwaway Docker containers:

```sh
scripts/headless.sh go run ./scripts/fleetcheck --custom-provider
make containercheck
```

## Check worker cache care

On Linux x86-64, verify an actual Gust executable in disposable worker homes behind a simulated gateway. The [test](../../internal/app/cache_worker_test.go) previews cleanup, prunes, compares accounting and checks that neither the client nor the second worker lost data.

```sh
scripts/headless.sh go test ./internal/app -run '^TestWorkerCacheCLI$' -count=1
```

For an enrolled live worker, replace `gust-1` with its name. Run this sequence while builds are idle. Expect the same action, blob and byte counts before and after the preview. Recent blobs have a grace period.

```sh
(
    set -eu
    before=$(bin/gust cache stats --worker gust-1 --json)
    bin/gust cache prune --worker gust-1 --max-size 0 --dry-run --json
    after=$(bin/gust cache stats --worker gust-1 --json)
    test "$before" = "$after"
)
```

## Read the result

Expect **PASS** and exit 0. Uses four independent targets, deleting `.zig-cache` and `zig-out` before each graph build while retaining Gust caches unless noted:

| Phase | Required result |
| --- | --- |
| Initial | 4 remote actions covering every selected worker; native binaries print their direction |
| Warm | 4 client hits; offline check confirms 0 opened sessions |
| Edit | Edit `east.txt` → 3 client hits + 1 remote; only `east` output changes |
| Tests | 4 remote test compiles; all 4 pass locally |
| Cross | 4 remote `aarch64-linux-musl` builds produce valid AArch64 ELFs (inspected, not run) |
| Object & replay | Two fresh clients request same object on worker 1; 2nd is worker hit with 0 source bytes and identical output |
| Connect/reuse/again/reopen | 4 empty-client-cache runs: 1 session opened for first 3; after `workers disconnect`, 4th opens a new session |
| Auto & auto-warm | `GUST_ROUTE=auto` with 1 local slot completes each action once (either side); next build = 4 client hits |
| Race-new & race-hit (offline) | Mid-flight embedded-file edit rejects stale remote/hit reply before install/cache; plain Zig builds current source |
| Original (offline) | Restoring source hits original worker result with no stale client state |
| Outage | Simulated transport failure triggers 1 local retry and working binary |
| Invalid | Source error during outage returns compiler failure naming the source |

`REMOTE` includes `W-HIT` (worker hits); `C-HIT` = client hits; `PASS` = pass-throughs. Live workers may already hold cached results. `SENT`/`RECEIVED` report uncompressed bytes; `WIRE` reports actual accepted stream bytes (excluding handshake/bootstrap).

Wall time is informational only (no speed gate). Default timeout is 15 m (`--timeout` overrides). Investigate failures via [CLI traces](../contracts/cli.md) and [local checks](verification.md).
