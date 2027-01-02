---
name: gust
description: Use Gust to speed up Zig, C, C++ and Rust builds with a verified cache and other machines as workers. Covers prefixing build commands, reading traces, enrolling workers, checking where work ran and recovering from failures. Use when a project is built with gust, or when asked to cache or distribute a build.
---

# Build with Gust

Prefix the project's normal build command with `gust`, preserving all arguments:

```sh
gust zig build test
```

Exit status, compiler diagnostics, and test output match the original tool; judge builds by exit status.

## Distribute one program

Check the [project guides](../../docs/guides/README.md) before changing another project's build. Inspect the existing compiler calls and preserve independent steps already present. A [single Zig executable](../../docs/guides/zig.md) can link separate objects built on different machines. Additional imports alone leave one compiler invocation. Compare with the plain build and test behavior. For proof of distribution, require uncached `remote` results for different parts of that program on distinct workers.

## Pick a command

| Project | Command |
| --- | --- |
| Zig | `gust zig build` |
| Make | `gust make -j8` |
| Gentoo Portage | `gust emerge` preserves Portage settings. `GUST_PORTAGE=ccache` requests native aliases. Check ccache statistics for hits, since `pass` only reports delegation |
| AArch64 Linux Kbuild | `gust make ARCH=arm64 CROSS_COMPILE=aarch64-linux-gnu- vmlinux` |
| MIPS little-endian GCC and G++ | `gust make CC=mipsel-linux-gnu-gcc CXX=mipsel-linux-gnu-g++` |
| CMake | `gust cmake -S . -B build`, then `gust cmake --build build` |
| Ninja | `gust ninja` |
| Autotools | `gust ./configure` locally, then `gust make -j4` |
| Meson | `gust meson setup build` locally, then `gust meson compile -C build` |
| SCons | `gust scons -j4` for eligible object actions without a configured site |
| BitBake | `gust bitbake` delegates. Use a declared native Gust dependency inside the recipe and verify the task trace separately |
| MSBuild | `gust dotnet build`, `gust dotnet msbuild` or installed `gust msbuild` |
| Nix | `gust nix build` keeps Nix in control. [Declare Gust and Zig](../../docs/cookbook/traditional.md#nix) inside the derivation to cache repeated compiler actions |
| Cosmopolitan | `gust cosmocc …` or `gust make -j8` (verified local cache for fat/cross objects) |
| Fil-C | `gust filcc -c main.c` or `gust fil++ -c main.cpp` with 0.687 musl's `build/bin` on PATH. Check `command=filc`, including for the package's Clang aliases |
| Cargo | `gust cargo build` |
| Go 1.27 on Linux amd64 | `gust go build -trimpath ./...` when the build already uses `-trimpath` |
| Bazel | `gust bazel build //:app` |
| Buck2 | `gust buck2 build //:app` |
| Turborepo with native GCC tasks | `gust turbo run build` |
| Rebrew | `gust rebrew …` (Rebrew owns the compiler and sandbox) |
| Hare | `gust hare build` (Linux x86-64, Hare 0.26.3). Check `harec` and `qbe` events. Native Hare cache hits start no compiler. Assembly and linking stay local. |
| C3 | `gust c3c build` (static Linux x64 0.8.7 freestanding programs). For [portable objects](../../docs/cookbook/traditional.md#c3) use `GUST_ROUTE=remote` and verify `remote` with `command: "c3c"`. |
| JVM | `gust gradle build`, `gust mvn package`, `gust sbt compile` or the project's `./gradlew`, `./mvnw` or `./sbt` after `gust`. Expect a `pass` event. Read the build tool's logs for cache hits. |
| Swift Package Manager and Xcode | `gust swift build` or `gust xcodebuild` (local `pass` event, no Gust worker dispatch) |

For Rebrew, `--trace=json` reports delegation with `rebrew_delegate`. On the experimental worker route, check `rebrew_start` for concurrency and `rebrew_remote` or `rebrew_fallback` for the result. The [stock client](../../docs/cookbook/traditional.md#rebrew) confirms publication and reports declined offers as fallback. It needs fixed-clock unshare, compatible action workers and matching images. A successful build alone cannot prove placement.

For Go, check `remote` events for `go compile` and `go asm`. A warm Go cache can suppress both. Go owns cgo, links and any `GOCACHEPROG`. Explicit `-toolexec` and builds without `-trimpath` stay local.

Use `gust update --check` to inspect the latest release and `gust update` or `gust upgrade` to install it. Exit code 2 with `Not updated` means a development build is still installed. Only replace it with the printed `gust update --version TAG` command if the user wants the release.

For a Linux user install, `gust uninstall --dry-run --json` verifies the running `~/.local/bin/gust` and reports `path`, `dry_run` and `removed`. Only use `gust uninstall --yes` for explicitly authorized removal. It preserves caches, configuration, skills, sessions and worker files. Use the package manager for packaged installations.

Only opt into a different native linker when requested. `GUST_LINKER=auto` probes mold, LLD and Wild. In `--trace=json`, check `linker` events for `reason` equal to `selected` and verify no retry to `default` followed. A `preserve archive order` decision keeps the project linker. Reordering archives can change program behavior.

Bazel and Buck2 emit one `pass` event under `--trace=json`. Verify placement with the native tool. Its own remote configuration still applies under Gust's `--local` and `--no-cache`.

For MSBuild, the driver reports `local` for managed tools. Look for `remote` or `hit` on `gcc` actions from Unix tasks. MSVC and managed compilers have no worker route.

For GCC and G++, expect `local` with reason `GCC precompiled headers stay local` when Gust detects a PCH candidate. These compiles bypass Gust's cache even with forced remote routing.

`gust schema` emits every Gust option, result field, and error as JSON. With `--json`, failures print an error object containing a `hint` on the last line of stderr.

## See what happened

Emit JSON trace events on stderr (compiler diagnostics share stderr, so parse only lines starting with `{`):

```sh
gust --trace=json zig build 2> gust-trace.jsonl
```

| `event` | Meaning |
| --- | --- |
| `hit` | Restored from local cache |
| `local` | Compiled locally |
| `remote` | Handled by `worker` (`cached: true` = worker cache hit) |
| `retry` | Worker failed; compiling locally |
| `overtaken` | `worker` still held a job when the client finished it first |
| `script` | `build.zig` compiled (or restored if `cached: true`); excluded from totals |
| `unavailable` | `worker` failed to open; build continues without it |
| `pass` | Delegated to original compiler or build tool. Group by `command`, `reason` and the optional Zig graph artifact `name` |
| `cache` | Cache maintenance note in `reason` |
| `summary` | Build totals |

For portable Zig, `remote` with `cached=true` and `discovered=true` confirms a verified result found through the [directory](../../docs/designs/result-index.md). Check `worker` and zero `sent_bytes`. An ordinary worker submission can hit without `discovered`. In the [JSON summary](../../docs/contracts/cli.md), compare `result_lookups`, `result_fetches`, `result_misses` and `result_hits`. Count directory traffic separately with `directory_requests`, `directory_sent_bytes` and `directory_received_bytes`. A missing or damaged copy can trigger another fetch. Verify which worker returned the result.

Check `remote` events to confirm distribution. Local CPUs run first. Cargo overflows only with more jobs than client slots, as in `gust cargo build -j 32`. Direct Rust events report `command: "rustc"`. Without sccache or workers, eligible Linux x86-64 Cargo libraries can still report `hit` after a `local Rust cache miss`. Use `GUST_ROUTE=remote` to force remote placement and `--trace` to inspect wrapper selection.

In Zig summaries, `workers_requested: 0` confirms no worker reservation. A positive count includes cancelled or failed opens. Automatic Zig builds can wait up to one second before opening an SSH gateway for a short queue.

If workers supply few Zig results, read the [job fields](../../docs/contracts/cli.md) in `--trace=json`. `ready_jobs: 0` with low `schedule_ms` means Zig offered too little work. Many `overtaken` events mean the client repeated jobs that workers already held.

For a slow Zig worker job with `--trace=json`, compare `compile_ms` with `duration_ms` and look for the rest in `schedule_ms`, `connect_ms`, `stage_ms`, `queue_ms` and `receive_ms`. `spare_sent_bytes` and `spare_received_bytes` count small files sent ahead that the other side already had.

For Rust link timings with `--trace=json`, compare `compile_ms` against `send_ms`, `receive_ms`, `queue_ms` and `tool_setup_ms`. Inspect `wire_sent_bytes` / `wire_received_bytes` for action traffic. Setup counts the compiler runtime and selected sysroot files in `tool_sent_bytes` and `tool_wire_sent_bytes` (before and after framing and compression).

For opt-in local Rust links, `GUST_LINKER=auto` tries LLD first. Cargo freshness still applies. Check the final `linker` decision after Cargo exits. A retry or an unsupported selection uses the original linker.

With self-contained Rust LLD, `GUST_LINKER=auto` or `GUST_LINKER=lld` reports `Rust sysroot` before `selected` when the native GCC probe succeeds. A failed probe or a Clang-backed driver keeps the original command.

In Cargo `dev` and `test` builds, `local incremental state` means the client compiled this crate before and rustc redoes only the changed code inside it. `explicit incremental setting` means the user or project turned incremental compilation on. Both are expected, so leave them alone. Use the default route for edits. With `GUST_ROUTE=remote` a crate without state compiles in full on a worker after every edit.

For Rust, `procedural macro inputs require local rustc` means the consuming package may read undeclared inputs. Leave it local unless the user has verified its macro inputs and explicitly selected the package with `GUST_RUST_HERMETIC_PACKAGES`. Never forward the private environment to a worker.

Zig workers can compile stripped release-mode C objects for explicit x86-64 and AArch64 Linux musl targets. Host C dependencies, custom search paths and complex preprocessing remain local. With a built source checkout, use `scripts/headless.sh go run ./scripts/fleetcheck --c-objects` to verify the route offline.

On Linux, Zig C compilations can hit with a bare include macro that resolves to one quoted header. Changing which headers identify the same file invalidates a hit even when their bytes match. For repeated `local` events, inspect `reason` for a computed include, an ambiguous parent path, conflicting definitions or a macro in a header existence test.

For `command` equal to `translate-c`, expect a local translation or a client hit on Linux with Zig 0.17.1. Header translation remains on the client even when workers are enrolled.

Linux Zig executables linked to project shared libraries can show `local` followed by `hit`, even with workers enabled. Changing `-rpath` or the library's bytes invalidates the link. Use the [shared library checks](../../docs/cookbook/verification.md#shared-library-consumers) to verify this path.

`gust zig build` with `--watch`, `--webui`, `--fuzz` or `--listen` stays with Zig. Expect one `pass` event with `command: "build"` and no summary. With `-fincremental`, or `incremental = true` on a step in `build.zig`, expect one `pass` event per step.

Do not tell users that incremental compilation works on workers. A worker compiles the whole file, crate or program that changed. Only the client's compiler can reuse its state inside one. Check [what an edit recompiles](../../docs/contracts/languages.md#what-an-edit-recompiles) for each language.

Zig 0.17.1 can spend most of a first build compiling Maker before the first `script` event. On Linux x86-64 Gust can compile the installed Maker with Zig's self-hosted backend when the global object cache starts empty. Keep this setup separate from project action counts.

For Clang and Clang++ in Make, CMake or Ninja, check `command` equal to `clang`. Confirm `remote` and the worker name. Native CPU flags and driver configuration files keep jobs local. [Clang verification](../../docs/cookbook/traditional.md#clang-workers) compares native and AArch64 objects without executing foreign code.

## Use Sortie workers

Inspect enrolled workers first, or enroll sessions the user explicitly allocated. Any valid Sortie session name works:

```sh
gust workers list
gust workers check
gust workers set gust-1 gust-2
```

- `gust workers check` opens sessions kept idle for 10 minutes; run `gust workers disconnect` to close them.
- `gust workers set --ranges gust-01..gust-04` replaces enrollment with one inclusive numeric range. Use only when every member is allocated and trusted. Without `--ranges`, dots are literal. For intervals above 256, list reports `range` and check needs explicit names.
- Use `gust workers list --json` for kept sessions on the selected provider and gateway. Use `gust workers check --json` to connect. Both include the saved `rustc` path.
- Use `gust workers set --rustc=/abs/path/to/rustc NAME...` when the host compiler uses CPU instructions workers lack; `GUST_RUSTC` overrides for one build, and explicit Cargo settings take precedence.
- Cargo opens up to four Sortie connections per worker (sharing cache and compile capacity), closing at build end.
- Use only sessions the user allocated; never pick others from `sortie ls`, and never start, stop, or release machines during builds. When working on Gust itself, use only allocated `gust-*` sessions.
- Workers receive source inputs and return executable outputs run locally—enroll trusted machines only; use `gust --local` to keep source local.

## Check worker storage

Use `gust cache stats --worker gust-1 --json` with a saved worker name. Preview a budget with `gust cache prune --worker gust-1 --max-size 10G --dry-run --json`. Check `worker`, `dry_run` and `removed_bytes`. Only omit `--dry-run` for an authorized eviction. After an interrupted request, inspect usage before retrying. `clear` and `verify` apply only to the client. An absent local cache reports zero `removed_bytes` or `damaged` without creating it.

## When something goes wrong

Turborepo replays task logs on a whole-task hit. Use `gust --trace=json turbo run build --cache=local:w` to run the task again and check live `gcc` events for native object hits and local links.

1. Run `gust doctor --json` and follow `fix` for any `status: "problem"` check.
   With `GUST_LINKER` enabled, read each `linker.*` detail for driver-specific results. A pass with GCC does not guarantee that Clang passed.
2. Rerun with `--trace` and inspect the reason.
3. Rerun with `--no-cache`; if that fails, fix the project or toolchain.
4. Run `gust workers check` if remote work is missing.

`pass` and `retry` events are not build failures. Never modify `build.zig`, Makefiles, or compiler flags to accommodate Gust.

See [docs/INDEX.md](../../docs/INDEX.md), [troubleshooting.md](../../docs/cookbook/troubleshooting.md), and [contracts/cli.md](../../docs/contracts/cli.md).
