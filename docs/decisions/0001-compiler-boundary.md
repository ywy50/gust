---
kind: decision
topic: unit of distribution
audience: contributors
status: accepted
date: 2026-12-30
---

# 0001 · Distribute whole compiler invocations

## Context

Zig analyzes a root module and its imports together rather than as independent C-style translation units, so splitting individual Zig files would alter compilation semantics.

## Decision

Instead, intercept the build runner's compiler calls, preserving dependency ordering while parallelizing independent artifacts (a single executable with 1,000 imports stays one job unless the project splits compilation steps). Because Zig invokes compilers by absolute path, a `PATH` wrapper alone misses them; launching the runner with a private shim preserves both the project and the Zig installation ([build.md](../architecture/build.md)).

## Consequences

A single Zig compilation stays one job unless the project splits compilation steps. Independent artifacts can run in parallel. Gust cannot wrap Zig with `PATH` alone. The project and the Zig installation stay unchanged.
