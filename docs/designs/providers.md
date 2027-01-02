---
kind: design
topic: providers for any kind of machine
audience: contributors, operators
status: in progress
---

# Build on anything that can run a command

## Goal

Distribute builds to any reachable Linux host (Sortie, SSH, Kubernetes, containers, cloud VMs), with Sortie as default provider.

## Current behavior

[provider.go](../../internal/fleet/provider.go) builds commands for Sortie, SSH, or [custom commands](../cookbook/providers.md); [streams](../../internal/relay/stream.go), [scheduler](../../internal/fleet/schedule.go), worker, and cache consume only stdio. Currently one provider per build.

## Design

### What a provider is

A command template with `{name}` and `{script}` placeholders replaced directly inside single argv slots (no client shell; forwarded to gateway relays):

| Provider | Command |
| --- | --- |
| `sortie` (default) | `sortie exec {name} -- {script}` |
| `ssh` | `ssh -T -o BatchMode=yes {name} sh -c {script}` (remote-shell quoted) |
| Custom | e.g., `kubectl exec -i {name} -- sh -c {script}` or `docker exec -i {name} sh -c {script}` |

No plugins or extra daemons (same pattern as [distcc](../research/reaching-machines.md)).

### Groups

Extend [large-fleet gateway groups](large-fleets.md#several-gateways) with a per-group `provider` so one build mixes Sortie, SSH, and Kubernetes (legacy single-list `workers.json` stays valid as one Sortie group):

```json
{
  "groups": [
    {"workers": ["gust-1", "gust-2"], "via": "buildhost"},
    {"provider": "ssh", "workers": ["office-1", "office-2"]},
    {"provider": "kubectl exec -i {name} -- sh -c {script}", "workers": ["builder-0"]}
  ]
}
```

### Trust

Providers come strictly from user config (never projects). Gust accepts [every valid Sortie session name](../contracts/configuration.md#worker-names) the user lists; other providers accept safe single-arg names. No name can start with `-`. Every worker still verifies its compiler before receiving source.

### Bazel and Buck2

Run `gust bazel` and `gust buck2` as direct handoffs to the [native clients](../research/reaching-machines.md#bazel-and-buck2-as-clients). Resolve the installed command using Gust's recursion checks. Remove enclosing Gust compiler shims and replace the launcher process, preserving the caller's flags, environment choices, streams, signals and exit status. Use a single `pass` event naming the tool and explaining the missing Gust execution service. Exclude arguments, credentials, paths and endpoints from that event.

Keep the client's configuration, daemon, sandbox, action cache and execution platform authoritative. Never select an endpoint or alter the client's own cache or executor flags, including under Gust's `--local` and `--no-cache`. Do not contact Gust workers, open a listener or rerun an unsuccessful native invocation. A service for these clients requires authenticated execution, content storage, operation handling and isolated action validation. It remains separate from the planned Gust client for existing services.

Compare native and prefixed offline C object builds for cold, unchanged, edited-header and compiler-error cases. Require byte parity, independent native cache evidence, status parity and a delegation trace. Verify flags, environment, terminal status and redaction with independent executable fixtures.

### Later

- **Remote Execution API** ([reaching-machines.md](../research/reaching-machines.md#the-remote-execution-api)): separate provider type (single endpoint with many slots) if a lightweight non-gRPC client proves practical.
- **Discovery/lifecycle commands:** optional explicit user commands to list/start/stop machines (never triggered by builds).

## Settings

`GUST_PROVIDER` / `provider` (`sortie`, `ssh`, or custom command, persisted by `gust workers set`); planned `groups` in `workers.json`.

## Failure handling

Missing provider binary → named in `gust doctor`, group skipped; command error → last output lines reported; non-Linux-x86-64 worker → bootstrap fails before sending source; missing placeholder → config rejected.

## Implementation steps

1. ~~Extract Sortie behind provider; pass resolved argv to relay.~~ Done.
2. ~~Add `ssh` (remote-quoted) and custom command providers.~~ Done.
3. ~~Surface provider in `gust workers`/`doctor` + cookbook.~~ Done.
4. Support `groups` in `workers.json` for mixed-provider builds.
5. Test Kubernetes.
6. Prototype small REAPI client and record decision.

## Checks

Full offline fleetcheck via custom command; multi-group 3-provider build verified by trace; names/scripts with spaces, quotes, `$`, and leading `-` handled or rejected; project worker files ignored; 0.6.0 configs remain valid.

## Measurement

Compare session-open latency across SSH, local container, and Sortie (steady-state streams are identical).

## Out of scope

Shared-library plugins; providers lacking stdio.

## Open questions

- Which container/Kubernetes setups can run automatically in CI (local container first)?
