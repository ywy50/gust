---
kind: decision
topic: keeping worker sessions open
audience: users, contributors
status: accepted
date: 2026-12-31
---

# 0003 · Keep Sortie sessions open between builds

## Context

Opening a verified worker session takes multiple seconds. The next build pays that cost again unless the session stays open.

## Decision

Keep verified worker sessions open for 10 idle minutes via a private local helper that passes descriptors to the next build, avoiding multi-second session-open latency.

## Consequences

Trade-off: one small background helper plus an idle SSH process per worker, both self-terminating (`GUST_KEEPALIVE=off` disables; `gust workers disconnect` closes immediately).

See [sessions.md](../designs/sessions.md) (failure handling/alternatives) and [reports/sessions.md](../reports/sessions.md) (measurements).

## Revisit when

Revisit if Sortie adds fast reattach or idle sessions hinder provider VM suspension.
