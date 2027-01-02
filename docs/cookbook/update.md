---
kind: cookbook
topic: updating Gust
audience: users, maintainers
---

# Update Gust in place

`gust update` and its alias `gust upgrade` replace the invoked binary, preserving permissions, running processes, worker settings, and caches. Both accept the same options.

## Check for an update

Reads public GitHub release metadata via `curl` (no login needed; falls back to signed-in `gh` CLI; beware anonymous hourly rate limits on shared networks). `--check` skips downloads and leaves the binary untouched:

```sh
gust update --check
```

## Install a release

Updates to the latest stable release (keeps newer local versions; [development builds](#replace-a-development-build), including builds with uncommitted changes, require `--version`; explicit tags also allow downgrades; older releases without `gust update` can upgrade via [release-install.sh](../../RELEASES.md#install-a-verified-binary)):

```sh
gust update
gust version
gust update --version v0.5.0
```

## Replace a development build

A plain `gust update` never replaces a Gust you built yourself. It changes nothing, exits with code 2 and prints the command that installs the latest release:

```text
gust: Not updated: this is a development build (3872b4cd9b7b). To replace it with v0.10.3, run:
      gust update --version v0.10.3
```

With `--json`, the error's `hint` contains only that command. `gust update --check` also names the development build and prints the command, but exits with code 0 because the check succeeded.

## Use a local package

Requires a trusted directory containing the native binary and `checksums.txt` as regular files (offline only—never falls back to network; `--check` verifies the full local binary):

```sh
gust update --check --from dist --version v0.5.0
gust update --from dist --version v0.5.0
```

## Read the result in a script

```sh
gust update --check --json
```

| Field | Meaning |
| --- | --- |
| `current`, `revision` | Running binary version and revision |
| `target`, `asset` | Resolved release tag and native filename |
| `source` | `github` or `local` |
| `status` | `available`, `current`, `ahead`, `development`, or `updated` |
| `changed` | `true` only after replacement |

Exit 0 = completed (including no-op). Failures emit an [error object](../contracts/cli.md#for-scripts-and-agents) on stderr (exit 2 for bad args or dev build missing `--version`; exit 1 otherwise).

## Verification and recovery

```mermaid
flowchart TD
    accTitle: How Gust verifies and installs an update
    Start([gust update or gust upgrade]) --> Source{Release source}
    Source -->|GitHub| Web[Resolve tag and native asset]
    Source -->|Local package| Disk[Read tagged binary and checksum manifest]
    Web --> Verify[Verify digest, platform, and build record]
    Disk --> Verify
    Verify -->|Validation fails| Keep([Keep installed binary])
    Verify -->|Validation passes| Stage[Lock installed file and stage sibling copy]
    Stage -->|Staging or identity check fails| Keep
    Stage -->|Ready| Replace([Atomically replace binary])

    classDef control fill:#e0f2fe,stroke:#0369a1,color:#0c4a6e,stroke-width:2px;
    classDef verified fill:#ccfbf1,stroke:#0f766e,color:#134e4a,stroke-width:2px;
    classDef keep fill:#ffedd5,stroke:#b45309,color:#78350f,stroke-width:2px;
    class Start,Source,Web,Disk control;
    class Verify,Stage,Replace verified;
    class Keep keep;
```

On 2027-01-01, a disposable Linux x86-64 copy returned identical JSON from `update --check` and `upgrade --check` and retained its original hash. `upgrade --version v0.10.1` installed the published GitHub release. The installed binary reported version 0.10.1, and its next `update --check` returned `current`.

[internal/upgrade/command.go](../../internal/upgrade/command.go) selects the OS/arch asset, requires a unique SHA-256 entry, and inspects the embedded Go build record (name, version, platform, release flags) without executing the candidate. Online mode downloads by numeric asset ID, verifies sizes and SHA-256 against GitHub metadata, and matches the binary's Git revision to the tag commit. Checksums detect corruption but share the publisher's trust boundary (no independent signature).

Replacement resolves symlinks to the target binary (leaving symlinks intact), locks the old file, stages and verifies a sibling copy, rechecks file identities, and atomically renames. Failures before rename preserve the existing binary; if locked, wait and check `gust version`. Package-manager installs should update via that manager.
