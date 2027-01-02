---
kind: contract
topic: configuration and files
audience: users, operators, contributors
---

# Configuration

Gust needs no config file; the worker file stores enrolled workers, routing, and optional `rustc` path.

## Order of precedence

First match wins for worker selection:

1. `--workers` and `--via` CLI flags
2. `GUST_WORKERS`, `GUST_VIA`, and `GUST_SORTIE`
3. Saved worker file
4. None (local compilation)

Setting `GUST_WORKERS` or `--workers` replaces the saved list, gateway, and Sortie path (resupply if needed); Cargo still uses the saved `rustc`. Gust never reads worker settings from project checkouts.

For [worker cache maintenance](cli.md#worker-cache), `--worker` selects one entry from the worker file chosen by `GUST_CONFIG`. Gust uses the saved provider, gateway and Sortie path. Build overrides `GUST_WORKERS`, `GUST_VIA`, `GUST_SORTIE`, `GUST_PROVIDER`, `GUST_ROUTE` and `GUST_KEEPALIVE` do not redirect that request. `GUST_WORKER_BIN` still selects the executable for bootstrap.

## Environment variables

| Variable | Default | Effect |
| --- | --- | --- |
| `GUST_WORKERS` | saved list | Comma- or space-separated [worker names](#worker-names). `off` compiles locally |
| `GUST_PROVIDER` | `sortie` | How Gust reaches the workers: `sortie`, `ssh` or a [command of your own](../cookbook/providers.md) with `{name}` and `{script}` |
| `GUST_VIA` | saved value | SSH alias of a gateway that runs the provider's command |
| `GUST_SORTIE` | `sortie` | Path of the Sortie executable, on the gateway if there is one |
| `GUST_WORKER_BIN` | this executable | Linux x86-64 Gust binary to install on workers. Required when the client runs another platform |
| `GUST_ROUTE` | `auto` | Where work compiles with workers enrolled. `auto` fills client slots first and sends overflow to workers. `remote` offers eligible misses to workers first. `local` uses the client and skips worker result discovery |
| `GUST_LOCAL_JOBS` | calculated | How many Zig, C, C++, eligible Go package, Rust or Hare compilers run on the client at once while workers are enrolled, from 1 to 1024. The default is the CPU count, at most one per GiB of available memory and never less than one |
| `GUST_KEEPALIVE` | `10m` | How long an unused worker session stays open for the next build, from `1s` to `24h`. `off` closes sessions with each build |
| `GUST_WORKER_SLOTS` | `0` | Jobs that one worker may hold at the same time. Zero uses twice the worker's effective CPU count once connected. A positive count also contributes to the automatic job budget for `gust zig build`, ordinary top-level `gust make`, and supported `gust cmake --build` commands that leave parallelism at its default |
| `GUST_CONFIG` | see [files](#files) | Location of the worker file |
| `GUST_CACHE_DIR` | see [files](#files) | Location of the client cache |
| `GUST_ZIG` | `zig` | Zig executable, by path or name |
| `GUST_ZIG_SHIM` | `auto` | `auto`, `zig`, `go` or an absolute path to a trusted shim |
| `GUST_ZIG_KEEP` | `off` | `on` makes `gust zig build` [recompile only what changed](../designs/zig-fast-edits.md) after an edit, by keeping the Zig compiler running for 10 idle minutes. A duration from `1s` to `24h` sets another limit. Applies to debug programs and tests without C code, with Zig 0.17 on x86-64 Linux. Other steps build as usual |
| `GUST_TRACE` | off | `1` for readable traces, `json` for supported action and delegation events as JSON |
| `GUST_CPP_SCAN_JOBS` | CPU count | C and C++ dependency scans at once, from 1 to 1024 |
| `GUST_LINKER` | `default` | Preserve the project linker, or request `auto`, `mold`, `lld` or `wild` for [native C and C++](../cookbook/traditional.md#native-links) or [local Rust links](../cookbook/traditional.md#local-rust-linker-selection). Under [Linux memory pressure](../designs/linking.md#memory-pressure-on-c-and-c-links), participating C and C++ links share one slot per cache. [Doctor](cli.md#installation-check) checks the selected drivers |
| `GUST_RUST_LOCAL_JOBS` | `GUST_LOCAL_JOBS`, or its default | Local Rust compilers at once on Gust's direct Cargo route, with or without workers, from 1 to 1024 |
| `GUST_RUST_SCAN_JOBS` | same as `GUST_RUST_LOCAL_JOBS` | Rust dependency scans at once, from 1 to 1024 |
| `GUST_RUST_LOCAL_PACKAGES` | none | Comma-separated Cargo package names to compile locally, including packages whose macros require private inputs |
| `GUST_RUST_HERMETIC_PACKAGES` | none | Comma-separated names of [macro consumers](../cookbook/traditional.md#procedural-macro-inputs) whose inputs are known to be complete. Local package selection takes precedence. No wildcards. |
| `GUST_RUSTC` | `rustc` in the worker enrollment, if set | Absolute path to the compiler Gust supplies to Cargo on local and distributed routes |
| `GUST_DISTCC` | off | `sortie` sends C and C++ cache misses to [distcc on enrolled sessions](../cookbook/distcc.md) |
| `GUST_REBREW` | worker configuration | `sortie` offers a private compiler socket to a compatible Rebrew build. In a Rebrew project it also appends a temporary [stock 6.195.0 adapter](../cookbook/traditional.md#rebrew) to the child's `PYTHONPATH`. `off` disables the route. Eligible compiles require a matching Rebrew worker and admitted toolchain. The experimental route defaults to one slot per worker unless `GUST_WORKER_SLOTS` is set |
| `GUST_REBREW_SOCKET` | unset | Private compiler socket set by Gust for the Rebrew subprocess or the CMake build and its children |
| `REBREW_ACTION_SOCKET` | unset | Upstream Rebrew's private action socket. Gust preserves inherited sockets for nested builds. Local, bypass and worker-off invocations clear both Rebrew sockets before launching tools or shells |
| `GUST_DISTCCD` | `distccd` | Absolute path of distccd on those sessions |
| `GUST_PORTAGE` | unset | `ccache` requests [Portage's native compiler aliases](../cookbook/traditional.md#gentoo-portage) in the child environment for `gust emerge` |

Gust respects wrapped-tool settings (`DISTCC_HOSTS`, `CCACHE_PREFIX`, `RUSTC_WRAPPER`, `ZIG_GLOBAL_CACHE_DIR`; see [traditional.md](../cookbook/traditional.md)). Never set `GUST_INTERNAL_*` variables. See [development.md](../cookbook/development.md#test-settings) for build/test variables.

For automatic Zig builds using `--via` or a configured SSH gateway, a [short initial queue](../designs/scheduling.md#short-zig-queues-on-a-cold-gateway) allows up to one second for local slots to free up before connecting. This applies to at most two waiting jobs and never more than the local slot count. A longer queue, a possible kept session or `GUST_ROUTE=remote` starts connections immediately.

For eligible Zig work, [reported worker results](../designs/result-index.md) can avoid a compile. Client hits never contact the directory. Direct providers consult private local records before compiling. Automatic builds can use a local slot while the gateway is cold. Forced remote builds look up copies before scheduling a worker compile. Unreported results remain available through ordinary worker submissions. [Compare these settings on one Zig job](https://ywy50.github.io/gust/?tab=routing).

Make, Ninja, and CMake use workers when `-j` exceeds local CPUs or `GUST_ROUTE=remote` (otherwise installed `ccache`/`sccache`). `gust makepkg` always enables the worker route since package config sets `-j`.

In `auto` mode, Cargo uses workers only when `-j` or `CARGO_BUILD_JOBS` exceeds local slots. Gust doesn't read `build.jobs` in Cargo config. With no workers or enough client slots, Cargo uses installed sccache or Gust's [local Rust cache](../cookbook/traditional.md#cargo-and-rustc). Gust caps local concurrency and overtakes any remote job held >1 min while the client is idle. Rust builds open up to four on-demand Sortie connections per worker (sharing cache, compile capacity, and `GUST_WORKER_SLOTS`), retained for `GUST_KEEPALIVE`.

`gust workers set --rustc=/abs/path/to/rustc NAME...` saves a `rustc` path (`GUST_RUSTC` overrides per call); Gust passes it as `RUSTC` even with `--local`, `--no-cache`, or `GUST_ROUTE=local`. Explicit Cargo choices take precedence: `RUSTC`, `CARGO_BUILD_RUSTC`, `RUSTUP_TOOLCHAIN`, leading `+toolchain`, Cargo config compiler keys, `--config`/`-C`, and configs with includes/escapes/unreadable files (implicit rustup overrides and `rust-toolchain.toml` are not inspected; pass `+toolchain` explicitly).

## Worker file

Written by `gust workers set` (without `--rustc`, clears saved compiler) and emptied by `gust workers clear`:

```json
{
  "workers": ["gust-1", "gust-2"],
  "via": "buildhost",
  "sortie": "go/bin/sortie",
  "rustc": "/absolute/path/to/rustc",
  "slots": 0
}
```

Gust reads the worker file only when it is a regular file owned by the caller and not writable by group or others. A symlink, another owner's file, or group or world write access is a configuration error.

An optional `provider` field uses the same values as `GUST_PROVIDER`. Without it, the workers are Sortie sessions. Names follow [these rules](#worker-names).
Each worker pool takes a private copy of the ordered names. Before opening any connection it validates the entire selection, including unused entries. A changed enrollment applies to subsequent pools.
The optional `slots` field uses the same values as `GUST_WORKER_SLOTS`, which overrides it.
Set `"rebrew": true` in the trusted worker configuration to enable the experimental compiler route for ordinary `gust rebrew` calls. This setting defaults to false and project files cannot add worker destinations.

### Worker names

Gust uses only the names you list or enroll. It never looks for other sessions and never starts, stops or removes one.

| Provider | Accepted names |
| --- | --- |
| Sortie | Every valid Sortie session name: 1 to 63 letters, digits, dots, underscores or dashes, starting with a letter. Sortie reserves names that begin with `bc-`. No other prefix is required or refused |
| SSH or your own command | Host and pod names of up to 253 characters, such as `me@office-1`. They start with a letter or digit and can also contain `:` and `/` |

Duplicate names, spaces and shell characters are refused for every provider. Sortie session IDs such as `20270103-120000` are not names. Give such a session a name with `sortie rename ID NAME`. `GUST_WORKERS=off`, `--workers=off` and `gust workers set off` mean no workers, so rename a session that is called `off`.

### Numbered workers

[Range enrollment](cli.md#worker-status) saves the first entry as a single string such as `[gust-01..gust-04]`. Brackets are reserved for the trusted file. Older clients reject this entry. A literal `gust-01..gust-04` still names one worker. Use concrete names for overrides and single-worker cache operations. Every name must satisfy the chosen provider's rules.

Native compiler pools resolve numbered workers on demand. For intervals through 256 members, Gust lists and checks every name and includes them all in the automatic job estimate. Larger intervals count as one declaration for that estimate. Supply the project's own parallelism flag when needed. Gust summarizes larger intervals in `workers list` and requires explicit names for bulk consumers such as `workers check`, distcc and Rebrew. Existing explicit lists have no new limit. When selecting an override, resupply any required gateway and provider settings.

## Files

| Linux path | Contents |
| --- | --- |
| `~/.config/gust/workers.json` | Enrolled workers |
| `~/.cache/gust/actions` | Successful action records |
| `~/.cache/gust/blobs` | SHA-256 verified outputs |
| `~/.cache/gust/compilers` | Socket, lock and private directories of [kept Zig compilers](cli.md#kept-zig-compilers) |
| `~/.cache/gust/shims` | Hash-keyed compiler shims |
| `~/.cache/gust/support` | Zig helper sources and memoized toolchain startup data |
| `~/.cache/gust/tmp` | Temporary files |

Linux honors `XDG_CONFIG_HOME` and `XDG_CACHE_HOME`. macOS uses `~/Library/Application Support` and `~/Library/Caches`. Kept-session sockets live in `$XDG_RUNTIME_DIR/gust` (or `$TMPDIR/gust-UID`). Per-project `gust` notes inside Zig's cache directory are safe to delete. Workers store their binary, toolchains and cache under `~/.cache/gust/worker`. Gateways store the [relay](../decisions/0005-relay.md) binary there.

The cache directory, `actions`, `blobs` and `tmp` must be directories owned by the caller. Gust refuses a cache another user owns and removes group and other access from a directory the caller owns.

The private `gust/result-locations-v1` directory under the OS user cache holds location metadata on the direct client or gateway. `GUST_CACHE_DIR` changes the artifact store independently. The [cache maintenance commands](cli.md#cache-maintenance) manage artifacts. Losing location metadata can cost a hit. There is no automatic size limit.
