---
kind: report
topic: sequential network round trips per worker job
audience: contributors
date: 2027-01-03
---

# A small worker job waits for one round trip instead of three

On a simulated slow link, a later job with small files needs **1 round trip, down from 3**. These are exact counts from a test, not build times. They do not show how much faster a build becomes.

## Counts

One round trip is a message to the worker and the answer to it. The counts were the same for a direct connection and through a gateway.

- **Protocol 9:** `main` at `3872b4c`. The worker asks for source files and the client asks for outputs.
- **Protocol 10:** this change. Small files travel without being asked for.

| Job | Protocol 9 | Protocol 10 |
| --- | ---: | ---: |
| First job on a new stream | 4 | 2 |
| Later job with new source and new output | 3 | 1 |
| New job whose sources the worker has | 2 | 1 |
| Result already in the worker cache | 2 | 1 |
| Three new outputs, 200 KiB together | 3 | 1 |
| One edited file in a project of 41 files, about 400 KiB together | 3 | 1 |
| About 400 KiB of new sources, above the 128 KiB limit | 3 | 2 |
| New 5 MiB output that does not compress | 11 | 7 |
| Small change in that 5 MiB output | 3 | 1 |

Through a gateway, opening the worker's session costs one more round trip, once per session, under both protocols.

## What each round trip waits for

| Client sends | Worker answers | Protocol 9 | Protocol 10 |
| --- | --- | --- | --- |
| Compiler identity, with the stream open | Toolchain verified | First job on a stream | First job on a stream |
| Action with input hashes | List of missing inputs | When an input is missing | Only for inputs that were not sent along |
| Missing inputs | Compiler reply and output hashes | When an input is missing | Only for inputs that were not sent along |
| List of wanted outputs | Output bytes | When the client lacks an output | Only for outputs above the limit |

When no input is missing, the worker answers the action with the compiler reply. Several outputs never cost extra round trips, because one request names them all.

The 5 MiB output also waits for [stream credit](../designs/hot-path.md#round-trips-per-job): eight times under protocol 9 and five times with earlier acknowledgments.

## Live check

**Exploratory.** No prediction was written down before these runs, and they say nothing about whole builds or automatic routing. One Sortie worker, about 235 ms away over a direct connection, compiled six objects one after another with Zig 0.17.1 and `GUST_ROUTE=remote`. Each object has one function with fresh constants. The two versions took turns. Protocol 9 is `3872b4c` and protocol 10 is `75cedd0`. The table leaves out the first job of each build, which also opens the connection.

| Objects and protocol | Jobs | Median time per job | Range |
| --- | ---: | ---: | ---: |
| `-Doptimize=small`, stripped, protocol 9 | 25 | 815 ms | 770–854 ms |
| `-Doptimize=small`, stripped, protocol 10 | 25 | 305 ms | 293–314 ms |
| Debug, 10 MB each, protocol 9 | 10 | 2,449 ms | 1,099–4,023 ms |
| Debug, 10 MB each, protocol 10 | 10 | 1,984 ms | 572–5,588 ms |

With protocol 10 the small compile took 62 ms at the median, so 243 ms remain, about one round trip. Waiting for a compile slot and preparing files took under 1 ms. Under protocol 9 the remainder is about 750 ms, or three round trips, if the compile took as long. Protocol 9 does not report it.

Debug objects arrive as differences of 3 to 570 KB. Download speed dominates them and varied too much here to compare the versions.

Every job ran on the worker without a cache hit or a retry. All 60 small objects matched plain Zig byte for byte. The debug objects differed from plain Zig under both protocols.

An earlier run used a development version that limited outputs to 4 MiB before encoding. Debug objects never qualified. The limit now counts encoded bytes. That run was stopped after this finding.

## Setup

[TestWorkerRoundTrips](../../internal/fleet/roundtrips_test.go) connects the real client pool, relay and worker in one process. Every write arrives a fixed time later: 117 ms each way directly, or 100 ms to the gateway and 17 ms on to the worker. The test runs on Go's [simulated clock](https://pkg.go.dev/testing/synctest), which stands still while a process or file is busy. The elapsed time divided by the round trip is therefore the exact number of waits. A small script stands in for the Zig compiler.

## Limits

- Real links also have limited bandwidth, packet loss and other traffic. None of them is simulated.
- Process start, hashing and disk access take no simulated time.
- SSH login and starting `sortie exec` are outside the test.
- Files sent ahead can be wasted. The [design](../designs/hot-path.md#round-trips-per-job) lists the cases and limits.

## Reproduce

```sh
scripts/headless.sh go test ./internal/fleet -run '^TestWorkerRoundTrips$' -count=1 -v
```
