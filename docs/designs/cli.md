---
kind: design
topic: command line for people and agents
audience: contributors
status: in progress
---

# A command line that explains itself

## Goal

Humans discover commands and fixes quickly; agents discover, invoke, and validate every command without prose; build commands remain completely transparent.

## Current behavior

- Build commands pass args, stdio, and exit codes through unchanged.
- Management commands accept `--json`. With `--json`, a failure prints one JSON object as the last line of stderr ([cli.md](../contracts/cli.md#for-scripts-and-agents)).
- Exit 2 = usage/config error; exit 1 = problem/failure; near-miss typos print a `Did you mean` suggestion.
- [commands_test.go](../../internal/app/commands_test.go) checks the command table against help, completion, schema, and dispatch. See [cli-standards.md](../research/cli-standards.md).

## Design

### One table

[completion.go](../../internal/app/completion.go) is the single source of truth for help, completion, schema, and tests. Each command defines: full name and summary, options (type/default/allowed values), effect (`read_only`/`idempotent`/`non_idempotent`), output kind (`data` vs `opaque` for build commands/completions), JSON output fields, and possible error kinds.

### `gust schema`

Emits the table as JSON offline without creating files or touching network (`gust schema cache` filters to one command/group). Follows CLI Spec structure using Gust's own `schema_version` while 0.3 remains a candidate (will add the official version field once final).

### Errors

With `--json`, failures emit one escaped JSON line as the last line of stderr:

```json
{"error":{"kind":"usage","message":"unknown command \"chekc\"","hint":"Did you mean \"check\"?","retryable":false,"exit_code":2}}
```

| Kind | Exit | Retryable | Meaning |
| --- | --- | --- | --- |
| `usage` | 2 | No | Wrong command, option, or value |
| `config` | 2 | No | Invalid setting or worker file |
| `not_found` | 1 | No | Missing binary, file, or release |
| `network` | 1 | Yes | Unreachable worker or GitHub |
| `verification` | 1 | No | Checksum, version, or toolchain mismatch |
| `busy` | 1 | Yes | Lock held by another process |
| `internal` | 1 | No | Any other failure |

Non-error exit 1 (damaged cache, unhealthy doctor, failed worker) prints normal JSON on stdout with no error line. `--json` is scanned before `--` so usage errors still format as JSON; without `--json`, errors print one line plus hint. **Build commands never use this format** (use `--trace=json`).

### Suggestions, dry-run, version, and skill

- Suggest closest command/option within edit distance ≤2 without executing it.
- `gust cache prune` and `clear` accept `--dry-run` (reports removable bytes without mutating).
- For a [missing local cache](../research/cli-standards.md#offline-status-at-0a1055b), report the same zero counts, verification result or cleanup amount and preview flag as for an empty cache. Do not create the directory. [Worker status](sessions.md#offline-worker-status) uses the current provider and gateway.
- `gust version --json` reports version, revision, platform, Go version, release/dirty flags, embedded Zig shim, and SIMD.
- Keep [SKILL.md](../../skills/gust/SKILL.md) within 700 words ([test-enforced](../docs_test.go)), linking `gust schema`. Notes for single tools live in [tools.md](../../skills/gust/tools.md), which an agent reads only when needed. The event table and worker safety rules stay in the main file, which makes the earlier 400-word goal too tight.

## Settings

No new env vars; adds `--dry-run` (cache prune/clear) and `--json` (`version`).

## Failure handling

| Event | Result |
| --- | --- |
| Broken pipe (e.g., `gust cache \| head -1`) | Exit quietly |
| `--json` after `--` or on a build tool | Passed through unchanged |
| Newlines/control chars in error message | Escaped to keep single-line JSON |
| Unreadable `$HOME` | `schema`, `version`, `help`, `completion` still succeed |

## Implementation steps

1. Extend command table with options, effects, output, and errors.
2. Add `gust schema` with bidirectional tests.
3. Add error kinds and JSON errors per command.
4. Add suggestions, `--dry-run`, and `version --json`.
5. Trim skill and add word-count check. **Done**
6. Run the public CLI Spec checker and [record results](../research/cli-standards.md#cli-spec-03-check). **Done**
7. Add reproducibility check and component list to releases.

## Checks

- `gust schema` succeeds in an empty read-only `$HOME` leaving no files; bidirectional parity with code.
- Trigger every error kind in text and JSON (valid single-line JSON last on stderr); `--json` recognized anywhere before `--`.
- Build commands stay byte- and status-identical across all Gust flag combinations.
- `--dry-run` leaves cache untouched and matches real eviction totals; suggestions fire only for near misses.

## Measurement

Track skill word count, `gust schema` size, and confirm zero measurable build startup overhead.

## Out of scope

MCP server, alternate output formats, interactive prompts, colors, paging ([cli-standards.md](../research/cli-standards.md#do-not-adopt)).

## Open questions

- Will CLI Spec 0.3 finalize before Gust 1.0? Otherwise keep Gust's `schema_version`.
