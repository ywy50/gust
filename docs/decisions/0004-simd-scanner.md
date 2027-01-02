---
kind: decision
topic: SIMD source scanning
audience: contributors, release engineers
status: accepted
date: 2026-12-31
---

# 0004 · Use Go's SIMD package for the source scanner

## Context

The original byte-at-a-time Zig source scanner ran ~21× slower than hashing on Zig's stdlib, dominating input checks. Go 1.27 adds two vector packages behind `GOEXPERIMENT=simd` with [unstable APIs](../research/go-1.27.md).

## Decision

1. Skip plain text to the next `/`, `\`, `"`, `'`, or `@` (only bytes starting comments, literals, or builtins).
2. On x86-64, scan 32 bytes at a time via `simd/archsimd` gated on runtime AVX2 detection, preserving baseline x86-64 compatibility.
3. Fall back to a lookup table on older x86-64, non-x86-64, and non-`simd` builds.
4. Build x86-64 releases with `GOEXPERIMENT=simd` (the only permitted experiment, and only with the pinned Go version).

## Consequences

- Scanning is negligible relative to hashing ([scanner.md](../reports/scanner.md)).
- Go upgrades can break the vector file visibly; dropping the experiment restores table fallback with identical behavior.
- Because `GOEXPERIMENT=simd` affects the whole binary/stdlib, tests run both with and without it.
- ARM64 stays on the lookup table until Go's portable `simd` package supports match-index extraction.

## Safety

The original scanner stays in tests as reference; the optimized scanner must match outputs and errors across boundary positions, 50,000 generated inputs, fuzzing, and the entire Zig stdlib.

## Revisit when

Revisit ARM64 scanning when Go's portable `simd` package supports match-index extraction.
