---
kind: decision
topic: implementation language
audience: users, contributors
status: accepted
date: 2026-12-30
---

# 0002 · Use Zig for the per-action shim and Go for the build service

## Context

Gust starts once per build, whereas the build runner spawns a compiler process per independent artifact—making the thin forwarding shim the high-frequency startup path. **Zig compiles the user project in every configuration.**

## Decision

Ship a small, safety-checked Zig shim embedded at release time (staged from verified bytes in a private cache) alongside one Go binary owning launcher, coordinator, input discovery, hashing, cache, compression, Sortie transport, and worker. Keep the Go fallback on the same socket protocol for source builds without Zig. Single-binary install with no extra service, third-party library, or runtime.

## Evidence and trade-offs

- [Shim benchmarks](../reports/shim.md): repeatable savings on many warm actions at normal parallelism, reversing under heavy oversubscription.
- [Engine comparison](../reports/engines.md): CPU-specific Zig won several speed tests, but portable Zig lagged significantly on large cached files; shipping CPU variants or runtime dispatch adds maintenance cost.
- [Toolchain](../reports/toolchain.md) and [codec](../reports/codecs.md) benchmarks favor Go for full rehashes and large gzip streams (hit verification repeats per cache hit).
- Mixed builds require two toolchains for releases and cross-language protocol tests; Go-only builds remain simpler and CLI-compatible.

## Revisit criteria

Revisit a role when a replacement matches failure handling, shows repeatable gains on representative projects at normal parallelism on portable release targets, and passes live transport and full build-graph checks. Keep local hits independent of Sortie.
