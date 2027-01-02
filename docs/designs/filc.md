---
kind: design
topic: Fil-C compilation and cache isolation
audience: contributors
status: implemented
---

# Compile Fil-C objects with the selected driver

## Goal

Cache and distribute compile-only actions from the [Fil-C 0.687 musl distribution](../research/filc.md) on Linux x86-64. Preserve local linking, runtime selection and program execution.

## Current behavior

[`gust filcc`](../cookbook/traditional.md#fil-c) and `gust fil++` cache compile-only Fil-C actions on Linux x86-64. The package's `clang` and `clang++` use the same Fil-C identity.

## Design

1. Recognize `filcc`, `fil++` and the package's `clang` and `clang++`. Use the existing [C and C++ route](cpp-workers.md) for worker sessions, local fallback, output restoration and compiler traces. Allow local reuse with no workers. Respect explicit launchers, `--local` and `--no-cache`.
2. Check the distribution layout, pinned executable digest, host ELF loader and libraries. Include the package's Fil-C startup object, runtime and libc in a distinct tool identity. Ship only named files by hash. Exclude arbitrary runtime paths and symlink escapes. The Clang target triple alone cannot establish ABI compatibility.
3. Share Clang's driver checks. Hash the original sources, selected project, Clang and Fil-C headers, existence probes, arguments and relevant environment. Reproduce original paths and driver names in the isolated worker. Require the same integrated frontend job. Keep custom targets, configurations and unverified options local.
4. Recheck tool files and inputs before accepting a result. Keep every failure on the original driver. Never retry with stock Clang. Only successful object compilations can populate the cache.

## Settings

Use existing worker and cache settings. No toolchain substitution or new configuration.

## Failure handling

On a damaged manifest, failed worker or unavailable cache, run the selected driver locally and preserve its messages and exit status.

## Implementation steps

1. Validate the compiler, runtime and action identity.
2. Route the driver aliases through the existing coordinator.
3. Verify the real distribution and document results.

## Checks

Use synthetic manifest and routing tests plus an opt-in, checksum-pinned real compiler check. Compare object and dependency bytes, warnings, errors, missing and changed headers, runtime invalidation, cache hits, worker loss and placement on an isolated local worker.

## Measurement

Run the [zlib 1.4](https://zlib.net/) static build with the same compiler and compare objects, library, programs and upstream tests. Measure cold, repeat and edited builds separately. Timing is never a correctness gate.

## Out of scope

The glibc distribution, Peregrine and hosts other than Linux x86-64 require separate evidence. See [live Sortie placement](../reports/filc.md) for the musl distribution.
