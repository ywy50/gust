---
kind: architecture
topic: trust and privacy
audience: users, operators, contributors
---

# What Gust trusts and what leaves your machine

Gust protects against accidents, corruption, and stale results. **It does not protect against a malicious worker**, since worker-returned object code and executables run locally. Enroll only machines you trust to run code on your host.

## What leaves the machine

```mermaid
flowchart LR
    accTitle: Data boundary for a remote Zig compilation
    subgraph Local[Your machine]
        Gust[Gust coordinator]
        Zig[Zig runner]
        Gust -->|Verified artifacts| Zig
    end
    subgraph Remote[Trusted enrolled worker]
        Worker[Compiler process]
    end
    Gust -->|Arguments and required inputs| Worker
    Worker -->|Artifacts and compiler reply| Gust

    classDef control fill:#e0f2fe,stroke:#0369a1,color:#0c4a6e,stroke-width:2px;
    classDef worker fill:#ffedd5,stroke:#b45309,color:#78350f,stroke-width:2px;
    class Gust,Zig control;
    class Worker worker;
```

| Route | Sent | Destination |
| --- | --- | --- |
| Local build / client hit | Nothing | — |
| [Worker cache maintenance](../contracts/cli.md#worker-cache) | Verified Gust executable if missing, operation and optional byte budget | One explicitly selected worker via its saved route |
| Zig on workers | Compiler args + required source and `@embedFile` files | Enrolled worker |
| First use of a worker | Gust binary, Zig version, toolchain fingerprint | Enrolled worker |
| First use of a gateway | Gust binary (runs as [relay](../decisions/0005-relay.md); opens no port, stores no project files, exits with connection) | SSH host (`--via`) |
| C/C++ on workers | Sources, every read/probed header, GCC + libraries, args, fixed compiler env vars | Selected sessions |
| C/C++ via `distcc` | Preprocessed source, paths, args (per `distcc`) | Configured `distcc` hosts or selected sessions |
| [Rebrew actions](../cookbook/traditional.md#rebrew) | Declared compiler inputs, sandbox environment, compiler arguments, image digest and guest paths, which can include the absolute project path | Trusted worker with a compatible Rebrew executor |
| Fil-C on workers | Selected sources and headers, driver arguments, original paths, compiler, host libraries and six named [ABI runtime files](../../internal/cppcompile/filc.go). The distribution's runtime can embed its installation path | Selected sessions |
| Rust on workers | `rustc` + runtime, declared sources/libraries, args, paths, Cargo-provided compile-time values | Enrolled worker |
| Rust via `sccache` | Per `sccache` settings | `sccache` storage |
| [Hare](../designs/hare.md) on workers | `harec`, QBE, their runtime, module sources and imported typedefs or generated SSA, relative names, namespace and validated epoch | Enrolled worker |
| `gust update` | Anonymous release download (uses `gh` login only on failure) | GitHub |

No telemetry; builds never check for updates. Fresh workers may download a pinned Zig archive from `ziglang.org` and verify its SHA-256.

Gust sends only declared files and supported compile-time values; workers may request files only by job-declared hashes.

In direct Rust builds, compile-time env vars inherited unchanged from Gust's startup keep the job local; Cargo-added or build-script-emitted values may be sent. Proc-macro consumers also send package files, workspace manifest, and compatible macro libraries. Of [large package files](../cookbook/traditional.md#procedural-macro-inputs) the worker gets the name and the size, and the contents only if a macro opens one.

`@embedFile` targets are inputs and travel to workers—use `--local` if they contain secrets.

## Checks on every result

- Worker must match compiler version and toolchain fingerprint before receiving sources.
- Inputs and outputs are checked against size-bounded SHA-256 manifests.
- Client rechecks inputs before accepting replies; mid-build edits discard the result.
- Cache reads verify integrity; corrupt entries become misses.
- Outputs are copied (never writable links into the cache).

These verify integrity and toolchain identity, not honest worker execution.

## Local boundaries

Shim-to-coordinator and keeper sockets live in user-private directories; Gust opens no network ports. Worker traffic runs over `sortie exec` stdio (through SSH if `--via` is set). Worker selection comes solely from user config, env, or CLI, never from projects, and Gust never starts, stops, or releases Sortie machines.

The worker file must be a regular file owned by the caller and not writable by group or others. Cache directories must be owned by the caller. Gust removes group and other access from those cache directories.
