---
kind: cookbook
topic: C, C++ and Rust compiler wrappers
audience: users, operators, contributors
---

# Use existing compiler wrappers

Gust runs Make, Ninja, CMake, and Cargo locally: Go selects the backend once, and the embedded Zig shim handles compiler calls, restores `PATH`, and `exec`s the chosen tool (requires native C/C++/Rust compilers, no Zig install for release binaries). Installed tools keep their caches and settings. See [fleet.md](fleet.md) for Zig, [workers below](#workers-for-c-and-c), [distcc.md](distcc.md), and [delegation.md](../reports/delegation.md) for measurements.

## Go packages

Prefix a Go build that already uses `-trimpath` on Linux amd64. The flag changes source paths in archives and binaries, so Gust never adds it. A setting in `GOFLAGS` works too.

```sh
gust --trace go build -trimpath ./...
```

Go 1.27 keeps its build cache, any `GOCACHEPROG`, package order and `-p` parallelism. With enrolled workers, Gust can send eligible package cache misses to Bubblewrap on Linux amd64. The first job transfers the actual static compiler and assembler. Later jobs reuse verified tools and inputs. Imported archives, embedded files, assembly definitions and literal header includes travel with the corresponding package. Symlink inputs and assembly with ambiguous includes, block comments or continued macros stay local.

From the Gust repository, build the [Go example](../../examples/go) with assembly and embedded text.

```sh
gust --trace go build -trimpath -o bin/go-example ./examples/go
```

The default route fills local slots first. To check placement with `GUST_ROUTE=remote`, look for `remote` events with `command` equal to `go compile` or `go asm`. A warm Go cache can skip both. The standard library, cgo, links, other Go commands, explicit `-toolexec`, custom tool flags, compiler debugging settings (including `GODEBUG`) and untrimmed builds stay local. A tool diagnostic, changed input or unavailable worker also runs the original command locally. See [verification](development.md#go-package-workers).

## Bazel and Buck2

Use either client with the same startup flags, workspace, toolchain and target you would select directly. For Bazel, build the workspace's default targets with tracing.

```sh
gust --trace bazel build //...
```

For Buck2, let its own execution platform select the route.

```sh
gust --trace=json buck2 build //...
```

**Gust workers do not serve the Remote Execution API.** Both tools receive the original command and keep their own cache and execution policy. The trace records a single `pass` for the client. It omits arguments and endpoints. Check native logs to see which actions ran locally or remotely. Gust's `--local` and `--no-cache` leave the client's settings intact. Use native settings to constrain execution or downloads. [Protocol details](../research/reaching-machines.md#bazel-and-buck2-as-clients).

For a reproducible local check on Linux x86-64, install Bubblewrap with user namespaces, GCC, GNU time, jq, curl and zstd. This command fetches Bazel 7.6.1 and Buck2's 2027-01-01 Linux release into a temporary directory and checks their SHA-256 digests.

```sh
make nativeclientscheck NATIVECLIENTS_FLAGS=--pinned
```

If those binaries are already on `PATH`, run offline.

```sh
make nativeclientscheck
```

The [fixture](../../scripts/nativeclients/fixture.sh) runs plain and prefixed builds in an isolated network namespace with separate native output trees. It compares objects against direct GCC, checks unchanged output identity and header edits, and requires the same failure status and diagnostic from both routes. The Bazel fixture uses WORKSPACE mode without fetching repositories. Newer Bazel versions can require additional external rules.

## Rebrew

Prefix an installed Rebrew command with Gust.

```sh
gust rebrew --version
```

Rebrew retains control of its graph, CMake toolchain, warm sessions and selected Wine, Wibo or Zine runner. The default route delegates the whole invocation. Use `gust --trace rebrew …` to see the route.

Enable the experimental route for one invocation with `GUST_REBREW=sortie` or set `"rebrew": true` in the trusted [worker configuration](../contracts/configuration.md#worker-file). Rebrew still compiles locally when a request or worker result cannot be verified. Each enrolled worker needs a compatible executor, matching Wine and MSVC images, Python 3.15, a C compiler, `pkg-config`, json-c development files and working user namespaces.

**Stock Rebrew 6.195.0** can now offer eligible `unshare` compiles with the original project settings, including an existing CMake graph. Gust appends a private adapter to the child process's `PYTHONPATH`. It checks the installed module digests and uses Rebrew's admitted image and compiler arguments. Python isolation that ignores this path leaves execution local. Workers need the [upstream action executor](../reports/rebrew.md#upstream-action-loopback) with `rebrew toolchain execute-action` and support for `project_root` for CMake. A stock-only worker lacks that command.

Use the project's existing fixed `SOURCE_DATE_EPOCH` and prepared MSVC 6 SP5, SP5-PP or SP5-CRT Wine image. Only fresh compile-only objects and direct, unambiguous quoted project headers are eligible. Other runners, response files, nested or computed includes, existing destinations and unknown side effects stay local. Guest paths, including absolute project paths, are visible to trusted workers. Keep Wine checks on workers or CI, off developer desktops.

With those prerequisites, check an existing CMake build with JSON tracing.

```sh
GUST_REBREW=sortie gust --trace=json cmake --build build
```

For a Verify comparison, preserve local metadata and disable verdict promotion.

```sh
GUST_REBREW=sortie gust --trace=json rebrew verify --all-targets --no-promote --dry-run --no-cache --json
```

Check for `rebrew_start` and `rebrew_remote` per dispatched action. The stock client confirms publication. A decline, worker failure or unconfirmed result emits `rebrew_fallback`. Rebrew can satisfy a compile from its own cache. [The stock check](../reports/rebrew.md#stock-unshare-loopback) proves concurrent dispatch and local retry with synthetic executors.

**Earlier cooperative prototype**. The [worker setup and benchmark tools](../reports/rebrew.md#sortie-comparison-procedure) used a separate executor. That Verify experiment used the [Rebrew guest-root opt-in](https://github.com/maci0/rebrew/pull/151) in the project's existing `[compiler]` table to match sandbox path spellings without moving the checkout. Skip this setting with stock Rebrew.

```toml
[compiler]
execution_backend = "unshare"
gust_guest_root = true
```

Once the worker and project options are set, run the usual command.

```sh
gust rebrew verify --all-targets -j80
```

See the [Guild full-verify preflight and pinned CLI checks](../reports/rebrew.md) for scope, runner requirements and ancillary object measurements.

## C3

With the [static 0.8.7 Linux x86-64 release](../research/c3.md) on `PATH`, build the upstream [nolibc example](https://github.com/c3lang/c3c/tree/v0.8.7/resources/examples/nolibc) from its directory.

```sh
gust --trace c3c build
```

Gust caches one successful executable from this project shape or `compile` with explicit sources, `-o`, `--link-libc=no` and `--use-stdlib=no`. Project support starts with root `project.json`, one Linux x64 executable, generic CPU, built-in linker, output `.`, and both libc and stdlib disabled. Use explicit source paths, `src/**` or `./**`. Simple uncompressed source libraries in the current directory are keyed by manifest and code. Other compilers, unrecognized options, time builtins, scripts, host links and the bundled standard library pass through. Runs and tests always execute locally.

For a build already requesting one portable object, force a worker trial on enrolled machines. Run this in the same directory.

```sh
GUST_ROUTE=remote gust --trace=json c3c compile-only hello_world.c3 --emit-only hello_world --use-stdlib=no -g0 --threads 1 --x86cpu=baseline --linux-libc=gnu
```

The compiler still analyzes all supplied sources. This invocation requests `obj/linux-x64/hello_world.o`. A single module with `--single-module=yes -o name.o` is also eligible. Distribution requires the portability flags above, plain relative C3 sources, no library packages or prefix maps, and Bubblewrap on the Linux x86-64 worker. The worker receives the verified compiler on demand, inputs, compiler arguments and validated epoch. Check for `remote` and the worker name. `retry` means local fallback. A client `hit` needs no worker. `auto` keeps a single invocation local.

## Nix

Run an existing expression with its normal Nix arguments.

```sh
gust --trace=json nix build
```

The outer `pass` event means Nix controls the derivation, store, sandbox and substitutions. Gust leaves its arguments, builders and cache policy intact. Gust worker flags only control Gust processes. A host wrapper cannot add an undeclared compiler to a Nix sandbox.

For a project that declares Gust, import [the Zig command](../../nix/zig-builder.nix) with the Gust and Zig executable paths as Nix inputs. Add its `environment` to the builder environment and pass its `command` list followed by the original Zig arguments. [The standalone example](../../examples/nix/default.nix) stages sources and outputs in the build directory, checks two compiles for byte equality and publishes the selected object. The Gust cache stays private to that build. Adding the wrapper creates a new derivation. Both launchers preserve the output path for the same derivation.

On Linux x86-64, run the [isolated check](../../scripts/nix-check.sh) in the background as an ordinary user with Bubblewrap, user namespaces, jq, GNU time, binutils, tar, xz and the static Zig 0.17.1 distribution. It downloads the checksum-pinned Nix 2.36.1 binary archive with curl. Set `NIX_ARCHIVE` to an existing copy for offline use. No installed Nix or system store is needed.

```sh
make nixcheck
```

The check requires the sandbox, forbids sandbox fallback and disables substitutions in a disposable networkless namespace. It compares plain and declared Zig objects, checks the exact store references and NAR hashes, and verifies the inner `local` and `hit` events on a forced rebuild and after a source edit.

## Make and Ninja

```sh
gust --trace make -j4
gust --trace ninja -C build
```

Gust prepends temporary aliases for installed `cc`, `c++`, `gcc`, `g++`, `clang`, and `clang++` while preserving Make args, variables and recursive jobservers. GCC workers also alias the [supported cross drivers](#workers-for-c-and-c). Absolute compiler paths and other unaliased names bypass aliases. Plain `cmake` inside Make receives the original `PATH` so generated trees do not capture temporary aliases.

All six driver names also work directly after `gust`:

```sh
printf 'int answer(void) { return 42; }\n' | gust --trace cc -x c -c -o /dev/null -
```

## Autotools

Generate the build files first when working from an unconfigured checkout.

```sh
gust autoreconf -fi
```

Configure normally, then prefix Make to wrap the compiler commands in the generated files.

```sh
gust ./configure CC=gcc CXX=g++
gust --trace make -j4
```

An explicit path such as `gust ../src/configure` works for out-of-tree builds. Configuration and probes stay local with the original compiler and flags. A bare `configure` never searches the checkout. Keep the project's usual `--host` and compiler selections. The [worker restrictions](#workers-for-c-and-c) still apply.

## Meson

```sh
gust meson setup build
gust --trace meson compile -C build -j4
```

Gust leaves setup, machine files, tests and installation to Meson. Before `compile`, a bounded Ninja dry run checks whether the manifest needs regeneration. If so, Gust delegates the invocation with the original PATH so `find_program` can save durable paths. Explicit `reconfigure`, a custom `NINJA`, backend arguments and an inconclusive probe also delegate. In a current Ninja tree, named compiler calls can use Gust. Absolute paths bypass the aliases. Meson's own compiler launchers retain control.

## SCons

```sh
gust --trace scons -j4
```

SCons 4.4 and later can run a private environment hook for stock C and C++ object actions. It exposes one alias for a bare driver only when the action and launcher resolve it to the same compiler. It uses the existing native worker route or plain ccache. The hook leaves the project's construction variables, flags and search paths intact. It never copies the full launcher environment into a clean action. Custom builders, `env.Command` and objects with extra actions bypass the hook.

Existing `site_scons` directories, `SCONSFLAGS`, site or upward-search options and unrecognized options keep SCons in control. Ordinary targets, assignments, `-j`, `-Q`, `-s`, `-k` and one `-C` are supported. Absolute or compound driver commands, prefixed launchers and private driver directories keep their original route. Inspect `pass` reasons with `--trace=json`. Projects replacing the environment hook can bypass Gust entirely.

## BitBake

```sh
gust --trace bitbake --version
```

The outer command delegates to BitBake. BitBake filters the environment of each task, so a host alias cannot reliably wrap its compilers. Keep that filtering enabled.

The [standalone native recipe](../../examples/bitbake/recipes/gust-native.bb) stages a supplied Gust executable with a declared file checksum. The [class](../../examples/bitbake/classes/gust.bbclass) makes the compile task depend on that stage and provides `gust_runmake`. The [example recipe](../../examples/bitbake/recipes/example.bb) calls the helper explicitly and supplies an offline worker through task metadata. It always runs the compile task so BitBake stamps cannot mask a Gust cache miss. Keep the fixture's worker settings and stamp policy confined to the test.

With BitBake 2.16.0 on PATH, the `en_US.UTF-8` locale, GNU Make, GCC and Bubblewrap on Linux x86-64, verify a worker compile and a subsequent cache hit against plain Make. This tests a standalone BitBake build. OpenEmbedded layers, SDKs and target sysroots remain unverified.

```sh
make bitbakecheck
```

## Native links

Gust preserves the project linker by default. On Linux x86-64 or AArch64, opt into a local linker for eligible GCC and Clang executable or shared-library links. The linker must be installed on an absolute `PATH` entry. No worker needs it.

Try the first verified candidate in the order mold, LLD, Wild. Check the [linker trace](../contracts/cli.md) for the choice and any retry.

```sh
GUST_LINKER=auto gust --trace make -j4
```

For CMake 3.21+ with Ninja or Makefiles, opt in at initial configuration and at build time. CMake caches separate C and C++ linker launchers. Existing project or user settings take precedence.

```sh
GUST_LINKER=lld gust cmake -S . -B build-fast
GUST_LINKER=lld gust --trace cmake --build build-fast
```

CMake 3.27+ can request [linker-generated dependency files](https://cmake.org/cmake/help/latest/variable/CMAKE_LINK_DEPENDS_USE_LINKER.html). Gust keeps the original linker for `--dependency-file` because LLD and mold rewrote system paths and Wild converted relative input names to absolute paths in a GCC test. The trace reports `preserve linker dependency file`. Projects that use CMake's own dependency tracking can take the accelerated path.

Direct compiler commands and bare Make or Ninja driver calls use the same policy. `GUST_LINKER=default` or `--no-cache` preserves the original route. Setting `mold`, `lld` or `wild` requests that linker only. On eligible links, a missing candidate or failed C or C++ smoke probe gives a diagnostic and status 2. `auto` tries the next candidate and eventually keeps the project linker. Changing this setting does not force a build system to relink up-to-date outputs.

Explicit linker selections, driver wrappers, cross targets, LTO, linker scripts, stdin, unsupported options and non-link steps keep the project route. Gust checks direct ELF inputs and ordinary archives, including named libraries under `-L` or `LIBRARY_PATH`, for foreign objects and GCC or LLVM LTO sections. Thin archives stay with the project driver. Wild skips explicit libraries and repeated object paths. Mold skips `--gc-sections`. See [compatibility findings](../research/cpp-and-linkers.md#native-link-selection).

An archive before another input can change [which definition the program uses](../reports/linkers.md#archive-order). Gust keeps the project linker for this order, including groups and response files. An earlier `-l` counts as a possible archive unless an explicit `-L` selects a verified shared object. A single trailing archive and archives enclosed by `-Wl,--whole-archive` and `-Wl,--no-whole-archive` can still qualify. An unclosed whole-archive option keeps the original route.

If an attempted link fails, Gust retries the original driver once unless interrupted. A successful retry warns. If both fail, the original diagnostics and status win.

Use [`gust doctor`](../contracts/cli.md#installation-check) with the same setting to probe installed drivers independently of saved results. Compare the [measured native links](../reports/linkers.md#after-implicit-lto-checks) before adopting a preference. [Rust selection](#local-rust-linker-selection) uses a different order.

## Turborepo

With `turbo` on your search path, prefix the usual task command. Keep the workspace's package manager, task cache and environment settings.

```sh
gust --trace=json turbo run build
```

On Linux x86-64, `turbo run` and `turbo build` can use Gust's verified GCC object cache with or without workers. Use `--local` before `turbo` to keep compilation on the client. Enrolled workers can take eligible misses under the [usual compiler rules](#workers-for-c-and-c). Task concurrency and compiler concurrency are independent. Gust leaves both the task arguments and the environment mode unchanged.

Only compiler names resolved through `PATH` reach the [temporary aliases](../designs/cpp-workers.md#turborepo-native-tasks). Absolute compilers and explicit wrapper selections take precedence. Keep builds that persist compiler paths or hash the entire search path outside this route. A configured distcc route or ccache prefix, management commands and `--no-cache` pass through. JavaScript tasks, program execution and final links stay on the client.

Turborepo can replay a whole task, including its logs, without running any compiler. To inspect Gust's object cache separately, force task execution using the local write-only cache. Read `gcc` events on stderr for the actual object and link decisions.

```sh
gust --trace=json turbo run build --cache=local:w
```

### Verify a native addon

On Linux x86-64 install Node with headers under `/usr/include/node`, npm, GCC, G++, GNU time and Bubblewrap with user namespaces. The [fixture](../../scripts/cppcheck/turbo_test.go) runs without network or telemetry. It compares a Node-API addon with plain Turbo, loads the module, checks strict task filtering, local compiles, one simulated worker, whole-task and object hits, header edits, an outage and a compiler error.

The default check downloads the pinned Linux x86-64 Turbo 2.11.19 archive into a temporary directory and verifies SHA-256 before extraction.

```sh
make turbocheck
```

For offline use with the native Turbo binary on your search path, select it explicitly.

```sh
TURBO=turbo make turbocheck
```

## Shells

Wrap interactive or scripted shells (`sh`, `bash`, `zsh`, `dash`, `fish`, or any shell in `/etc/shells`):

```sh
gust bash
gust --trace zsh -c 'make -j4'
```

Prepends a temporary shim dir for only installed supported tools (or `GUST_ZIG` for `zig`), leaves other commands untouched, forwards args/streams/signals/exit codes, and cleans up on exit. Wrapped build tools strip that dir from child envs so nested builds and CMake do not depend on it. Use `--no-cache` to disable shims.

## CMake

Configure and build through Gust (CMake 3.17+; existing trees without a launcher need one reconfiguration):

```sh
gust cmake -S . -B build -G Ninja
gust --trace cmake --build build
```

Configuration supplies C/C++ compiler-launcher defaults persisting a cache-backed launcher beside Gust's shim (outside Gust, it invokes the original compiler directly; if the cache is deleted, reconfigure in a fresh build dir). Explicit launcher env vars/CLI args (even empty) and plain `set(CMAKE_C_COMPILER_LAUNCHER ...)` win. Gust scans top-level and literal local `.cmake` includes (capped at 64 files / 1 MiB; beyond that, sets launcher only if workers are enrolled) and respects cached launcher settings.

### Preprocessed assembly

For a project that lists `ASM` in its top-level `project()`, configure a **fresh** `-B` directory with direct workers enrolled. Use CMake 3.19 or newer on native Linux with Ninja or Unix Makefiles. The [assembly check](../reports/cpp-workers.md#cmake-assembly) verified GCC `.S` sources, compiler flags, header edits and the resulting linked program. Check `--trace=json` for a `remote` or `hit` event named after the source.

CMake's standard launcher property [excludes ASM](../research/cpp-and-linkers.md#cmake-assembly-rules). Gust stores a project-specific CMake include beside the launcher and prefixes the stock assembly object rule for system `cc`, `gcc` or `clang`. Links keep the project's normal commands. Existing trees, presets, toolchain files, custom rules, explicit launchers and unsupported targets retain their original assembly route.

Before adding its include, Gust checks local files loaded before `project()` for an existing project hook. This includes paths rooted at `CMAKE_SOURCE_DIR`. If a path cannot be inspected, Gust leaves the assembly rule alone and retains the normal C and C++ launcher selection.

## Gust inside Gust

Nested calls (`gust make CC='gust cc'`, `MAKE='gust make'`, recipes, `CC='gust cc' cmake`) inherit the outer build's workers, local slots, and sessions; inner `--local`/`--no-cache` apply only to that inner call. If an earlier `cc` (or other tool) on `PATH` points to Gust, Gust skips to the next executable; undetectable wrapper loops abort after 40 levels.

## Workers for C and C++

To verify one to four trusted, enrolled Sortie workers on Linux x86-64, install GCC, G++, Make and jq. Run this check in the background. It uses the saved worker file and overrides the route and slot counts for the fixture.

```sh
make build
scripts/headless.sh bash scripts/cppcheck/live.sh --live bin/gust
```

The check compares 24 objects and 24 dependency files with plain Make on each build. Default Make and a shell build after a header edit must use every worker. A clean replay must hit the client cache for every source. Output columns give the worker, action count, bytes sent and bytes received for the actions. The offline nested suite reports `SKIP` for three cases if ccache is missing.

On Linux x86-64, automatic cross aliases cover `gcc` and `g++` prefixed by `aarch64-linux-gnu-` or `mipsel-linux-gnu-`. The compiler must report the matching target. The tested layout uses drivers in `/usr/bin`, frontends in `/usr/lib/gcc`, and binutils in the corresponding target's `bin` directory under `/usr` or with the same prefix in `/usr/bin`. Unverified layouts such as `/usr/lib/gcc-cross`, bare assembler lookups and native CPU settings stay with the original compiler. Only AArch64 accepts `-Wa,-march=armv8.5-a`.

To compare 12 C and 12 C++ objects and their depfiles using an isolated local worker, install the matching cross drivers, binutils, Bubblewrap, GNU readelf, Make and jq. The fixture checks ELF class, byte order, machine, replay and header invalidation without running target code. Substitute `aarch64-linux-gnu` for a matching installation with target C headers. Use `--live-cross` in place of `--offline-cross` for enrolled workers.

```sh
make build
scripts/headless.sh bash scripts/cppcheck/live.sh --offline-cross bin/gust mipsel-linux-gnu
```

Check the installed compiler and header invalidation locally. The test-only setting `GUST_TEST_CROSS_GCC=1` makes a missing or unsupported compiler fail the check.

```sh
scripts/headless.sh env GUST_TEST_CROSS_GCC=1 go test -count=1 ./internal/cppcompile -run '^TestInstalledAArch64GCC$'
```

With enrolled workers, the cross variant compares 12 AArch64 objects and their depfiles with plain Make and applies the same worker and cache checks. See the [Linux Kbuild comparison](../reports/wire.md#aarch64-kernel-cross-build).

```sh
scripts/headless.sh bash scripts/cppcheck/live.sh --live-cross bin/gust
```

With [enrolled workers](sortie.md), `gust make`, `gust ninja`, `gust cmake`, and `gust makepkg` can compile GCC and Clang C/C++ jobs on Linux x86-64 workers with [Bubblewrap](https://github.com/containers/bubblewrap). Gust ships the client's compiler by content.

```sh
gust cmake -S . -B build -G Ninja
gust cmake --build build --parallel 48
```

Your machine compiles first and workers take the overflow. Ordinary top-level Make and supported CMake builds use the configured worker capacity when parallelism is left at its default. For other invocation styles, choose enough jobs for both the client and workers. `GUST_ROUTE=remote` offers every eligible job to workers first.

Kept local (with trace reason):
- links, archives, generated code, configure probes
- precompiled header creation and consumption with GCC, G++ and Clang
- profiling, coverage, plugins, `-save-temps`, and extra-file flags
- `__DATE__`/`__TIME__` without `SOURCE_DATE_EPOCH`, or `__TIMESTAMP__`, including names built by token pasting
- unenumerable inputs (`.incbin`/`.include`, complex `__has_include`)
- non-default GCC `PATH` assemblers and external Clang assemblers
- compiler overrides such as `GCC_EXEC_PREFIX` or `COMPILER_PATH`
- unverified targets, unknown flags such as `-ObjC`, localized diagnostics and assembly outside the [supported CMake route](#preprocessed-assembly)
- inputs whose path contains a credential name such as `.ssh`, `id_rsa` or `*.pem`

Eligible GCC compiles accept `-gsplit-dwarf` and `-gsplit-dwarf=split` and restore the `.dwo` file with the object. Clang accepts `-gsplit-dwarf`. Clang `-gsplit-dwarf=` forms stay local.

Worker failures fall back locally. Project-invoked `ccache` keeps its cache while Gust compiles misses. Configured `distcc` hosts or `CCACHE_PREFIX` disable this route. If a worker CPU lacks instructions used by the client's GCC binary, Gust warns once and compiles locally.

GCC can select a `.gch` file before the header text. Even a rejected candidate can affect diagnostics. Gust leaves these compiles to the client without looking up or recording an object. Expect `local` with reason `GCC precompiled headers stay local` when the scan detects a candidate. [Verify object, depfile and diagnostic parity](../reports/cpp-workers.md#gcc-precompiled-headers).

### Clang workers

Keep a project's existing Clang selection. With Linux x86-64 clients and workers, system `clang` and `clang++` can distribute single-source C, C++ and preprocessed assembly compiles. A standalone `gust clang` or `gust clang++` invocation normally fits one local slot and uses [wrapper selection](#c-and-c-backend-selection). With enrolled workers, `GUST_ROUTE=remote` also offers direct eligible compiles to workers.

Gust checks the driver's dry run in the worker sandbox, including its target, resource directory and system include paths. Native x86-64 and explicit x86-64 or AArch64 Linux GNU targets accept `--target=` or `-target` and project `--sysroot` settings. Clang configs, modules, native CPU flags, `-gsplit-dwarf=` forms and uncertain options stay local. Check `command` equal to `clang` in JSON traces for both drivers.

Linux Kbuild can repeat the same target. Its `-m16` assembly route requires `--target=x86_64-linux-gnu` and matching i386 code16 stages. The offline check compares a real-mode object with plain Clang and inspects its ELF machine.

Without `SOURCE_DATE_EPOCH`, Clang's private dependency scan treats clock expansion as an error, including token-pasted names. Suppressed diagnostics and `-Wp,-D` definitions cannot hide the tested clock uses. The original compile keeps all warning settings. Invalid epochs stay local.

Compare [the fixture](../reports/cpp-workers.md#clang-objects-and-dependency-files) against plain Make. It needs Clang, C++ system headers, Make, GNU time, readelf, jq and Bubblewrap. Run the offline variant first. It also needs CMake and Ninja, and checks split debug outputs, warnings, compiler errors, missing headers, unsupported options and worker loss.

```sh
make build
scripts/headless.sh bash scripts/cppcheck/clang.sh --offline bin/gust
```

The live variant requires one to four trusted, enrolled Sortie workers. It sends synthetic inputs and the verified compiler. Both variants compare 19 objects and depfiles before and after a header edit, require all workers to compile and check 19 client hits on replay. Columns show total actions, counts per worker, action wire bytes in both directions and outgoing toolchain bytes.

```sh
scripts/headless.sh bash scripts/cppcheck/clang.sh --live bin/gust
```

To exercise the sandbox in a Go coverage run, include the installed Clang++ fixture. It stages the compiler and its runtime in a temporary store.

```sh
GUST_TEST_CLANG=1 make coverage
```

## Swift Package Manager and Xcode

Use the selected Swift toolchain and normal package arguments.

```sh
gust --trace swift build
```

On macOS with Xcode installed, the same prefix forwards the original command.

```sh
gust --trace xcodebuild -list
```

Gust leaves `CC`, `CXX`, `SWIFT_EXEC`, `SWIFT_EXEC_MANIFEST`, `DEVELOPER_DIR` and `SDKROOT` in the caller's control. It adds no compiler launcher and contacts no workers. A JSON `pass` event names `swift` or `xcodebuild` and gives the reason. Missing commands return 127.

[SwiftPM can select Clang by absolute path](../research/swift.md). Its default Swift Build engine can request serialized diagnostics and generated response files alongside objects and depfiles. Gust delegates the whole graph, including plugins, tests, links and signing. Swift and Apple SDK worker support and a real Xcode comparison on macOS remain open.

Compare a [mixed Swift, C and C++ package](../../examples/swift/Package.swift) on Linux x86-64 with Swift 6.4.4 on `PATH` and system Clang at `/usr/bin/clang`. The [test](../../internal/app/swiftpm_test.go) selects both Swift Build and the deprecated native backend. It checks the compiler for each source, SHA-256 of generated artifacts, executable behavior and a failing header. It disables debug info on both sides for this comparison because [plain debug builds can differ](../reports/swift.md). Gust never adds this flag.

```sh
scripts/headless.sh env GUST_TEST_SWIFT="$(command -v swift)" go test -v -count=1 -run TestInstalledSwiftPM ./internal/app
```

## Arch Linux packages

```sh
gust makepkg -s
```

Preserves `makepkg` output, prompts, exit status, and settings, intercepting named compilers and CMake while deferring to `BUILDENV` `ccache`/`distcc`. Fakeroot steps (e.g., `package()`) and Rust crates stay local. (None of the [tested packages](../reports/cpp-workers.md) embed the temporary compiler path.)

## Gentoo Portage

Prefix an ordinary command. Portage retains control of dependency resolution, USE, compiler flags, binary packages, sandboxing and merge phases.

```sh
gust emerge --version
```

With the Gentoo ccache package installed, request its compiler aliases for one source build. This example builds a binary package without installing it and disables binary reuse for the build.

```sh
GUST_PORTAGE=ccache gust --trace emerge --buildpkgonly --usepkg=n --getbinpkg=n app-arch/zstd
```

The request appends `ccache` to the child `FEATURES` with normal environment precedence over profile defaults. Gust skips the addition for `--local`, `--no-cache`, missing ccache, explicit `CCACHE_DISABLE`, `CCACHE_PREFIX`, `CCACHE_PREFIX_CPP` or `DISTCC_HOSTS`, and for `FEATURES` containing `-*`, `-ccache`, `ccache`, `distcc` or `icecream`. Ordinary invocations retain the existing feature list. Portage still decides whether to enable the wrapper for each ebuild.

The `pass` event reports the request. Confirm hits with ccache's statistics in the configured cache directory. The [sandbox preload](../research/portage.md) keeps compiler actions local. Gust never removes it to reach workers.

From a source checkout on Linux x86-64, compare package contents in a private stage as an unprivileged user. Install Bubblewrap with user namespaces available, GNU time, curl, bsdtar and the normal build tools. The check downloads checksum-pinned Gentoo and ccache archives, uses about 2 GiB of temporary storage, disables networking inside the stage and never installs a package on the host.

```sh
make portagecheck
```

For offline runs set `PORTAGE_STAGE3` and `PORTAGE_CCACHE` to local copies of the [tested archives](../reports/portage.md). The same digests are required.

## C and C++ backend selection

Without workers (or below local CPU count), first matching row wins:

| Installed tools & settings | Automatic route |
| --- | --- |
| `ccache` + `distcc` (hosts or Sortie enabled) | `ccache` with `CCACHE_PREFIX=distcc` on misses |
| `ccache` | `ccache` (preserving existing `CCACHE_PREFIX`) |
| `distcc` (hosts or Sortie enabled) | `distcc` |
| `sccache` | `sccache` |
| None | Original compiler |

Explicit `CCACHE_PREFIX` (even empty) overrides automatic prefixing; explicit `CCACHE_DISABLE` skips auto-caching. Gust sets `CCACHE_PATH` from the original `PATH` when unset. Enroll only trusted `distcc` hosts with matching compilers; Gust never opens a `distccd` listener.

## Fil-C

After running the [Fil-C distribution's setup](https://fil-c.org/) in its own directory, add its drivers to this shell.

```sh
export PATH="$PWD/build/bin:$PATH"
```

In your project, use the original compiler command with a Gust prefix. The package's `clang` and `clang++` spellings also work.

```sh
gust --trace filcc -O2 -MD -c main.c -o main.o
```

For a Make project using Fil-C, keep its normal driver selection.

```sh
gust --trace=json make CC=filcc CXX=fil++ -j2
```

Gust recognizes the [0.687 Linux x86-64 musl archive](../research/filc.md). Use the unpacked `build/bin` directly. Eligible native C and C++ object compilations use the verified local store even without workers. With enrolled workers, Gust can transfer the compiler, runtime and selected headers by hash. A direct compile on a quiet client normally stays local. Look for `command` equal to `filc` and a `remote` event with the expected worker, or `hit` for replay.

Custom targets, sysroots, LTO, split DWARF, assembly, unrecognized packages and links run locally with the original driver. `--local` disables distribution. `--no-cache` bypasses reuse. Fil-C 0.687 can produce different machine code on repeated plain compilations of the same source. A cache hit restores the earlier bytes. See [reproducibility limits](reproducible-builds.md#known-upstream-compiler-limitations).

### Verify Fil-C

On Linux x86-64, obtain the official [Fil-C](https://github.com/pizlonator/fil-c/releases/tag/v0.687) and [zlib](https://zlib.net/) archives from the Gust checkout.

```sh
mkdir -p .scratch
curl -qfsSL --max-time 120 https://github.com/pizlonator/fil-c/releases/download/v0.687/filc-0.687-linux-x86_64.tar.xz -o .scratch/filc-0.687-linux-x86_64.tar.xz
curl -qfsSL --max-time 60 https://zlib.net/zlib-1.4.tar.gz -o .scratch/zlib-1.4.tar.gz
```

The check requires patchelf, Bubblewrap, jq, GNU time and binutils. It verifies SHA-256 before extracting into a temporary directory. Use `FILC_ARCHIVE` and `ZLIB_ARCHIVE` for existing copies. It sets up a local stand-in worker, checks the C and C++ aliases, compares diagnostics and bytes across header and runtime edits, simulates worker failure, and runs the [stock zlib static build and tests](../reports/filc.md#zlib-14-on-an-offline-worker).

```sh
make filccheck
```

To check placement on up to four explicitly allocated, enrolled `gust-*` workers, run the opt-in live check with the same archive. It prepares a temporary compiler and generated inputs in a neutral directory. The worker's tool cache stays intact. All 16 compilations must run across the enrolled list before and after a header edit, with byte-identical objects and dependency files. The intervening rebuild must hit the client 16 times.

```sh
scripts/headless.sh bash scripts/cppcheck/filc-live.sh --live bin/gust .scratch/filc-0.687-linux-x86_64.tar.xz
```

## MSBuild

Prefix your SDK build. To try the [mixed C# and C example](../../examples/msbuild) from this repository, use the installed SDK's local reference packs.

```sh
DOTNET_CLI_TELEMETRY_OPTOUT=1 gust --trace dotnet build examples/msbuild/Mixed.csproj
```

For an explicit MSBuild target through the SDK, keep the original verb and switches.

```sh
DOTNET_CLI_TELEMETRY_OPTOUT=1 gust --trace dotnet msbuild examples/msbuild/Mixed.csproj -restore -t:Build
```

`gust msbuild` requires a standalone `msbuild` executable on `PATH`. Gust preserves the executable, arguments, restore policy, project properties, parallelism and incremental target decisions. Other `dotnet` commands receive no automatic compiler aliases.

With [workers enrolled](sortie.md), the [native GCC route](#workers-for-c-and-c) can handle compile-only calls from Unix `Exec` tasks that resolve compiler names through the inherited `PATH`. Absolute compiler paths and tasks that replace the search path bypass those aliases. The usual `--local` and `--no-cache` switches leave compiler selection to the project. A lost worker triggers a local retry.

An initial `local` trace explains that MSBuild owns the graph and managed tools. Check individual `gcc` events for `remote`, `hit` or a `local` reason. An up-to-date target may produce no compiler events. Restore, C#, F#, Visual Basic, analyzers, compiler servers, linking and tests remain outside this worker route. Gust has no MSVC or Windows worker support for these builds.

## Cosmopolitan (`cosmocc`)

[Cosmopolitan](https://github.com/jart/cosmopolitan) fat `cosmocc -c` outputs both `foo.o` (x86_64) and `.aarch64/foo.o` (aarch64), and `cosmocc -M` undefines arch macros, so `ccache` breaks linking on hits. Gust caches all eight drivers (`cosmocc`, `cosmoc++`, `unknown-unknown-cosmo-cc/c++`, `x86_64-unknown-cosmo-cc/c++`, `aarch64-unknown-cosmo-cc/c++`) directly in its local cache (never routing through `ccache`), on CLI and inside Make/Ninja/CMake:

```sh
gust --trace cosmocc -O2 -c -o main.o main.c
gust --trace make -j4
```

Fat compiles probe x86_64 and aarch64 headers in parallel, fingerprint toolchain binaries, key on `MODE`, `COSMOS`, flags, and inputs, and restore both arch objects and `-MD`/`-MMD` depfiles together. Linking, non-compile modes, clock macros, and errors pass through. Try [examples/cosmopolitan](../../examples/cosmopolitan) or run `make cosmocheck`.

## Cargo and rustc

```sh
gust --trace cargo build
gust --trace cargo build -j 32
```

Cargo uses installed `sccache` locally, as does direct `gust rustc`. Without sccache, Linux x86-64 Cargo builds use Gust's verified cache for nonincremental libraries even without workers. Local links and macro consumers stay with rustc. To check reuse, run `gust --trace=json cargo build --release` twice with a clean target directory and look for `rustc` hits.

Gust sets `RUSTC_WRAPPER` to the shim's Rust entry point. Jobs overflow to Linux x86-64 Bubblewrap workers when `-j` exceeds client slots. `GUST_ROUTE=remote` forces remote attempts. See [routing measurements](../reports/rust-routing.md).

Gust fingerprints `rustc`, its runtime, and sysroot, uploading the runtime by hash once per worker. Dependency scans gather declared package/workspace/`OUT_DIR` files, externs, and sysroot files. Tune `GUST_RUST_SCAN_JOBS`, `GUST_RUST_LOCAL_JOBS`, and `GUST_RUST_LOCAL_PACKAGES` (for macros needing extra files or inherited env); build scripts run locally under Cargo.

Workers link supported executables, build scripts, and proc macros using the client's GNU driver, startup files, libraries, and linker (including hashed `rust-lld`/`gcc-ld` when bundled LLD is selected); Clang and unsupported links stay local while libraries still distribute. Local library compiles also cache ([rust-workers.md](../designs/rust-workers.md#results-from-the-client)), cutting 32-crate clean rebuilds to [0.8 s vs 32 s](../reports/rust-rebuilds.md).

Up to four on-demand Sortie connections per worker transfer files concurrently, sharing cache and [compile slots](../contracts/configuration.md#environment-variables). JSON `rustc` events log scan, queue, staging, compile, transfer, uncompressed (`sent_bytes`/`received_bytes`) and stream (`wire_sent_bytes`/`wire_received_bytes`) bytes, plus `connect_ms`, `tool_setup_ms`, `tool_sent_bytes` and `tool_wire_sent_bytes`. Setup includes the runtime and selected sysroot files. A warm runtime can still need new standard libraries. Illegal-instruction failures warn once and fall back locally ([troubleshooting](troubleshooting.md#a-rust-worker-cpu-lacks-an-instruction)).

With automatic sccache 0.20 or later, workspace crates stay incremental and sccache caches the others. Gust sets `SCCACHE_ALLOW_INCREMENTAL=1` unless you set it. With an older sccache, Gust sets `CARGO_INCREMENTAL=0` unless you configured incremental compilation, and [reports it](../contracts/cli.md#rust-incremental-compilation). `CARGO_INCREMENTAL=1` disables automatic sccache because 0.19.0 fails version probes. Existing `RUSTC_WRAPPER` (even empty), `--config`, `-C`, config includes, unreadable configs, and config-level `CARGO_INCREMENTAL` overrides leave Cargo in control. Select `sccache` explicitly with `RUSTC_WRAPPER=sccache gust cargo build`.

```mermaid
flowchart LR
    accTitle: How Gust selects a Cargo compiler route
    accDescr: Gust preserves explicit wrappers. Eligible overflow builds use native Rust workers. Local builds can use installed sccache or Gust's local Rust cache on Linux x86-64.
    Cargo([gust cargo build]) --> Route{Select route}
    Route -->|Explicit wrapper| Project[Cargo uses project wrapper]
    Route -->|Eligible worker route| Worker[Gust Rust cache and workers]
    Route -->|Automatic local route| Cache{Eligible installed sccache?}
    Cache -->|Yes| Sccache[sccache invokes rustc on misses]
    Cache -->|No| Local[Eligible Gust local cache or plain rustc]

    classDef control fill:#e0f2fe,stroke:#0369a1,color:#0c4a6e,stroke-width:2px;
    classDef verified fill:#ccfbf1,stroke:#0f766e,color:#134e4a,stroke-width:2px;
    classDef worker fill:#ffedd5,stroke:#b45309,color:#78350f,stroke-width:2px;
    class Cargo,Route,Project,Local control;
    class Cache,Sccache verified;
    class Worker worker;
```

### Incremental compilation

Cargo compiles your workspace's crates incrementally in `dev` and `test` builds: after an edit, rustc redoes only the changed code inside a crate. [This works on your machine only](../contracts/languages.md#what-an-edit-recompiles). A worker compiles the whole crate. A distributed build gives the same files as plain Cargo, and you need no setting.

| Crate | Where it compiles |
| --- | --- |
| Never built in this target directory, or built only by a worker or from the cache | Cache, client or worker, like any other crate |
| Built on the client before, so it has incremental state | Client, and only the changed code |
| Any crate after `CARGO_INCREMENTAL=1`, `CARGO_BUILD_INCREMENTAL=true`, `CARGO_PROFILE_DEV_INCREMENTAL=true`, `build.incremental = true` or `profile.dev.incremental = true` | Client, in the profiles the setting covers |
| Any crate after one of these settings turned incremental compilation off | Cache, client or worker, without incremental state |

**The first edit after a distributed build can take longer than with plain Cargo.** The worker's incremental state stays on the worker and is deleted, so the edited crate compiles in full once. An idle client does this itself and keeps the state for later edits. With `GUST_ROUTE=remote` such a crate goes to a worker every time. Use the default route while you edit.

A setting for `release` leaves `dev` builds distributed, and the reverse. With `--config`, Gust leaves the whole build to Cargo. Look for `local incremental state` or `explicit incremental setting` [in the trace](../contracts/cli.md#rust-incremental-compilation) to see why a crate stayed on the client. The [design](../designs/incremental-builds.md#6-rust-incremental-compilation) has the exact rules.

### The same code in another folder

rustc writes the folder of your sources into every library. Tell it to write a fixed name instead, and two checkouts can share results from your computer's Gust cache. Run this in each checkout:

```sh
RUSTFLAGS="--remap-path-prefix=$PWD=/name" gust cargo build --release
```

| Crate | Second checkout |
| --- | --- |
| Library in the checkout, with the remap above | `hit` |
| Library in the checkout, without a remap | Compiles. Its library contains the folder |
| Library outside the checkout, such as a dependency from a registry | `hit`, with or without a remap |
| Library that reads `env!("CARGO_MANIFEST_DIR")` or `env!("OUT_DIR")`, also for `include!` | Compiles. These values name the folder |
| Library that depends on one whose contents differ between the folders | Compiles |
| Program, test, build script or procedural macro | Compiles |
| Crate that loads a procedural macro | Compiles. The macro can read the folder |
| Crate that Cargo compiles incrementally, as in a normal `dev` build | Compiles. With incremental compilation, rustc writes random characters into the library |

Both checkouts need the same compiler, options, remaps in the same order and target names. A later remap for a folder above the checkout replaces the name, so nothing is shared. A build in the same folder uses the cache as before. Every hit equals what rustc would have written in the current folder, including dependency files and messages. The [design](../designs/rust-workers.md#results-in-another-folder) lists the exact conditions.

### Procedural macro inputs

Rust procedural macros execute while compiling the package that uses them. They can read files and environment variables that the compiler never lists as dependencies. Missing a private value can produce a different, successful program. Gust therefore leaves these consumers with local rustc and skips Gust cache reuse, even with `GUST_ROUTE=remote`. Building the macro library itself can still use a worker.

Use `GUST_RUST_HERMETIC_PACKAGES` only when every macro loaded by the named **consumer packages** uses only the staged package, declared dependencies and supported Cargo values. Set the exact package names in the environment that launches Gust. The setting applies to every matching package name, including other versions in the same build. Never opt in packages that need a private variable, an external file, the clock or another undisclosed input. Gust cannot verify this assertion for you.

The [workspace fixture](../reports/rust-rebuilds.md#private-macro-inputs) opts in its pure consumer and checks that withdrawing permission prevents reuse. `GUST_RUST_LOCAL_PACKAGES` always wins. The opt-in grants no additional access to the client environment.

**Large files beside the source cost nothing unless a macro opens them.** A worker gets the files that rustc reports and package files up to 1 MiB in total, smallest first. For each larger file it gets the name and the size. A macro can list these files, check that they exist and ask for their size.

| A macro in the package | What happens |
| --- | --- |
| Opens none of the larger files | They are neither hashed nor sent |
| Opens one of them | The worker stops. Gust sends every package file once and compiles again. The `remote` event names the file in `reason` |
| Opens one of them, and all inputs together exceed 8 GiB or 100,000 files | The crate compiles on your computer. The `reason` names the total, the limit and the largest folder |

Gust remembers that a macro opened a file. It then sends every file at once after each edit, until the package gains or loses a large file. The reason then says `a macro read FILE before`. Files that Git ignores and hidden files never reach the worker. The [design](../designs/rust-workers.md#package-files-that-macros-do-not-read) explains how the worker notices.

### Local Rust linker selection

On Linux x86-64 with native GNU Rust, request a verified local linker for an ordinary Cargo program or direct rustc binary build.

```sh
GUST_LINKER=auto gust --trace=json cargo build
```

`auto` tries LLD, mold and Wild in order. Rust 1.90 and later normally use LLD already. The [measured sample](../reports/rust-links.md) was fastest with Gust's default settings. Unset `GUST_LINKER` or use `default` to preserve the existing route.

When rustc supplies a [self-contained LLD prefix](../reports/rust-links.md#bundled-lld-through-gcc), `auto` and `lld` keep that prefix after verifying the native GCC driver and the bundled linker. Look for `Rust sysroot` before `selected`. A failed probe leaves the original driver command intact. This includes `cc` backed by Clang, which reports `bundled Rust LLD requires a native GCC driver`.

Changing the preference takes effect on the next actual link. Cargo resolves its configuration first. Explicit wrappers, `-Clinker`, link arguments, foreign targets, LTO, libraries and unsupported driver options bypass selection. Eligible binaries stay local even with workers enrolled. Only rustc sees the temporary driver directory in `PATH`. Keep the default if a program embeds that variable.

Look for a `linker` event with reason `selected` and check for a later retry. Gust reports these traces after the command, outside rustc diagnostics. Wild with external libraries stays on the project linker. A staged output with unverifiable runtime requirements retries the original driver, as does an unsuccessful candidate unless interrupted. A missing explicitly requested linker fails an eligible link through rustc.

### Try the Rust example

Build [examples/rust](../../examples/rust) twice with isolated `sccache` (tested on 0.19.0) and check `Cache hits (Rust)` > 0 on the second run:

```sh
(
    set -e
    cd examples/rust
    cache=$(mktemp -d)
    export SCCACHE_DIR="$cache/cache"
    export SCCACHE_SERVER_UDS="$cache/socket"
    sccache --start-server
    trap 'sccache --stop-server >/dev/null; rm -rf "$cache"' EXIT
    cargo clean --offline
    gust --trace cargo build --locked --offline
    sccache --show-stats
    cargo clean --offline
    gust --trace cargo build --locked --offline
    sccache --show-stats
    ./target/debug/north
)
```

## Hare

In a Hare project, prefix the normal build command to reuse verified module outputs and distribute eligible misses.

```sh
gust --trace hare build
```

Hare retains its cache, job count, flags, module search and build graph. A native cache hit starts no compiler, so no Gust action appears. On a clean build, check `harec` for each module's SSA and typedefs and `qbe` for assembly generation. `remote` identifies the worker, `hit` the client cache and `local` the reason for compiling here. To prefer enrolled workers for this build, set the route on the invocation.

```sh
GUST_ROUTE=remote gust --trace=json hare build -j4
```

The [verified route](../designs/hare.md) covers Linux x86-64, Hare and harec 0.26.3 and the QBE amd64 SysV backend. Workers need Bubblewrap. Gust preserves explicit `HAREC`, `QBE`, `HARECFLAGS` and `QBEFLAGS` by passing the build through. Unknown compiler flags, unverified producers, cross targets and worker failures use the original tools. Source paths return in debug directives on the client. The [assembler needs the local directory and auxiliary files](../research/hare.md). Assembly, linking and other subcommands including `hare run` and `hare test` stay local.

See the [plain comparison and offline check](../reports/hare.md) for measured costs and reproduction steps.

## JVM builds

Use the project's usual launcher. This Gradle command selects a checked-in wrapper.

```sh
gust ./gradlew build
```

This Maven command selects the installed driver.

```sh
gust mvn package
```

For sbt, check delegation with a trace.

```sh
gust --trace=json sbt compile
```

`gust gradle`, `gust mvn` and `gust sbt` resolve the installed command on PATH. Only `./gradlew`, `./mvnw` and `./sbt` explicitly select a launcher in the project. Gust forwards arguments and streams, preserves the exit status and reports one `pass`. The JVM build tool owns its graph and [shared caches](../research/jvm-builds.md). Even with `GUST_ROUTE=remote`, Gust opens no worker. Gust flags such as `--local` and `--no-cache` leave the tool's own cache and network settings unchanged.

Use [the JVM check](development.md#jvm-build-checks) to verify shared cache behavior. Look for `compileJava FROM-CACHE` in Gradle and a cached build in Maven's Build Cache Extension. In sbt, check that `pullRemoteCache` extracted the compile artifact and the next `compile` ran no compiler. A test artifact can be restored independently.

## Keep builds local

`--local` skips automatic `distcc`/`sccache` (allowing local-only `ccache`); `--no-cache` skips automatic wrapping. Both preserve explicit user/project wrappers:

```sh
gust --local make
gust --no-cache cargo build
```

## Verify the integration

On Linux x86-64 with Bubblewrap, GCC, G++, Autoconf, Automake, Make, Meson, Ninja and SCons 4.4+, run the [offline compiler fixture](../../scripts/cppcheck/frontends_test.go). It compares C and C++ objects and the linked program byte for byte, checks worker placement, replay, edits, no-op builds, worker loss, compiler failures and a private SCons compiler path.

```sh
make buildtoolcheck
```

Offline recording-wrapper smoke tests (requires Make, Ninja, CMake, C/C++, Cargo, `rustc`; fails if any project invokes external `zig`):

```sh
make traditional-smoke
```

Build and test embedded Zig shim (Zig 0.17.1):

```sh
GUST_BUILD_SHIM=on make build
make shimcheck
scripts/traditional-smoke.sh --require-shim
```

Verify real `ccache`/`distcc`/`sccache` hits [headlessly](headless.md) (omit `--require-shim` to test shell/Go fallback paths):

```sh
scripts/traditional-smoke.sh --installed --require-shim
```
