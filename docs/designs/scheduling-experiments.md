---
kind: design
topic: comparing compilation and cache scheduling policies
audience: users, contributors
status: planned
---

# How should Gust choose between compiling and fetching?

## Goal

Find the quickest way to finish a correct build under a given workload and cache state. Report the extra processor time and network traffic it costs. A high cache-hit rate or a busy worker can accompany a slower build.

This is a **prospective experiment**, written on 2027-01-02 after the 309-program pilot and during trial 8. It makes no claim to have predicted those results. It does not change the [sustained compilation study](sustained-compilation.md) or qualify any existing run for its 100 pairs.

## Current behavior

The [current scheduler](scheduling.md#discover-verified-zig-results) accepts a verified client hit first. A free client can start compiling before opening an SSH gateway. Otherwise Gust may find a remote result, submit new work or race an outstanding worker. The [earlier measurements](../research/zig-and-scheduling.md#distinguishing-a-scheduling-change-from-cache-reuse) changed several things together. They can suggest explanations to test.

## Design

Change **one decision** at a time. Keep version, compiler arguments, input graph, machine assignment, client capacity, worker slots, transport, cache validation and fallback identical within a comparison. A control build with workers off estimates the local cost for the same code.

| Hypothesis | Comparison within a matched input | Evidence against the prediction |
| --- | --- | --- |
| Automatic distribution shortens the first build of new code. | Current automatic policy versus workers off, both without prior results for the numbered programs. | An equal or longer typical automatic build. Count where each result came from even if every result was local. |
| Looking up verified worker copies shortens a rebuild when the client store is empty. | Same automatic scheduler with directory reads enabled versus disabled. Preserve normal on-submission worker cache hits in both. | A higher hit rate with equal or longer typical rebuilds. Fewer hits also contradict the proposed reuse mechanism. |
| Opening a gateway to look for copies while a local slot is free pays for itself. | Current free-slot-first rule versus looking up a copy first. Compare an unopened gateway and an already connected one separately. | Extra setup or lookup time outweighs avoided compilation. Separately report the no-copy case. |
| Racing a worker reduces long waits at the end of a build. | Current idle-client race versus no speculative local copy. Keep ordinary local fallback enabled. | No decrease in the 95th percentile of build times, or no observed race to test the mechanism. Report duplicated CPU and transfer bytes even if the tail improves. |

Start with the first two questions. The **primary comparison** for a policy change is directory reads on versus off on an empty-client rebuild. The rest are diagnostic until separately registered for confirmation. Keep worker-first placement as a diagnostic and label it explicitly. It cannot establish how automatic mode behaves.

### Match the initial state

1. Use the [documented JSON parsers](../reports/zig-workloads.md). Vary program count with code per program fixed, then vary code at fixed count. Keep binary optimization identical within each contrast. Run a representative real project separately before making a general recommendation.
2. Let the unchanged automatic scheduler build each new input once. Record the accepted source of every action, observed losing attempts, actual worker cache contents and directory generation. Do not select favorable placements or place extra results on workers.
3. For a controlled comparison, preserve that naturally produced state in private study storage. Restore identical isolated copies for each variant. Check the per-worker key sets, directory and connection state before timing. Keep the shared toolchain state identical and preserve real user caches. If these conditions cannot be verified, report the difference and keep that observation exploratory.
4. Compare three cases separately. New code has no numbered copies anywhere. A new checkout has no client results and keeps the original worker copies. A local restore keeps Gust results and removes the project's Zig cache and installed outputs. A new checkout is not a first compilation.
5. Use a new input per pair. Randomize which variant runs first in balanced blocks and commit the order and random seed beforehand. Run one build at a time. Do not change the policy, workload or outcome definition after seeing timings.

## Settings

No user-facing flags change. Use an experimental build for comparisons that the shipped settings cannot isolate. Before collecting results, commit a run manifest with both Git revisions, the verified one-decision diff, compiler and tool versions, project generator and seeds, machine and connection settings, baseline cache inventories, measurement boundaries and analysis code. Keep private machine identities out of published data.

## Failure handling

Preserve every attempt, including timeouts, incorrect outputs, unexpected retries, missing counters and all-local builds. A wrong output disqualifies a policy. A missing observation is unknown. A build that never exercised the changed path cannot confirm the mechanism. Never silently substitute a new pair for a failed one. Continue investigating and collect new evidence with documented amendments.

## Implementation steps

1. Add isolated snapshots and a test-only switch for one policy difference. Verify that identical policies give identical scheduled inputs and valid outputs under a deterministic worker fixture.
2. Record queue time, connection setup, directory read, transfer, compile and restore spans per job. Count all traffic, including interrupted attempts. Keep the end-to-end clock independent of the sum of overlapping spans.
3. Publish the run manifest and analysis tests. Use pilots to estimate variability. Reserve new input seeds for confirmation and freeze the comparison before running it.
4. Publish the paired observations, uncertainties, unfavorable cases and the conditions where the policy changes the outcome.

## Checks

Require byte equality and matching program exits against plain Zig. Verify traces, per-worker execution, cache provenance and bytes from both endpoints. Exercise missing, damaged and stale copies, worker loss, empty directories, a full client and a newly free slot. Check the same inputs and starting state before comparing timings. Test that changing a policy cannot silently alter any other setting.

## Measurement

The observation is **one matched pair of whole builds**. A thousand programs inside one build still give one timing per variant. Use monotonic elapsed time from starting the build command through its exit. Record it before verification. Include scheduling and transfer time. Keep generation, restoration of the starting state and post-build correctness checks outside that interval.

For each pair report candidate seconds minus control seconds, so a negative difference favors the candidate. Report the median paired difference and its 95% interval, median and 95th percentile of each arm, wins, losses, ties and failed runs. Resample whole paired blocks within each workload and state, preserving order within blocks. Publish the resampling seed and replicate count. Do not pool different cache states or machines. If the interval crosses zero, report the direction as unresolved. Shared hosts and repeated cache history limit generalization.

Record full client and worker CPU seconds, peak memory, total bytes, retries, discarded CPU and results by machine. Give hits over all eligible actions, worker hits over worker completions and recoveries over the results originally supplied by workers. A zero denominator is unavailable. Preserve the counts behind every ratio.

Set the smallest useful time difference and resource budget in the manifest before confirmation. Estimate the required number of independent blocks from pilot variability and check sensitivity to order. The existing 100-pair discovery commitment is separate. No fixed count guarantees significance. If one policy is faster but uses more resources, report the trade-off explicitly and keep both available for evaluation. Timing never gates correctness.

## Out of scope

Inferring an optimal policy for unmeasured workloads or a million physical machines from four VMs. A simulated scheduler test measures a different question.

## Open questions

Which workloads represent the actual mix of builds? What additional CPU and network use is acceptable for a given reduction in waiting time? Until those choices are justified, show the fastest correct option at each observed resource cost without claiming a universal winner.
