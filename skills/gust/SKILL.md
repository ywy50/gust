---
name: gust
description: Use Gust to speed up Zig, C, C++ and Rust builds with a verified cache and other machines as workers. Covers prefixing build commands, reading traces, enrolling workers, checking where work ran and recovering from failures. Use when a project is built with gust, or when asked to cache or distribute a build.
---

# Build with Gust

Prefix the project's normal build command with `gust`, preserving all arguments:

```sh
gust zig build test
```

Exit status, diagnostics and test output match the original tool; judge builds by exit status. Never modify `build.zig`, Makefiles, or compiler flags to accommodate Gust.

`gust --help` lists the supported tools. Read [tool notes](tools.md) before using anything other than `gust zig build`, and for unexpected `local` or `pass` events.

`gust schema` describes every command, option, result field and error as JSON, `gust schema cache` only one group. With `--json`, failures end stderr with an error object containing a `hint`.

## See what happened

Emit JSON trace events on stderr. Diagnostics share it, so parse only lines starting with `{`:

```sh
gust --trace=json zig build 2> gust-trace.jsonl
```

| `event` | Meaning |
| --- | --- |
| `hit` | Restored from local cache |
| `local` | Compiled locally |
| `remote` | Handled by `worker` (`cached: true` = worker cache hit) |
| `retry` | Worker failed; compiling locally |
| `script` | `build.zig` compiled (or restored if `cached: true`); excluded from totals |
| `unavailable` | `worker` failed to open; build continues without it |
| `pass` | Delegated to original compiler or build tool. Group by `command`, `reason` and the optional Zig graph artifact `name` |
| `cache` | Cache maintenance note in `reason` |
| `summary` | Totals |

`pass` and `retry` are not failures.

## Distribute one program

Gust distributes separate compiler calls. One Zig executable [can link objects](../../docs/guides/zig.md) from different machines. More imports alone leave one call. Before changing another project's build, read the [project guides](../../docs/guides/README.md). Preserve existing independent steps and compare with the plain build and its tests.

Local CPUs run first. Use `GUST_ROUTE=remote` to force remote placement. For proof of distribution, require uncached `remote` results for different parts of that program on distinct workers. A successful build alone proves nothing about placement. Incremental compilation [works on workers only for Rust](tools.md#edits-and-incremental-compilation), with `GUST_ROUTE=remote`.

## Use Sortie workers

Inspect enrolled workers first, or enroll sessions the user explicitly allocated. Any valid Sortie session name works:

```sh
gust workers list
gust workers set gust-1 gust-2
gust workers check
```

- Use only sessions the user allocated; never pick others from `sortie ls`, and never start, stop, or release machines during builds. When working on Gust itself, use only allocated `gust-*` sessions.
- Workers receive source inputs and return executable outputs run locally—enroll trusted machines only; use `gust --local` to keep source local.
- `gust workers check` opens sessions kept idle for 10 minutes; run `gust workers disconnect` to close them.
- `gust workers set --ranges gust-01..gust-04` replaces enrollment with one inclusive numeric range. Use only when every member is allocated and trusted. Without `--ranges`, dots are literal. For intervals above 256, list reports `range` and check needs explicit names.

Preview worker cleanup with `gust cache prune --worker gust-1 --max-size 10G --dry-run --json`. Omit `--dry-run` only when authorized. After an interrupted request, inspect `gust cache stats --worker gust-1 --json` before retrying.

## When something goes wrong

1. Run `gust doctor --json` and follow `fix` for any `status: "problem"` check.
2. Rerun with `--trace` and inspect the reason.
3. Rerun with `--no-cache`; if that fails, fix the project or toolchain.
4. Run `gust workers check` if remote work is missing.

See [troubleshooting](../../docs/cookbook/troubleshooting.md) and the [command line reference](../../docs/contracts/cli.md).

## Update or remove Gust

Inspect the latest release with `gust update --check` and install it with `gust update`. Exit code 2 with `Not updated` means a development build is still installed. Only replace it with the printed `gust update --version TAG` command if the user wants the release. Update packaged installations with their package manager.

`gust uninstall --dry-run --json` verifies a Linux user install. Only use `gust uninstall --yes` for explicitly authorized removal. It preserves caches, configuration, skills, sessions and worker files.
