---
kind: cookbook
topic: troubleshooting
audience: users, operators, agents
---

# Troubleshooting

Check the install offline, trace decisions on stderr, and isolate whether plain builds fail too:

```sh
gust doctor
gust --trace zig build
gust --no-cache zig build
```

If `--no-cache` fails too, the problem is in the project or toolchain.

## Everything compiles again

| Trace | Cause | Action |
| --- | --- | --- |
| `pass` + reason | Inputs unverifiable; delegated to Zig | Check table below |
| `local` with new key every run | Unstable input (e.g., timestamp) | Make generated input deterministic |
| `local` once, then `hit` | Normal cold build | None |
| No Gust lines | Non-compile command or absolute compiler path | See [traditional.md](traditional.md) |

Common `pass` reasons (safe fallback to normal Zig; see [eligibility](../contracts/cli.md#eligibility)):

| Reason | Meaning |
| --- | --- |
| `computed import or embedded file` | Use a literal path or, for `@embedFile`, [plain strings joined with `++`](../designs/zig-workers.md#concatenated-embed-paths). Other expressions stay with Zig |
| `C import requires the local include environment` | Uses `@cImport` |
| `external or private source dependency` | Source outside project or in private dir |
| `argument file …` | A long command's [argument file](../designs/incremental-builds.md#1-long-zig-commands) is missing, changed, not written by Zig, or has a `'` or a backslash that Zig reads differently |
| `symlink input` | Input traversed through a symlink |
| `unsupported argument` | Flag effect unknown to Gust |
| `input changed during compilation` | Mid-build file edit |
| `incremental compilation stays with Zig` | `-fincremental` or `incremental = true` in `build.zig` |
| `--watch stays with Zig` or another flag | Zig runs [the whole build](../contracts/cli.md#zig-builds-without-the-cache) |

C-code `local` messages beginning with `not cached` (output used, not stored):

| Reason | Action |
| --- | --- |
| `Zig took this result from its own cache` | None; next real compile caches |
| `… changed around the time of the build` | None unless rewritten every build |
| `the result contains the time of the build` | Remove `__DATE__`/`__TIME__`/`__TIMESTAMP__` |
| `… includes files through the assembler` / `… uses a macro in __has_include` | Inputs cannot be enumerated |
| `computed include macro …` / `computed include directive` | Include the header by name, or through a macro that is just `"name.h"` or `<name.h>` |
| `foreign inputs were not observed` | None; the worker result is used, and a later local compile can cache it |

## Nothing runs on the workers

```sh
gust workers list
gust workers check
```

| Message | Cause & fix |
| --- | --- |
| `No workers configured` | [Enroll sessions](sortie.md#enroll-sessions-once) |
| `worker config must be a regular file writable only by its owner` | Make the worker file a regular file owned by you, without group or world write access |
| `is not a private directory` | Point `GUST_CACHE_DIR` at a directory you own. Gust removes group and other access from cache directories it opens |
| `invalid worker` | The name is not a [valid Sortie session name](../contracts/configuration.md#worker-names). For an SSH host or another kind of machine, [set a provider](providers.md). Gust 0.10.3 and earlier also refused Sortie names without a `gust-` prefix |
| `different compiler or standard library` | Worker Zig differs; use an official Linux x86-64 Zig release locally |
| `Zig version has no pinned archive` | Install matching Zig on workers manually |
| `download Zig` | Worker cannot reach `ziglang.org` or lacks `curl`/`tar`/`xz` |
| `set GUST_WORKER_BIN` | Non-Linux-x86-64 client or non-`-trimpath` build; use a release binary |
| Slow first remote build | Session open takes seconds; later builds [reuse sessions](sortie.md#keep-sessions-open) |
| SSH error | Test manual `ssh` to gateway (Gust uses batch mode, no password prompts) |
| `inputs of … exceed the limit of 8.0 GiB or 100000 files` | The Rust crate needs too much data for a worker and compiles locally. The message names the largest folder. After `a macro read …`, [that file](traditional.md#procedural-macro-inputs) made all package files necessary |
| `retrying … locally` | Worker failed mid-build; result valid; check session health |
| `continuing without …` | Worker failed to open; run `gust workers check` |

Client hits and builds fitting local CPUs never contact workers. To test remote execution, use `GUST_ROUTE=remote` with an edited file or empty `GUST_CACHE_DIR`.

### A Rust worker CPU lacks an instruction

Host-optimized compilers/linkers can trigger `SIGILL` on older x86-64 workers; Gust warns once per Cargo build and falls back locally. Supply a generic `rustc` via `gust workers set --rustc=/abs/path/to/rustc NAME...` or `GUST_RUSTC`.

## A small build got slower

Startup adds a few milliseconds, and `GUST_ROUTE=remote` can exceed local compile time for tiny objects. Compare `--local`, `--no-cache`, and default routing ([shim measurements](../reports/shim.md)).

## ccache, distcc or sccache is not used

Inspect `--trace`. Gust uses only installed tools and preserves explicit wrappers. Explicit `CARGO_INCREMENTAL=1` disables automatic `sccache`. [Configure CMake via Gust](traditional.md#cmake) to persist the launcher.

## Cache size, corruption, or clean testing

```sh
gust cache prune --max-size 10G
gust cache verify
GUST_CACHE_DIR=$(mktemp -d "${TMPDIR:-/tmp}/gust-cache.XXXXXXXX") gust --trace zig build
```

## Gust was not updated

`Not updated: this is a development build` means that you run a Gust you compiled yourself, and it is still installed. Run the command below the message to [replace it with the release](update.md#replace-a-development-build).

## Report a problem

Include `gust doctor` output, the command, and `--trace` output with private paths and names removed.
