---
kind: reference
topic: vocabulary
audience: users, contributors, agents
---

# Glossary

| Term | Meaning |
| --- | --- |
| **Action** | Single compiler invocation keyed by the hash of everything affecting its output |
| **Action key** | Action hash (traces display the first 12 hex characters) |
| **ADR** | Architecture decision record (`docs/decisions/`) |
| **Blob** | Stored file addressed by SHA-256 |
| **Client** | Machine running `gust` |
| **Client hit** | Result restored from local cache without network traffic |
| **Coordinator** | Per-build Go process owning caching and scheduling |
| **Enrollment** | User's explicit list of trusted workers Gust may use |
| **Fingerprint** | Hash of the Zig binary and its eligible library files |
| **Gateway** | SSH host that runs the provider command for the client (`--via`) |
| **Keeper** | Local helper holding idle worker sessions between builds |
| **Maker** | Zig's build-graph runner executable |
| **Pass-through** | Action returned to the original compiler because Gust could not verify it safely |
| **PRD** | Product requirements document |
| **Retry** | Local compilation after worker failure |
| **Session** | Open worker connection. With Sortie, also the machine behind it, which has a [session name](contracts/configuration.md#worker-names) |
| **Shim** | Compiler entry point that forwards eligible calls to the coordinator. The default is the embedded Zig binary; Gust uses the Go fallback when that payload is absent or `GUST_ZIG_SHIM=go` |
| **Worker** | Remote Gust process compiling actions on a session |
| **Worker hit** | Result already cached on the worker (client still fetches outputs) |
