---
kind: research
topic: command line standards for people and agents
audience: contributors
date: 2026-12-31
---

# What Gust should adopt from CLI standards

## Sources

Read 2026-12-31: [cli-anything](https://github.com/maci0/cli-anything) (`6b8dcbd`, PRD-03/CLI reference/Gauntlet summary; code unread; derived largely from [Gauntlet](https://github.com/maci0/gauntlet)), [CLI Spec 0.3 candidate](https://clispec.dev/) (asks tools not to ship `"clispec": "0.3"` yet; 0.2 frozen page unreachable), and selected [clig.dev](https://clig.dev/) sections.

## Command split

- **Build commands** (`gust zig build`, `gust make`): *opaque* output—the wrapped tool owns output and exit status.
- **Gust commands** (`workers`, `cache`, `doctor`, `update`, `version`): Gust owns output and exit status; standards below apply here.

## Adopt

| Idea | Reason |
| --- | --- |
| Offline `gust schema` JSON of commands, options, effects, outputs, errors | Agents inspect the exact installed version without prose |
| Single-line JSON error object last on stderr (`kind`, `hint`, `retryable`, `exit_code`), even on bad args (`--json` scanned early) | Eliminates brittle stderr scraping |
| Unified command/error table driving code, help, completion, schema, and bidirectional tests ([docs_test.go](../docs_test.go)) | Prevents drift |
| Effect annotations (`read_only`/`idempotent`/`non_idempotent`) + `--dry-run` on destructive cache commands | Safe agent execution |
| "Did you mean" typo suggestions without auto-running | Faster recovery |
| `version --json` with build kind + reproducible-build checks & release component list | Distinguishes release vs dev builds |
| Word limit on agent skill | Protects agent context budgets |

## Do not adopt

| Idea | Reason |
| --- | --- |
| Auto-JSON on non-TTY pipes | Spec allows keeping text; Gust keeps text and declares it in schema |
| YAML / TOON output | JSON suffices; avoids maintenance cost |
| Login/profiles, pagination, prompts | No accounts; short lists; cache is rebuildable (`--dry-run` suffices) |
| Built-in MCP server | CLI already works for agents; revisit if demanded |
| Per-error exit codes | Build tools need full exit-code range; `kind` carries detail |

## Not verified

- CLI Spec 0.2 text.
- The separate runtime scorer `clispec score`. It was not installed or run.
- Parts of CLI Spec 0.3 that a program cannot judge from outside: whether each command's `effects` value is truthful, and whether every failure path uses the declared error kind.

## CLI Spec 0.3 check

Checked 2027-01-03 with the spec's [document checker](https://github.com/rvben/clispec) at `1856182`. It accepts only documents that claim version 0.3, so the input was `gust schema` from `3872b4c` plus `"clispec": "0.3"`. It rejected the document. Every error belongs to one of the four schema rows marked *checker* below.

[clispec.go](../../scripts/walkthrough/clispec.go) repeats the document rules offline on the installed program and observes its behavior. It runs inside [`make walkthrough`](../cookbook/verification.md#follow-the-readme-as-a-new-user) and fails when a difference appears or disappears.

Behavior it checks:

- `gust schema` works in an empty environment without a home or a network.
- Each command with `--json` refuses an unknown option with the declared status, an empty stdout and one JSON error as the last stderr line, without a terminal.
- Each read-only command with `--json` prints plain text without color codes when piped, and JSON with exactly the described fields.

Known differences:

| Difference | Found by | Why it remains |
| --- | --- | --- |
| no clispec version field | Gust's check | The candidate asks tools not to claim it yet |
| no media_type on opaque commands | *checker* | The wrapped build tool decides what it prints |
| no cardinality on data commands | *checker* | Each result is one object. Add the field together with the version field |
| items of an array are a list, not an object | *checker* | Changing the shape breaks readers of `schema_version` 1 |
| no output description for schema | *checker* | The document describes itself through `schema_version` |
| --json is a switch, not a format with the default auto | Gust's check | Gust keeps text when piped and declares that in `output` |
| exit status 1 means both an error and a reported problem | Gust's check | An error object on stderr tells them apart with `--json`. Separate codes would change existing scripts |
| non_idempotent data commands name no idempotency key | Gust's check | Applies to `gust uninstall`. A repeated removal fails safely because the program is gone |

## Offline status at 0a1055b

Checked on 2027-01-01 against Gust's [operator contract](../contracts/cli.md#worker-status) and Linux amd64 fixtures.

- [Worker listing](../../internal/app/workers.go) matched the name and gateway alone. After parking a stand-in Sortie worker and selecting `/bin/false {name} {script}` under the same name, `workers list --json` still reported `open`. [Direct sessions](../../internal/fleet/keep.go) already key leases by command. A [gateway](../../internal/fleet/gateway.go) leases the outer SSH connection, while the [relay](../../internal/relay/server.go) keys individual workers by their provider arguments and returns only names when detaching.
- With `GUST_CACHE_DIR` pointing to an absent directory, [local cache maintenance](../../internal/app/cache.go) returned only path and usage for stats, verification and both cleanup previews. The early return skipped the [command-specific fields](../contracts/cli.md#cache-maintenance). The directory stayed absent.
