---
kind: decision
topic: one connection through a relay on the gateway
audience: users, operators, contributors
status: accepted
date: 2026-12-31
---

# 0005 · Run a relay on the gateway

## Context

Per-stream SSH logins cannot scale to large fleets (a gateway refused 19/64 concurrent logins in testing), and OpenSSH `ControlMaster` still spawns one client process per stream with a default cap of 10 sessions.

## Decision

With a gateway (`--via`), open one SSH connection and run Gust as a relay that executes the configured provider command per worker (`sortie exec` by default) and multiplexes all worker streams over that connection.

## Consequences

Approved by the owner: the gateway already sees all worker traffic. Gust uploads and verifies the same binary under `~/.cache/gust`, opens no port, runs as the login user, and exits with the connection. If the relay fails to start, Gust falls back to per-worker SSH.

See [large-fleets.md](../designs/large-fleets.md) for protocol and failure handling.

## Revisit when

Revisit if Sortie adds its own multiplexed connection.
