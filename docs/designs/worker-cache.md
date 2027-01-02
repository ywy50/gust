---
kind: design
topic: worker cache inspection and pruning
audience: operators, contributors
status: implemented
---

# Inspect or prune one enrolled worker

## Goal

Let operators budget storage on a named worker, preview the effect and reclaim space without changing the build path.

## Current behavior

[`gust cache`](../contracts/cli.md#cache-maintenance) manages the client store. With `--worker NAME`, `stats` and `prune` inspect or prune one enrolled worker. Workers have their own action records and blobs.

## Design

1. Add `--worker NAME` to `cache stats` and `cache prune`. Resolve exactly one name in saved enrollment. Preserve its provider and gateway. Reject transient command-line route overrides and never silently switch to client storage.
2. Open one bounded connection using the existing verified bootstrap and a dedicated cache handshake. No compiler, project data, remote path or local cache files are needed. Only send the operation and optional per-worker byte budget after the handshake. A lost reply never triggers a repeat eviction.
3. The worker validates the request, rejects linked data roots and confines removal to managed entries. Retain the newest action records by modification time, counting shared outputs once. Keep the existing one-hour grace period for recent blobs and interrupted writes. A scan can race a build, so totals are approximate and the target can be exceeded.
4. Compute usage during the prune scan. Return counts, bytes, worker identity and removed or removable bytes. Preview shows original usage. Actual pruning shows remaining usage. Toolchains, bootstrap files, locks, scratch files and compiler caches are outside the budget.

## Settings

No new environment settings. `--max-size` uses the local byte parser. A zero target requires explicit selection and still honors the grace period. Without `--worker`, commands keep their local meaning.

## Failure handling

Reject unknown names, invalid sizes and unsupported operations before connection. Report provider, protocol and filesystem failures with nonzero status. After interruption, inspect usage before deciding whether to prune again. A remote error can follow a partial prune.

## Implementation steps

1. Share local eviction decisions and return usage from the same pass.
2. Add the worker conversation, enrolled endpoint selection and command options.
3. Check real binaries in isolated worker homes and verify read-only access on a live worker.

## Checks

Prove previews leave data untouched, pruning preserves shared outputs, linked and unrelated files are safe, and client and other worker caches do not change. Check schema, text and JSON, invalid requests, failed connections and isolation from build settings.

## Measurement

Compare single-pass reporting with pruning followed by a second directory scan, measuring latency and allocations on the same seeded store. Report space reclaimed as a separate measure.

## Out of scope

Automatic or recurring limits, remote clear or repair, multi-worker deletion and VM management.
