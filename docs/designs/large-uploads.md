---
kind: design
topic: sending large files to a worker as fast as the connection allows
audience: contributors
status: in progress
---

# Large files reach a worker at line speed

## Goal

One Gust job sends a large input at least as fast as one plain `sortie exec` on the same connection. Use several connections only if measurements show that one cannot fill the line.

## Current behavior

[Issue 199](https://github.com/ywy50/gust/issues/199) reports 64 MiB of random data at about 1 MB/s with Gust 0.10.4. One plain stream was about 1.5 times as fast and four were about 2.5 times as fast.

Files above 1 MiB are [copied, hashed](../../internal/worker/wire.go) and then compressed while they are sent. Every connection carries [relay streams](../../internal/relay/stream.go), also without a gateway. A stream may have 1 MiB on its way that the reader has not acknowledged.

## Measurement

Written before the first run.

### Questions

| Possible cause | Prediction if it is the cause | What contradicts it |
| --- | --- | --- |
| The 1 MiB stream window waits for acknowledgments | Gust with a 16 MiB window takes at most 1.1 times as long as one plain stream | The larger window changes Gust's time by less than 10% |
| Compression of random data | The client compresses more slowly than the line carries, and sending without compression takes at least 10% less time | Compression alone runs at more than ten times the line rate |
| Copying, hashing and small writes | The same transfer over a local pipe is slower than twice the line rate | The local pipe runs at more than ten times the line rate |

The causes can add up. Each one gets its own comparison.

### Fixed conditions

- **Inputs:** 64 MiB of random bytes and 64 MiB of generated text that DEFLATE reduces to about a quarter. Both come from a fixed seed, the round and the treatment, because a worker keeps what it has received.
- **Job:** Zig 0.17.1 compiles one object that embeds the file and uses its first byte. The object is small, so almost all traffic goes to the worker. Each job runs with `GUST_ROUTE=remote` on one named worker.
- **Plain stream:** `sortie exec` with the same bytes into `sha256sum`. The clock starts when the remote shell answers and stops when the digest arrives. The digest must match.
- **Four plain streams:** the same with a quarter of the file each. The clock starts when all four shells have answered and stops at the last digest.
- **Gust clock:** `duration_ms` minus connecting, waiting for a slot, preparing files, compiling and receiving. It includes reading and hashing the source on the client. `send_ms` stops when the last byte enters the window, so a larger window would flatter it.
- **Order:** every round runs each treatment once. Round *n* starts with treatment *n*, and the others follow in rotation.
- **Rounds:** three for finding the cause, then five for the final comparison with a new seed. Report every run, medians and ranges. No run is dropped for its speed.
- **Checks:** exactly one uncached `remote` event on the named worker that received the whole file, with no retry.
- **Load:** other agents use this computer and network. Record the load average with each run. Treatments alternate so that they share it.

### Local stages

The [worker benchmarks](../../internal/worker/upload_test.go) measure copying and hashing, compression, and the whole transfer through a local pipe, for both inputs. They show processor cost without a network.

### Several connections

Decide after one stream is fixed, in the five final rounds. Add connections only if four plain streams are at least 1.5 times as fast as the fixed Gust stream at the median and faster in at least four of five rounds.

## Out of scope

Compile slots, scheduling and the choice between client and worker.
