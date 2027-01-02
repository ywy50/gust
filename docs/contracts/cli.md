---
kind: contract
topic: command line
audience: users, operators
---

# Command line

Gust uses the [CLI Spec](https://clispec.dev/) to guide machine-readable output and schema discovery, and the [Command Line Interface Guidelines](https://clig.dev/) to guide help, naming, and error messages. See [CLI standards research](../research/cli-standards.md) for the conventions Gust adopts.

Place Gust options before the tool; arguments after the tool belong to that tool. Gust writes diagnostics to stderr; the child owns stdout and exit status.

| Command | Behavior |
| --- | --- |
| `gust zig build` | Run the local build graph and cache eligible compiler steps |
| `gust zig build test` | Compile test executables and let the local runner execute them |
| `gust zig build-exe`, `build-lib`, `build-obj` | Build a standalone artifact, honoring explicit output paths |
| `gust zig test`, `gust zig run` | Cache compilation and run the result locally |
| `gust zig version`, `env`, `fmt` and other commands | Pass directly to Zig |
| `gust make`, `gust ninja` | Intercept C and C++ compiler names resolved on the build's search path and [use enrolled workers](../cookbook/traditional.md#workers-for-c-and-c) |
| `gust makepkg` | [Build an Arch Linux package](../cookbook/traditional.md#arch-linux-packages) with the same compilers |
| `gust autoreconf`, `gust ./configure` | [Generate and configure locally](../cookbook/traditional.md#autotools) before `gust make`. Any explicit path ending in `/configure` is accepted |
| `gust meson` | Wrap [Meson](../cookbook/traditional.md#meson) compiler commands during `compile`. Delegate other operations locally |
| `gust scons` | Wrap eligible [SCons](../cookbook/traditional.md#scons) object actions when no site is configured |
| `gust bitbake` | Delegate to [BitBake](../cookbook/traditional.md#bitbake) with its own task environment |
| `gust dotnet build`, `gust dotnet msbuild`, `gust msbuild` | [Route GCC work from MSBuild](../cookbook/traditional.md#msbuild). Other `dotnet` verbs, managed compilers and links stay local |
| `gust cmake` | [Configure a durable CMake launcher](../cookbook/traditional.md#cmake) or use a configured tree with `--build` |
| `gust cc`, `c++`, `gcc`, `g++`, `clang`, `clang++` | [Select installed ccache, distcc or sccache wrappers](../cookbook/traditional.md). With enrolled workers and `GUST_ROUTE=remote`, offer eligible compiles to [C and C++ workers](../cookbook/traditional.md#workers-for-c-and-c). |
| `gust cosmocc`, `cosmoc++`, `unknown-unknown-cosmo-cc`, `unknown-unknown-cosmo-c++`, `x86_64-unknown-cosmo-cc`, `x86_64-unknown-cosmo-c++`, `aarch64-unknown-cosmo-cc`, `aarch64-unknown-cosmo-c++` | [Cache Cosmopolitan multi-architecture and cross compilations](../cookbook/traditional.md#cosmopolitan-cosmocc) in Gust's verified local store |
| `gust go` | [Distribute supported Go builds](../cookbook/traditional.md#go-packages) with an existing `-trimpath`. Pass other commands to Go |
| `gust cargo`, `gust rustc` | [Use installed sccache, Gust's local Cargo library cache or enrolled workers](../cookbook/traditional.md#cargo-and-rustc), preserving explicit Cargo settings. [Optional native linker selection](../cookbook/traditional.md#local-rust-linker-selection) keeps eligible binaries local |
| `gust filcc`, `gust fil++` | Use the selected [Fil-C driver](../cookbook/traditional.md#fil-c) for C or C++ |
| `gust bazel`, `gust buck2` | [Delegate to the installed client](../designs/providers.md#bazel-and-buck2). Preserve native caches, execution platforms, startup flags and target arguments. Gust workers do not serve the Remote Execution API |
| `gust rebrew` | [Run installed Rebrew](../cookbook/traditional.md#rebrew) with its original arguments and environment |
| `gust hare build` | [Cache Hare compiler outputs](../cookbook/traditional.md#hare) and send eligible `harec` and QBE misses to workers. Other `gust hare` subcommands run locally |
| `gust c3c` | [Cache supported C3 programs and objects](../cookbook/traditional.md#c3) and offer portable objects to enrolled workers with `GUST_ROUTE=remote` |
| `gust swift`, `gust xcodebuild` | [Run the installed tool locally](../cookbook/traditional.md#swift-package-manager-and-xcode). A `pass` event reports which tool owns compiler selection. |
| `gust reprotest` | [Wrap local `reprotest` builds](../cookbook/reproducible-builds.md#running-with-reprotest-and-diffoscope) for Zig, C, C++ and Rust while preserving all variations (non-`null` virtual servers pass through) |
| `gust gradle`, `gust mvn`, `gust sbt` | [Run the selected JVM build tool](../cookbook/traditional.md#jvm-builds) with its own caches and compiler settings. Explicit `gust ./gradlew`, `gust ./mvnw` and `gust ./sbt` run the project launcher |
| `gust turbo run`, `gust turbo build` | [Cache native GCC objects](../cookbook/traditional.md#turborepo) in eligible Linux x86-64 tasks. Other Turbo commands pass through unchanged. |
| `gust nix` | [Run installed Nix](../cookbook/traditional.md#nix) with the original arguments and store policy. Tracing emits `pass` with command `nix`. Compiler integration requires a declared build input |
| `gust emerge` | Run [Gentoo Portage](../cookbook/traditional.md#gentoo-portage) with its own sandbox and compiler selection. A `pass` trace reports the wrapper request or delegation reason |
| `gust sh`, `bash`, `zsh`, `fish` and other shells | Run the shell normally with automatic Gust shims for installed tools |
| `gust workers set`, `list`, `check`, `disconnect`, `clear` | Manage trusted workers: [Sortie sessions](../cookbook/sortie.md) or [other machines](../cookbook/providers.md). `set` accepts `--rustc=/absolute/path/to/rustc`. `list` and `check` show the saved compiler and accept `--json` |
| `gust compilers list`, `stop` | Show or stop the [kept Zig compilers](#kept-zig-compilers). Both accept `--json` |
| `gust cache` | [Manage the local cache or inspect and prune one enrolled worker](#cache-maintenance) |
| `gust doctor` | [Check the installation](#installation-check) without contacting a worker |
| `gust completion bash`, `zsh`, `fish` | [Print a completion script](#shell-completion) |
| `gust update` | [Check for, install or roll back a release](../cookbook/update.md) |
| `gust upgrade` | Alias for `gust update` |
| `gust uninstall` | [Preview or remove the running Linux user binary](#uninstall) |
| `gust schema` | [Describe every command as JSON](#for-scripts-and-agents) |
| `gust version` | Print version and revision (`--json` adds platform, Go version, build kind) |
| `gust help`, `--help`, `-h` | Show summary (`gust help <cmd>` shows one command) |

See [configuration.md](configuration.md) for precedence, defaults, and file paths.

| Setting | Meaning |
| --- | --- |
| `--trace`, `-v`, `GUST_TRACE=1` | Report action keys, destinations, durations and totals |
| `--trace=json` | Emit Zig and direct C, C++, C3, Rust, Go, Hare and Cosmopolitan action events on stderr. Zig also emits a summary. Use `--trace` for wrapper selection |
| `GUST_ZIG_SHIM` | Empty or `auto` uses the embedded shim when this build has one, otherwise the Go fallback. `zig` requires the embedded shim. `go` selects the Go fallback. An absolute path selects a trusted shim executable |
| `--workers=NAMES`, `GUST_WORKERS` | Replace saved workers with a comma-separated list or `off`. Supply gateway and executable overrides again if needed |
| `GUST_PROVIDER` | Reach workers with `sortie`, `ssh` or [your own command](../cookbook/providers.md) |
| `--via=HOST`, `GUST_VIA` | SSH host that reaches the workers |
| `GUST_SORTIE`, `GUST_WORKER_BIN` | Paths to the Sortie CLI on the gateway and a matching Linux amd64 Gust binary on the client |
| `GUST_ROUTE` | Where Zig, C, C++, C3, Go, Hare and Cargo jobs compile with workers enrolled. Use `auto`, `remote` or `local` |
| `GUST_RUSTC` | Override the saved Rust compiler with an absolute executable path for this Cargo invocation |
| `GUST_LOCAL_JOBS` | Client compiler slots for Zig, C, C++, Go packages, Hare and Rust with workers enrolled. `GUST_RUST_LOCAL_JOBS` overrides this for Cargo |
| `GUST_KEEPALIVE` | How long an unused worker session stays open. `off` closes it with each build |
| `GUST_WORKER_SLOTS` | Override the maximum number of concurrent streams per enrolled worker. See [configuration](configuration.md#environment-variables) |
| `GUST_CONFIG` | Override the worker file under the user configuration directory |
| `GUST_DISTCC=sortie` | Use the [opt-in Sortie transport](../cookbook/distcc.md) when distcc is available and no distcc host or SSH setting is explicit |
| `GUST_DISTCCD` | Absolute path to a compatible distccd on each selected worker |
| `GUST_LINKER` | Preserve the project default or request `auto`, `mold`, `lld` or `wild` for eligible native links |
| `--local` | Disable automatic remote compilation. Explicit external wrappers keep their settings |
| `--no-cache` | Invoke the underlying tool directly. Its own cache still applies |
| `GUST_CACHE_DIR` | Override the `gust` directory under the OS user cache directory |
| `GUST_ZIG` | Select a Zig executable by path or command name |
| `SOURCE_DATE_EPOCH` | Validated per [reproducible-builds.org](../cookbook/reproducible-builds.md), keyed into Zig actions, forwarded to local and remote Zig compilers (malformed values pass through to the compiler), and preserved for traditional tools |
| `BUILD_PATH_PREFIX_MAP` | Preserved verbatim for traditional build tools; never forwarded to remote Zig workers |

Direct Zig, Cargo, Hare, GCC build and experimental Rebrew routes accept `--workers` and `--via`. Wrapped shells (`gust bash`, `gust zsh` and shells in `/etc/shells`) prepend a temporary shim directory for installed tools. Shell shims forward worker selection flags only to Zig and Cargo. For Make, Ninja and CMake inside a shell, use saved enrollment or environment overrides. `--trace`, `--local` and `--no-cache` apply normally. Optional distcc uses saved enrollment or environment overrides. Lines ending in `[Zig shim]` come from the embedded binary.

Each JSON trace line has an `event` field (filter stderr for lines starting with `{`).

With `GUST_LINKER` enabled, `linker` events identify the compiler driver in `command`, the linker in `name` and the decision in `reason`. A `selected` event marks an attempted link. A later `default` with a retry reason means the project linker ran instead.

For eligible native Rust programs, `GUST_LINKER=auto` and `GUST_LINKER=lld` retain a verified [self-contained LLD prefix](../reports/rust-links.md#bundled-lld-through-gcc). A `Rust sysroot` reason precedes `selected`. A failed bundle check leaves the original command with rustc's driver. Explicit linker settings still take precedence.

For [native C and C++ links](../cookbook/traditional.md#native-links), `default` with reason `preserve archive order` keeps the project linker before any probe. This protects archive selection when a later input could introduce a new reference or whole-archive mode remains active.

| Event | Meaning |
| --- | --- |
| `hit` | Restored from client cache |
| `local` | Compiled on client |
| `remote` | Completed by `worker` (`cached: true` = worker cache hit) |
| `retry` | Worker failed; retrying locally |
| `script` | `build.zig` compiled locally (or restored if `cached: true`); excluded from totals |
| `unavailable` | Auto route could not open `worker` (`reason` explains); build continues (`worker: "the relay"` means fallback to per-worker SSH) |
| `pass` | Delegated to original compiler or build tool. Check `reason`, `command` for a [whole command](#zig-builds-without-the-cache) and `name` for a Zig build step. Text traces show `name` and `reason` |
| `kept` | A [kept Zig compiler](#kept-zig-compilers) compiled the step, on `worker` if it is set and otherwise on the client. `reason` starts with `started` or `updated`. Counts as `remote` or `local` in the summary |
| `unkept` | With `GUST_ZIG_KEEP` set, no kept compiler was used for the step (`reason` explains). The event of the ordinary path follows |
| `cache` | Cache entry discarded or not saved (`reason` explains) |
| `wrapper` | [Gust turned incremental compilation off](#rust-incremental-compilation) for an installed sccache. JSON only. The text trace shows `CARGO_INCREMENTAL=0` |
| `summary` | Build totals (client hits, local compiles, completed remote actions, pass-throughs) |

With a Zig worker pool, `summary.workers_requested` counts distinct workers reserved, including failed or cancelled opens. Zero means the scheduler requested no worker. A positive count can include reused sessions. Use `remote` events to identify which workers supplied results.

For portable Zig, a `remote` event with `discovered=true` identifies a verified [directory result](../designs/result-index.md). It also has `cached=true` and zero source bytes. An ordinary submission can still hit a worker cache without discovery. An unsuccessful read cannot authorize a compile. Gust tries other copies before normal scheduling.

| Zig JSON summary field | Meaning |
| --- | --- |
| `result_lookups` | Action keys queried after grouping concurrent requests for identical work |
| `result_fetches` | Cache-only worker attempts, including failed connections |
| `result_misses` | Confirmed absent or damaged copies during those attempts. Transport failures do not count. |
| `result_hits` | Accepted object requests served by discovery. Concurrent consumers may share one transfer. |
| `directory_requests` | Directory batches, additional page requests, publications and conditional removals |
| `directory_sent_bytes`, `directory_received_bytes` | Directory JSON bytes over the gateway relay, excluding framing and SSH. Direct local metadata access uses zero network bytes. |

`key` identifies the action. `remote` events include `worker`, `cached`, `sent_bytes`, `received_bytes` (uncompressed), `wire_sent_bytes`, `wire_received_bytes` (actual stream bytes), and `duration_ms` (empty fields omitted).

For remote GCC, Clang and Fil-C actions, `input_bytes` and `output_bytes` sum the sizes of all files in the action and result manifests, including headers already available to the worker. A header used by two actions counts once for each action. These fields exclude compiler setup and protocol messages. Clang and Clang++ worker events use `command` equal to `clang`. Fil-C events use `filc` for all four driver aliases. See [kernel wire measurements](../reports/wire.md#kernel-build) for how to count the complete streams.

For Rebrew, `--trace=json` writes a `rebrew_delegate` event with a `reason` when the command delegates in place. The experimental `GUST_REBREW=sortie` route reports `rebrew_start` with `inflight` when it starts a worker request, `rebrew_remote` for an admitted worker result and `rebrew_fallback` on failure. The stock adapter confirms object publication before Gust records remote success. Declines and missing confirmations count as fallback. These events include `worker`, empty for an unassigned offer. `--trace` writes routing decisions as text. Rebrew writes its own diagnostics to the same stderr stream.

## Eligibility

Tested on Zig 0.17.1 and 0.16.0. `hit` = cache restore; `local` = Gust-driven local compile; `pass` = delegated to Zig with `reason`.

For `gust zig build` on Linux x86-64, a direct Zig 0.17.1 installation can [bootstrap Maker](../designs/hot-path.md#first-maker-compilation) with its self-hosted backend on first use. Project backend, optimization and target choices stay unchanged. Explicit runner, library and debug selections keep their usual paths. A failed bootstrap returns to Zig discovery before the graph starts.

For Bazel and Buck2, `pass` describes delegation of the whole invocation and `command` identifies the client. Gust's `--local` and `--no-cache` cannot disable a client's own executor or cache. Use native logs to determine where actions ran.

Gust caches pure Zig sources, declared modules, generated Zig sources in-project, `zig-pkg` packages, literal imports, `@embedFile` and, on [Linux clients](../designs/zig-c-code.md), C/C++/asm sources, libc and system libraries. Embed paths can also [join plain quoted strings](../designs/zig-workers.md#concatenated-embed-paths) with `++`. Other computed paths, symlinked or out-of-project Zig files, `@cImport` and unsupported flags pass through to Zig. Unverifiable compiler replies rerun the original command so real diagnostics appear.

### Kept Zig compilers

With `GUST_ZIG_KEEP=on`, Gust keeps the Zig compiler of an edited step running. The next `gust zig build` after an edit then recompiles only what changed. The [design](../designs/zig-fast-edits.md) explains the rules.

| Build of a step | Trace |
| --- | --- |
| First build in this project, or with other build options | `unkept` with `first build of this step`, then the ordinary event |
| First edit. The whole program compiles once | `kept`, `started: no compiler was running` |
| Later edits of Zig files | `kept`, `updated` and the number of updates |
| Edit with a compile error | `kept`, ending in `compile errors`. The diagnostics come from an ordinary compiler |
| A file was added or removed, or a file other than Zig source changed | `kept`, `started` and the cause |
| Exact result in Gust's cache, for example the first build's sources again | `hit` |
| Library, object, release build, C code, native library, other target or Zig version | `unkept` and the cause, then the ordinary event |

These programs behave like ordinary debug builds, but their bytes differ and depend on earlier edits. Gust never stores them in a cache or offers them to another build.

Each machine keeps at most four compilers, in 4 GiB or half of its memory, whichever is less. They stop after 10 idle minutes, and stopping them early is safe:

```sh
gust compilers stop
```

**With `GUST_ROUTE=remote`, the compilers run on the workers.** An edit goes to the worker that has the compiler of that step. If this worker is lost or busy for more than a second, another one compiles in full and keeps its own. The `kept` event then names the `worker`, and `reason` ends with the bytes its compiler read: few after `updated`, all sources and the standard library after `started`. Compilers on workers end with the worker session, so they need `GUST_KEEPALIVE`. This command ends them at once:

```sh
gust workers disconnect
```

With the routes `auto` and `local`, compilers run on the client. The [worker design](../designs/zig-worker-state.md) has the details.

### Zig builds without the cache

| Command | Trace |
| --- | --- |
| `gust zig build` with `--watch`, `--webui`, `--fuzz`, `--listen`, `--time-report`, `--build-runner`, `--zig-lib-dir` or `ZIG_BUILD_RUNNER` | Zig runs the whole build. One `pass` event with `command` equal to `build` and the flag in `reason`. No summary |
| `gust zig build-exe` or another direct compile with `--listen=-` | Zig runs the command. One `pass` event with the compiler command and a reason. No summary |
| `gust zig build -fincremental` | One `pass` event per compile step with its `name`, except steps with `incremental = false` in `build.zig`. Gust requests no workers and no extra jobs |
| `gust zig build` with a step that sets `incremental = true` in `build.zig` (Zig 0.17) | One `pass` event for that step. Gust serves the others |

From 30 KiB of arguments, Zig's build system passes them in a file. Gust [expands the file](../designs/incremental-builds.md#1-long-zig-commands) and treats the command like a shorter one. A file Zig did not write, or one that changed, goes to Zig as it is, with a `pass` event whose `reason` starts with `argument file`.

Workers also accept [selected stripped release-mode C objects](../designs/zig-workers.md#first-worker-route-for-zig-c-objects) built by Zig for explicit x86-64 or AArch64 Linux musl targets. Debug and native C builds, links and system dependencies stay on the client.

For those objects, [project include directories](../designs/zig-workers.md#project-include-directories) can use top-level `-I dir` or `-Idir` before the module boundary. Use clean project subdirectories and literal quoted or angle-bracket `.h` names. All headers must resolve in the project when using `-I`. Mixed bundled and project searches, external paths, per-file include flags and unresolved names keep the original local route.

For local C compilation on Linux, Gust tracks [quoted include macros](../designs/zig-c-code.md#header-operands) defined in source or with `-D`. Adding a file beside the including source or in an earlier search directory invalidates a hit. A path used only as a string creates no dependency. Unresolved names, conflicting definitions and computed operands produce a `local` event with a reason and leave the result uncached.

Gust [tracks header aliases](../designs/zig-c-code.md#header-paths-and-aliases) because `#pragma once` can process two identical copies differently from two names for one file. Leading parents such as `../config.h` require the actual lookup to agree with the cleaned path for each file found. Interior parents such as `sub/../config.h` leave the compilation uncached. Explicit C inputs and search directories with `..` pass through to Zig. Runtime paths such as `$ORIGIN/../lib` keep their original spelling and eligibility.

On misses with C, C++ or assembly sources, Gust gives Zig a fresh local compiler cache. This prevents a [previous manifest](../research/zig-c-inputs.md#a-shadow-with-zigs-cache-retained) from hiding a new header. The global tool cache and requested output locations are unchanged.

On Linux, `gust zig build` caches eligible [Zig 0.17.1 translation steps](../designs/zig-c-code.md#translate-c-headers) locally. Look for `command` equal to `translate-c` in `local` and `hit` events. The input can be one project `.h` or `.c` file with ordinary include paths, simple macro names or decimal integer definitions, target, optimization, language standard and libc options. Other versions, computed macro values and unsupported flags stay with Zig. Direct `gust zig translate-c` and its stdout are unchanged.

Cache entries may retain debug paths/data and have no automatic size cap; use [`gust cache prune`](#cache-maintenance).

### Rust incremental compilation

When [Cargo compiles crates incrementally](../cookbook/traditional.md#incremental-compilation), the `reason` of a `local` event names why a crate stayed on the client.

| `reason` or field | Meaning |
| --- | --- |
| `local incremental state` | The client compiled this crate before, so rustc redoes only the changed code inside it |
| `explicit incremental setting` | You or the project turned incremental compilation on |
| `unsupported incremental directory` | Your own compiler flags chose a directory outside Cargo's target directory |
| `incremental compilation, macro or link needs local rustc` | No workers are enrolled |
| `incremental_disabled: true` on a `wrapper` event | sccache is older than 0.20, so Gust set `CARGO_INCREMENTAL=0` and workspace crates compile without incremental state |

## Uninstall

On Linux, verify the running user installation and print its path without changing any files. A bare `gust uninstall` also previews.

```sh
gust uninstall --dry-run
```

After checking the path, confirm removal of that binary alone.

```sh
gust uninstall --yes
```

The only eligible path is `$HOME/.local/bin/gust`. Run as its owner without sudo. The file must be executable, unprivileged and have one hard link. Gust rejects symlinks and requires the home, `.local`, `bin` and executable to belong to the caller without group or other write access. It checks the executing file through `/proc/self/exe` and takes the update lock. There is no install receipt. A manually copied Gust at the same path qualifies too. Use the package manager for a package installation.

Gust keeps the directory, other binaries, caches, configuration, installed skills, sessions and all worker files. No network access is required. Custom installation paths and macOS are outside this command's scope. If a concurrent replacement cannot be restored without overwriting another file, Gust reports the retained file's location.

Both modes accept `--json`, returning `path`, `dry_run` and `removed`. Supplying both `--dry-run` and `--yes`, a destination or worker options is a usage error. An unsafe installation produces `verification`. A contested lock produces `busy`.

## For scripts and agents

`gust schema [command...]` describes commands, options, effects, outputs, and errors as JSON offline:

```sh
gust schema cache prune
```

Gust management commands accept `--json` (one JSON object on stdout). On failure, the last line of stderr is an error object, even for usage errors:

```json
{"error":{"exit_code":2,"hint":"Did you mean \"check\"?","kind":"usage","message":"unknown workers command \"chekc\"","retryable":false}}
```

| Kind | Exit | Retryable | Meaning |
| --- | --- | --- | --- |
| `usage` | 2 | No | Invalid command, option, or value |
| `config` | 2 | No | Invalid setting or worker file |
| `not_found` | 1 | No | Missing binary, file, or release |
| `network` | 1 | Yes | Worker or GitHub unreachable |
| `verification` | 1 | No | Checksum, version, or toolchain mismatch |
| `busy` | 1 | Yes | Lock held by another process |
| `internal` | 1 | No | Any other failure |

Exit 1 **without** an error object means the command succeeded and found a problem (e.g., failed worker or corrupt cache entry), detailed on stdout. **Build commands** pass arguments, output, and exit status directly from the build tool; use `--trace=json` for Zig.

## Worker status

To replace the selection with four explicitly allocated, trusted sessions, use

```sh
gust workers set --ranges gust-01..gust-04
```

`--ranges` interprets only the first argument as an inclusive range. Additional names follow in the given order. Both endpoints need the same nonempty prefix and increasing decimal suffixes. If either suffix has leading zeros, use equal widths. Invalid or duplicate names leave the previous enrollment intact. A normal `workers set`, `--workers` or `GUST_WORKERS` always treats dots literally. See [storage and bulk operations](configuration.md#numbered-workers).

`gust workers list` inspects the local keeper without connecting. A session must match the worker name, configured provider command and gateway. Changing the provider or `GUST_SORTIE` can leave the old session open until expiry while the new route shows `closed`.

| Status | Meaning |
| --- | --- |
| `open` | Verified session waiting for next build |
| `in use` | Active in a build |
| `closed` | Next build will open it |
| `range` | More than 256 names represented by one bracketed declaration. Individual connection states are omitted |

`gust workers check` connects, compares Zig versions, leaves sessions open, prints `ready`/`failed` with detail, and exits 1 if any failed. `--json` outputs `via` and `workers` (`name`, `status`, `detail`; `check` adds `zig`, `toolchain`).

## Cache maintenance

```sh
gust cache
gust cache prune --max-size 10G
```

| Command | Effect | Exit |
| --- | --- | --- |
| `gust cache stats` | Show path, actions, blobs, size (default) | 0 |
| `gust cache verify` | Hash blobs, check records, delete corrupt entries | 1 if damaged |
| `gust cache prune --max-size SIZE` | Evict LRU entries above `SIZE` | 0 |
| `gust cache clear` | Delete all entries | 0 |
| `gust cache stats --worker NAME` | Inspect one enrolled worker's action records and blobs | 0 |
| `gust cache prune --worker NAME --max-size SIZE` | Prune the selected worker to a one-time byte target | 0 |

`SIZE` accepts bytes or `K`/`M`/`G`/`T`. `--json` outputs `path`, `actions`, `blobs`, `bytes` (plus `damaged` for `verify`, `removed_bytes` for `prune`/`clear`). Previews of `prune` and `clear` with `--dry-run` add `dry_run: true`. A missing local cache reports zero counts and bytes without creating the directory. All four commands reject symlinks at the cache's `actions` or `blobs` directory. Opening the cache also requires directories owned by the caller and removes group and other access. Verification, pruning and clearing check both directories before deleting anything.

Pruning keeps newer action records by modification time, counting shared outputs once. Local hits update usage timestamps at most daily. Worker records use write time. Evicted actions recompile. Recent blobs and interrupted writes have an hour of grace, so a worker can exceed the target until the next prune. Concurrent builds can change totals during a scan. Stats and prune reject linked action or blob directories.

### Worker cache

`--worker` requires a single name in [saved enrollment](configuration.md#order-of-precedence). Only `stats` and `prune` support it. Cache commands reject `--workers` and `--via`. Worker requests also reject `--local` and `--no-cache`. Without `--worker`, cache commands operate locally.

Worker JSON adds `worker` and uses the literal path `~/.cache/gust/worker`. A preview returns `dry_run: true`, current counts and removable bytes in `removed_bytes`. A real prune returns remaining counts and bytes removed. Neither sets an ongoing limit. Only managed action records, blobs and interrupted writes count. Toolchains, bootstrapped binaries, locks, job directories and other compiler caches are independent.

An invalid selection exits 2. Connection and worker errors exit 1. A lost reply can follow partial eviction, so inspect usage before retrying. Gust never retries a prune or redirects it to local storage. See the [worker procedure](../cookbook/sortie.md#manage-worker-storage).

## Installation check

```sh
gust doctor
```

Reports `ok`, `info` (missing optional tools), or `problem` (with fix; exits 1). `--json` outputs `version`, `revision`, `platform`, `healthy`, and `checks` (`name`, `status`, `detail`, `fix`). Runs `zig version` locally without contacting workers; use `gust workers check` for workers.

With `GUST_LINKER` unset or set to `default`, doctor skips linkers. To test all three candidates with local GCC and Clang on PATH, run

```sh
GUST_LINKER=auto gust doctor --json
```

Each `linker.mold`, `linker.lld` or `linker.wild` result names the drivers tested. If neither named driver exists, doctor tries `cc`. The drivers link and run temporary native C and C++ programs under a shared 15-second budget. They ignore previous probe results and leave them unchanged. A pass with any driver is `ok`. No pass is informational for `auto` and a problem for an explicitly named linker. Invalid settings produce a `linker` problem. Project flags and compiler overrides still affect actual selection.

## Shell completion

Bash (`~/.bashrc`), Zsh (`~/.zshrc` after `compinit`), and Fish:

```sh
source <(gust completion bash)
source <(gust completion zsh)
gust completion fish > ~/.config/fish/completions/gust.fish
```

Delegates completion after a wrapped tool name where the shell supports it.

## Direct outputs

Gust's wrapper recursion limit also applies to indirect Go, Hare, C3 and build tool launchers. When a tool repeatedly routes back into Gust, the command exits 126 and suggests correcting PATH.

Direct compiles restore primary outputs and companions together (e.g., Windows `.pdb` and DLL `.lib`: `-femit-bin=out/renamed.dll` from `demo.zig` restores `out/renamed.dll`, `out/renamed.pdb`, `out/demo.lib`). Intermediate objects stay in Zig's cache. Unfamiliar output sets, out-of-project paths, symlinks, and special files defer to Zig.
