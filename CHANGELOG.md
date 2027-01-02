# Changelog

## Unreleased

### Added

- `make rebuildcheck` proves that C, C++, Go, Swift, Java, Kotlin, Scala, C#, C3 and Hare [recompile the same files or packages after an edit](docs/cookbook/verification.md#selective-rebuilds-in-every-language) with and without `gust`. C, C++, Go, Hare and C3 objects are also checked on a simulated worker.

### Changed

- On Linux, more Zig projects with C code are restored after a clean build, for example mbedTLS, zstd and libpng. Gust now understands [includes through a macro](docs/designs/zig-c-code.md#include-macros-with-several-or-no-definitions) that is undefined, has several definitions or uses angle brackets, `__has_include` under another name, and conditions that paste names with `##`. It watches every header such code could name. Existing Linux C and system-library cache entries rebuild once.
- Small worker jobs now wait for [one network round trip](docs/designs/hot-path.md#round-trips-per-job) where they needed up to three. Small source files travel with the request and small outputs with the answer, still checked by digest. `spare_sent_bytes` and `spare_received_bytes` in `remote` events count files the other side already had.
- Zig `remote` events in JSON traces now report connection, queue, staging, compile and transfer times.

### Fixed

- Large files in a Rust package with macros no longer keep it off the workers. For a package in `GUST_RUST_HERMETIC_PACKAGES`, Gust hashed and sent every file, and more than 8 GiB kept the crate on your computer. A worker now gets [the contents of large files only if a macro opens one](docs/cookbook/traditional.md#procedural-macro-inputs). Packages with more than 1 MiB of files that rustc does not report compile once with new cache keys. File names with spaces no longer keep such a package local either.
- When a Rust crate compiles on your computer because its inputs exceed 8 GiB or 100,000 files, the trace says so and names the largest folder. Gust finds out before it hashes the files. The reasons used to be `invalid Rust action` and `unsupported file`.
- The README now shows how to check the installed version, update and uninstall. Pull requests and releases [run its commands](docs/cookbook/verification.md#follow-the-readme-as-a-new-user) in an empty home directory.
- The agent skill is a third of its former length. Notes for single build tools moved to [tools.md](skills/gust/tools.md).
- The [website](https://ywy50.github.io/gust/) matches the current version again. It now says which files never leave your computer, when Gust's results can differ from your own build, how scheduling works outside Zig and which version each measurement belongs to. The Rust guide said that you must keep crates with procedural macros local yourself. Gust has done that by default since 0.10.2.

## 0.10.4 - 2027-01-03

### Fixed

- Gust accepts [every valid Sortie session name](docs/contracts/configuration.md#worker-names) you list or enroll, such as `team-gust-1`. Until now a name had to begin with `gust-`. This also covers numbered ranges, gateways and distcc. Gust still uses only the sessions you name and never starts or stops one.
- Rust libraries can be reused when you build the same code in another folder. Give both folders one name with `--remap-path-prefix=FOLDER=/name`. Libraries from outside the checkout, such as registry dependencies, need no remap. Gust had included the folder in every Rust cache key, so a second checkout compiled everything again. A library that could contain the folder, for example through `env!("CARGO_MANIFEST_DIR")`, [still compiles again](docs/cookbook/traditional.md#the-same-code-in-another-folder). Existing results stay valid in their own folder.
- Zig projects with C code are restored after a clean build when they use generated headers in a subdirectory or [the installed headers of a linked library](docs/designs/zig-c-code.md#generated-headers). Gust took the new files for a concurrent edit and compiled these steps, and everything linked against them, on every clean build. Gust 0.10.1 restored them.
- `gust update` on a build you compiled yourself now starts with `Not updated` and prints [the command that installs the release](docs/cookbook/update.md#replace-a-development-build) on its own line. It used to say `keeping the development build`, which was easy to read as success. The exit code is still 2. When your version is newer than the release, it now says `Nothing to update`.

## 0.10.3 - 2027-01-03

### Fixed

- Cargo `dev` and `test` builds distributed to workers now give [the same files as plain Cargo](docs/cookbook/traditional.md#incremental-compilation). Workers used to compile your own crates without Cargo's incremental option, which changed the libraries and the program. Those crates rebuild once with new cache keys. Release builds keep their cache.
- Every setting that turns Cargo's incremental builds on now keeps the affected crates on your machine. Before, only `CARGO_INCREMENTAL=1` did. Crates your machine has already compiled incrementally stay there too, so an edit rebuilds only what changed.
- Test programs compile and link on workers. Cargo builds them with `--test`, which Gust did not accept, so `cargo test` compiled all of them on your machine. This covers unit tests, integration tests, tests with `harness = false` and `cargo check --tests`. [Tests always run on your machine](docs/guides/rust.md#limits), and Gust never stores their outcome. They can use hardening options such as `-C link-arg=-Wl,-z,relro,-z,now`, as can other linked programs. Any other linker argument keeps the link on your machine. Lint levels written without a space, such as `-Dwarnings`, no longer keep a crate local.

### Changed

- With sccache 0.20 or later, `gust cargo build` leaves your own crates incremental and lets sccache cache the others. Older versions still get `CARGO_INCREMENTAL=0`, and JSON traces now report it as a [`wrapper` event](docs/contracts/cli.md#rust-incremental-compilation). Rust events no longer have an `incremental_disabled` field.

## 0.10.2 - 2027-01-03

### Upgrade

- On Linux, Zig builds with C or system-library dependencies and GCC compiles rebuild once. The new entries record header dependencies that earlier releases missed. Pure Zig cache keys are unchanged.
- Gust refuses a worker file or cache directory that belongs to another user, and a worker file that group or others can write. Run `chmod go-w` on your own worker file if Gust rejects it after the update.
- Rust packages that load procedural macros compile on the client unless you [opt in](docs/cookbook/traditional.md#procedural-macro-inputs).

### Fixed

- Rust library crates use workers and the cache when `RUSTFLAGS` contains linker options such as `-C link-arg=-Wl,-z,relro,-z,now`. Cargo passes them to every crate, and Gust had kept every crate local because of them. Linked programs still stay on the client with these options.
- C code in Zig builds for macOS and Windows with debug information can store the paths of its objects. Gust [leaves those builds to Zig](docs/designs/zig-c-code.md#names-in-static-libraries), so no path of Gust's cache reaches an output. Version 0.10.1 was not affected.
- Direct Zig compiles for macOS and other Apple systems with `-femit-bin=PATH` match plain Zig. The signature of an Apple silicon program contains its filename, and Gust had signed the default name. A dynamic library contains the whole path as its install name, which Gust had replaced, so programs could fail to find it. Zig now compiles these alone, except programs that keep their default filename. It also compiles renamed static libraries alone with Zig 0.16, which labels their contents after the output.
- GCC compiles can use workers and Gust's object cache on Ubuntu 24.04. Gust did not accept `/usr/libexec/gcc`, where that release keeps `cc1` and `cc1plus`, so every C and C++ compile stayed local.
- Zig programs with hundreds of modules now use the cache and workers. From 30 KiB of arguments Zig passes the compiler command in a file, which Gust skipped without a trace event. A file that Zig did not write goes to Zig unchanged, with a `pass` event and its reason.
- Gust reads a worker file only when it is a regular file owned by the caller and not writable by group or others.
- Cache directories must be owned by the caller. Gust removes group and other access from the cache, `actions`, `blobs` and `tmp` directories.
- C, C++, Rust, Go and Zig compiles stay local when an input path names a credential file such as `id_rsa`, `id_ecdsa` or a `.ssh` directory, so those bytes are not sent to workers.
- Relay park and idle timeouts treat a negative second count as the floor instead of wrapping into a multi-century wait.
- Zig, Hare and C/C++ input rechecks include the executable bit, matching the recorded file identity.
- A relay silence timeout that races with the next client frame no longer panics by closing the same shutdown channel twice.
- Concurrent compiler traces no longer interleave on stderr.
- Zig compiles keep the caller's `TZ`, so `__DATE__` and `__TIME__` match plain Zig instead of UTC.
- `scripts/build.sh` pins `GOTOOLCHAIN` from `go.mod` and clears `GOFLAGS`, `GOFIPS140`, and `GOWORK`, so a local `make build` matches the release binary when those variables are set in the environment.
- C, C++ and Cosmopolitan compiles accept only the listed `-O` optimization flags. `-ObjC` and `-ObjC++` stay with the original compiler.
- After staging a native C or Rust worker toolchain, Gust rechecks the staged files and refuses a changed copy.
- Zig C compiles that finish on a worker without a local observe pass are no longer stored under empty dependency notes. Those notes made later Recall hits ignore source changes.
- Cache hits for C3 and Cosmopolitan compiles, and successful native links, now fail when compiler or linker output cannot be written. `gust workers clear` reports a keeper disconnect failure instead of treating it as success.
- Relay park and idle timeouts now cap the requested seconds before converting to a duration, so a huge value cannot wrap into a short delay.
- Cache size display now steps up a unit when one-decimal rounding would otherwise print `1024.0 KiB` for 1,048,575 bytes.
- Contributor docs now run `GUST_TEST_ZIG=zig make check`, matching CI. `make help` lists the daily targets, and the development guide shows how to run one test.
- C and C++ discovery now waits two seconds before trusting a whole-second file change time, so a write during the compiler scan cannot hide on a coarse clock.
- GCC compiles that expand `__TIME__` or `__DATE__` through token pasting now stay local, including `__TIMESTAMP__` when `SOURCE_DATE_EPOCH` is set. Those macros follow the local time zone, so a cached object could disagree with a later local compile.
- Relay keepalive waits now round a fractional `GUST_KEEPALIVE` up to the next whole second, so a session is not closed early.
- `make check` now prints files that `gofmt` would rewrite. Contributor docs name `make coverage` and `make pagescheck`, which pull requests run.
- Native x86-64 GNU/Linux Rust links with `GUST_LINKER=auto` or `lld` now [keep rustc's verified LLD prefix](docs/reports/rust-links.md#bundled-lld-through-gcc) even when PATH lacks a usable LLD.
- Rust packages loading procedural macros now compile locally by default. This prevents silent changes when a macro uses a private input. [Self-contained consumers](docs/cookbook/traditional.md#procedural-macro-inputs) can opt in and rebuild once with fresh keys.
- On Linux, Zig C builds now detect when two headers become links to one file or separate copies, even when their bytes match. Gust verifies leading `../` in header names and leaves ambiguous parent paths uncached. Existing Linux C, translation and system-library cache entries rebuild once.
- Cancelling a worker connection while its reply is already buffered no longer leaves a client without a transport. This fixes a panic when the build closes its worker pool.
- Cancelling a queued job just after worker assignment now releases the unused slot and clears its active count.
- Automatic routing stops starting connections when the entire pool lacks a usable worker binary, local provider or gateway login. Individual worker failures still try another machine.
- `gust workers list` distinguishes same-named workers on different provider commands, including those behind a shared SSH gateway.
- Before first use, local cache verification and cleanup now report zero damage or removable bytes. Previews retain `dry_run: true` and leave the directory absent.
- Opt-in C and C++ linking preserves the project linker when [archive order](docs/reports/linkers.md#archive-order) could change which definition runs or hide an undefined reference.
- GCC and G++ precompiled header consumers now run locally before cache lookup. A worker could previously compile the header text and return different object and dependency bytes. Gust ignores older GCC cache entries.

### Changed

- Traces now report [every Zig build that stays with Zig](docs/contracts/cli.md#zig-builds-without-the-cache), with the reason. `gust zig build -fincremental` reports each compile step. Text `pass` lines name the step.
- `make check` prints each skipped Go test, the skip count, and a skip line when Zig is missing for `zig fmt`. Pages freshness now treats worker wire, toolchain, slot and `scripts/build.sh` changes as view updates.
- `make check` now requires [`gofmt -s`](docs/cookbook/development.md#make-targets) on Go sources, including `examples`, and `zig fmt --check` on Zig sources when Zig is installed.
- `make check` now also runs `zig fmt --ast-check` on those Zig sources when Zig is installed. [`scripts/projectcheck/build.zig`](scripts/projectcheck/build.zig) stays out of the AST check because `SIZE` is substituted before Zig compiles the generated project.
- Zig can [find verified results on other workers](docs/guides/zig.md#will-the-next-build-go-back-to-worker-a) even with an empty client cache. Gust records successful transfers automatically, shares concurrent reads and checks the bytes again before use. JSON traces distinguish discovered copies from ordinary worker cache hits.
- Opt-in native C and C++ links sharing a Gust cache run one at a time when Linux reports [under 4 GiB of available memory](docs/designs/linking.md#memory-pressure-on-c-and-c-links). Driver flags and linker selection stay unchanged. If the private scheduling marker makes the original command too large to start, Gust releases the slot and retries without the marker.
- On Linux x86-64 with an empty Zig global object cache, Gust can build Zig 0.17.1's own Maker faster using Zig's self-hosted backend. Project flags and explicit runner choices are unchanged. [First-use checks](docs/cookbook/performance.md#measure-maker-without-a-project).
- On Linux x86-64 with a direct Zig compiler, Gust computes the native target report at compile time. This avoids building the helper's compiler runtime on first use. The original query remains available if the helper cannot compile or run.
- Gust sends the worker and compiler greetings while opening each stream. This removes two waits on gateway connections and one on direct connections. Jobs still wait for toolchain verification.
- Worker pools validate their private enrollment once. Opening another worker checks its name at the assigned position without scanning the fleet.
- Workers connecting together share one verified client copy of the Gust executable for future binary patches. Writing that copy now uses a bounded buffer.
- Zig toolchain checks overlap compiler reads with hashing and reuse verified compiler bytes when a build also needs the complete C library. Existing fingerprints and action keys remain valid.
- Cold Zig builds hash each staged compiler output once and compare its bytes with the original before publication. Linux can share data blocks with large, fully allocated outputs on filesystems that support copy-on-write clones. Existing cache entries remain valid.
- Automatic Zig builds give local slots up to one second to take a short queue before opening a cold SSH gateway. Zig traces now distinguish worker reservations from completed remote actions.
- Linux Zig builds with C or system-library dependencies rebuild once. Gust now ignores ordinary string constants during header discovery and checks for a shadowing header beside each use of a quoted include macro. Compilation misses use a fresh Zig local cache for C, C++ and assembly so that a new header takes effect even with the project's existing cache.

### Added

- [Bigger builds](https://ywy50.github.io/gust/?tab=sustained#measured-load) tracks elapsed time for plain Zig, pre-distribution Gust and the same versions with workers off and on. Inspect the five machines together or export CPU samples for each second.

- [How Gust works](https://ywy50.github.io/gust/?tab=architecture) follows two Zig object files into one executable. Switch between automatic, worker-first and client-only builds or edit one function to see what Gust reuses.
- [Costs and limits](https://ywy50.github.io/gust/?tab=caveats) brings together worker traffic, missed work, slower builds and tradeoffs from earlier releases.

- [Caching](https://ywy50.github.io/gust/?tab=routing) plays how Gust looks for a finished copy of one file, for example when a worker is offline or has deleted it. [Scheduling](https://ywy50.github.io/gust/?tab=scheduling) plays a whole build and shows which files your computer and the workers compile. [How to use Gust](https://ywy50.github.io/gust/?tab=languages) shows the project guide for Zig, C and C++, Rust, Go, Hare or C3. [Roadmap](https://ywy50.github.io/gust/?tab=roadmap) shows what comes next and how far along it is.

- [Bigger builds](https://ywy50.github.io/gust/?tab=sustained) shows the four-worker pilot, the 25% requirement, results from each machine and how often the client finished first. [Repeat the measurement](docs/designs/sustained-compilation.md#settings).

- Route eligible [preprocessed assembly in CMake](docs/reports/cpp-workers.md#cmake-assembly) to direct workers in new native Linux Ninja and Unix Makefiles trees.
- [`gust uninstall`](docs/contracts/cli.md#uninstall) previews the running Linux user installation. With `--yes` it removes only a verified `~/.local/bin/gust`, preserving settings, caches and worker state.
- `gust workers set --ranges gust-01..gust-04` enrolls a numeric interval without discovering sessions. Native worker pools resolve names on demand. Existing names with dots stay literal.
- Eligible stripped Zig C objects can use [project-local `-I` directories](docs/designs/zig-workers.md#project-include-directories) on workers. Gust verifies header selection again before restoring a hit or publishing a new object.

- Gust can cache and distribute Zig compilations with [plain strings joined by `++` in `@embedFile`](docs/designs/zig-workers.md#concatenated-embed-paths). Other computed paths stay with Zig. Existing action keys are unchanged.
- The README now follows [one distributed Zig compilation](README.md#how-distributed-compilation-works) through worker selection, cache checks, file transfer, verification and local recovery.
- `gust go build` can send eligible Go 1.27 packages with an existing `-trimpath` to Linux amd64 workers. Go keeps its cache, cgo and link. [Go packages](docs/cookbook/traditional.md#go-packages).
- `gust c3c` caches eligible [C3 freestanding programs and objects](docs/cookbook/traditional.md#c3). Portable compile-only actions can run on Bubblewrap workers.
- On Linux, Gust caches Zig executable links to project shared objects, including `-rpath` and versioned filenames. [Verification](docs/cookbook/verification.md#shared-library-consumers) covers loader paths, library edits and clean rebuilds.
- `gust upgrade` is an alias for [`gust update`](docs/cookbook/update.md).
- `gust bazel` and `gust buck2` preserve native executor and cache settings. [Verify offline C builds](docs/cookbook/traditional.md#bazel-and-buck2). Gust workers do not yet serve these clients' Remote Execution API.
- `gust swift` and `gust xcodebuild` run installed tools locally with original project arguments and SDK settings. [SwiftPM and Xcode](docs/cookbook/traditional.md#swift-package-manager-and-xcode).
- Prefix Gradle, Maven, sbt and their project launchers with Gust. A trace explains why these tools keep control of compilation and caching.
- `gust dotnet build`, `gust dotnet msbuild` and `gust msbuild` support eligible GCC actions from [Unix MSBuild tasks](docs/cookbook/traditional.md#msbuild). Managed compilation remains local.
- Run [Gentoo Portage](docs/cookbook/traditional.md#gentoo-portage) with `gust emerge`. Set `GUST_PORTAGE=ccache` to request Portage's native compiler aliases for one build.
- `gust turbo run` can cache eligible GCC compilations in [native Node tasks](docs/cookbook/traditional.md#turborepo) on Linux x86-64 and distribute them to enrolled workers. Turborepo retains its own task cache and strict environment.
- [`gust nix build`](docs/cookbook/traditional.md#nix) preserves Nix store and substitution policy. Use the declared Zig wrapper to reuse verified objects within one sandboxed build.
- [`gust hare build`](docs/cookbook/traditional.md#hare) caches eligible Hare 0.26.3 module and QBE outputs on Linux x86-64 and can send misses to workers. Assembly and linking stay local.
- Prefix [Autotools, Meson and SCons](docs/cookbook/traditional.md#autotools) with Gust. Configuration stays local. Named compiler actions can use existing wrappers and workers. `gust bitbake` delegates to BitBake. A [standalone native recipe](docs/cookbook/traditional.md#bitbake) makes Gust available inside a task.
- The experimental [Rebrew worker route](docs/cookbook/traditional.md#rebrew) can dispatch fixed-clock stock 6.195.0 unshare compiles from Verify and CMake to compatible action workers. [Synthetic checks](docs/reports/rebrew.md#stock-unshare-loopback) cover parallel compilation and native fallback.
- Opt into verified native GCC and Clang linker choices with [`GUST_LINKER`](docs/cookbook/traditional.md#native-links). Explicit project choices win and a failed accelerated link retries with the project driver.
- [`gust doctor`](docs/contracts/cli.md#installation-check) checks requested linkers with fresh native C and C++ probes and identifies the drivers that passed.
- Opt into [local Rust linker selection](docs/cookbook/traditional.md#local-rust-linker-selection) for native GNU/Linux x86-64 Cargo and rustc programs. Gust preserves custom linkers and checks runtime version requirements before publishing.
- Cache native C and C++ objects from [Fil-C 0.687](docs/cookbook/traditional.md#fil-c) on Linux x86-64 and distribute eligible compilations with the client's compiler, headers and runtime. Fil-C has its own cache identity.
- Linux x86-64 workers can compile eligible system Clang and Clang++ jobs, including explicit AArch64 Linux GNU targets. Gust verifies the driver plan, compiler, runtime and headers. [Worker checks](docs/cookbook/traditional.md#clang-workers).
- Linux x86-64 Cargo builds can [reuse verified nonincremental libraries](docs/cookbook/traditional.md#cargo-and-rustc) without sccache or enrolled workers, at any job count. Workers receive selected sysroot files with the compiler runtime and reuse them across matching crates. [Cargo checks](docs/cookbook/verification.md#two-thinlto-links) now measure memory during two ThinLTO links.
- `go run ./scripts/routebench --fresh-global` measures the first use of Zig with separate compiler caches for each route and round.
- A [native linker check](docs/reports/linkers.md) compares GCC and Clang links with LLD, mold and Wild and checks the resulting symbols and program behavior.
- Distribute eligible `aarch64-linux-gnu-gcc` actions to x86-64 workers with the client cross toolchain and headers. [Cross-compiler verification](docs/cookbook/traditional.md#workers-for-c-and-c).
- Distribute MIPS little-endian GCC and G++ and AArch64 G++ compilations with [target-specific binutils checks](docs/cookbook/traditional.md#workers-for-c-and-c).

## 0.10.1 - 2027-01-01

### Upgrade

- Zig actions using the Linux client C or system-library cache rebuild once to discard incomplete header dependencies. Pure Zig cache keys are unchanged.

### Added

- Distribute eligible stripped release-mode C and mixed Zig/C objects built for explicit x86-64 and AArch64 Linux musl targets. Gust verifies project headers and the worker's complete Zig library. Native C builds and host dependencies stay local.
- Linux clients can restore Zig 0.17.1 header translations during `gust zig build`. Gust checks the headers and their search order, including files that appeared since the previous build. Direct `zig translate-c` stays with Zig.
- Inspect one enrolled worker with `gust cache stats --worker NAME`. Preview a one-time limit with `gust cache prune --worker NAME --max-size 10G --dry-run`. Only the named worker uses the selected budget.
- `make zigsurvey` compares installed outputs and ranks the Zig compiler steps Gust delegates. The default uses a local example. The opt-in public suite covers Capstone, Gifsicle, Expat and libffi.
- `make coverage` runs the Go suite and handbook checks, then lists untested Go blocks in the current change. PR checks include the report.

### Changed

- Verified cache restores reuse bounded copy buffers and retain the existing integrity checks.
- `gust cache prune` now counts retained bytes during eviction. All cache maintenance commands reject symlinked action or blob directories before any removal. Cache commands reject `--workers` and `--via` to avoid cleaning the wrong store.

### Fixed

- Adding a header tested by `__has_include` inside a compound comparison now invalidates the cached result. Computed macro inputs that could conceal a header probe stay with Zig.
- Respect `CPATH` by passing the invocation to Zig. Isolate local portable C object misses so new project headers can shadow earlier bundled headers.

## 0.10.0 - 2027-01-01

### Upgrade

- Zig library actions rebuild once to discard old archive entries. Other Zig cache keys are unchanged.

### Added

- Run `make projectcheck` from the source tree to compare a generated multi-module project with plain Zig. It checks output bytes, cache invalidation, diagnostics and worker placement on Zig 0.16.0 and 0.17.1. Release rehearsal runs it against the packaged binary.
- On clean rebuilds Gust restored 68 of 70 compiler actions in the 64-program graph and 260 of 262 in the 256-program graph. The computed `@embedFile` path and the shared library consumer's `-rpath` still pass through to Zig.
- Use `gust --trace=json zig build` to see the artifact name alongside the reason when Gust delegates a named build step to Zig.

### Fixed

- Keep temporary worker paths out of Zig static archive member names so the generated libraries match the local builds byte for byte.

## 0.9.1 - 2027-01-01

### Upgrade

- GCC action keys move to v3. Previously cached GCC compilations will rebuild once. Zig cache keys are unchanged.

### Fixed

- Restore Kconfig host objects before comparing complete Linux kernel builds. The [kernel check](docs/reports/wire.md#kernel-build) also supports a separate live Sortie comparison.
- Clear inherited Rebrew compiler sockets for local, bypass and worker-off builds, including Make recipes and shell commands.

### Changed

- Use explicitly configured worker slots in Zig's automatic build job budget. Explicit `-j` settings still take precedence.
- Let eligible CMake builds schedule work for the configured worker pool when the build leaves parallelism at its default.
- Feed configured C and C++ worker slots from ordinary top-level Make builds that leave parallelism at its default.

- Keep GCC worker builds eligible when a standalone documentation comment illustrates an assembler include. Report input and output sizes for [kernel transfer checks](docs/reports/wire.md#kernel-build).

- Reuse up to 32 MiB of spare memory across worker transfers for file reads and delta reconstruction. See [full sender and receiver measurements](docs/reports/wire.md#bounded-buffer-reuse).
- Overlap independent verification work on large delta transfers while requiring both hashes to pass before publication. Use `wirebench --save-pairs` to reproduce [full transfer timings](docs/reports/wire.md#sender-and-receiver-together).
- Reuse a verified base index for sibling outputs and send up to 16 MiB of verified worker cache hits per request without a second disk read.
- Skip the delta index for localized edits and avoid whole-file compression when it cannot beat the patch. See [incremental output timings](docs/reports/wire.md#incremental-output-processing).
- Pass the experimental Rebrew worker socket to CMake builds for compatible compiler producers.
- Accept upstream Rebrew's draft compile-action protocol with bounded input snapshots, nonblocking worker selection and native fallback.

### Added

- Check [language and compiler support](docs/contracts/languages.md), including which actions can run on workers.
- Verify live kernel builds on Sortie. Four workers handled 2,974 actions on Linux 6.19 and all 3,043 objects matched plain GCC.
- Offer an experimental private compiler socket to compatible Rebrew builds using `GUST_REBREW=sortie`. Use matching Wine and MSVC installations on enrolled workers. Rebrew retains local compilation when an action or its result cannot be verified.

- Run installed Rebrew with [`gust rebrew`](docs/cookbook/traditional.md#rebrew), preserving its arguments, runner and sandbox.

## 0.9.0 - 2026-12-31

### Added

- GCC C/C++ worker compilation for `gust make`, `gust ninja`, and `gust cmake` on Linux x86-64 (no remote compiler required); [gRPC, OpenCV, and LLVM](docs/reports/cpp-workers.md) compiled remotely with 596/596 sampled objects matching local builds.
- Incremental wire transfers: small edits shrink traffic by [96–99.9%](docs/reports/wire.md), locally cached outputs are skipped, and worker binary upgrades transfer ~1/3 the bytes (first transfers gain little).
- [Cosmopolitan](https://github.com/jart/cosmopolitan) caching for `gust cosmocc`, `gust cosmoc++`, `make`, `ninja`, and `cmake`, storing/restoring x86-64 and Arm64 object halves together ([examples/cosmopolitan](examples/cosmopolitan)).
- Interactive wrapped shells (`gust bash`, `gust zsh`, `gust fish`) routing build tools through Gust while running other commands normally.
- Arch Linux package builds via [`gust makepkg`](docs/cookbook/traditional.md#arch-linux-packages).
- [Reproducible builds](docs/cookbook/reproducible-builds.md): `SOURCE_DATE_EPOCH` included in Zig cache keys and worker requests, `gust reprotest` integration, and bit-for-bit reproducible Gust release binaries across paths and time zones.
- `wire_sent_bytes` and `wire_received_bytes` fields in Zig JSON traces.
- `GUST_CPP_SCAN_JOBS` to bound concurrent C/C++ dependency scans.
- Make targets: `make input-check`, `make cosmocheck`, `make wirecheck`, and `make reprocheck`.

### Changed

- Zig cache keys changed for `SOURCE_DATE_EPOCH`, so 0.8.0 Zig entries are not reused.
- Omit intermediate LLVM `*_zcu.o` files beside linked Zig outputs.
- Allow CMake projects with optional `ccache` support (previously any compiler-launcher mention disabled Gust).

### Fixed

- Preserve outer workers in nested invocations (e.g., `gust make CC='gust cc'`).
- Prevent infinite recursion when `cc` on `PATH` wraps `gust cc`.
- Store local Ninja results even when Ninja deletes the depfile first.
- Keep `gust cargo build` on workers when invoked from `gust cargo run`.
- Apply user `umask` to restored cache files instead of world-readable permissions.

## 0.8.0 - 2026-12-31

### Added

- Cache Zig programs using C/C++/asm sources, libc, or system libraries on Linux clients, recording read headers/libraries and negative search paths; clean zstd-for-Zig rebuild dropped from 2.5 s to [0.13 s](docs/reports/zig-c-code.md).
- Cache locally compiled Rust libraries during worker builds (32-crate clean rebuild dropped from ~32 s to [0.8 s](docs/reports/rust-rebuilds.md)); proc-macro consumers excluded because macros can read undeclared files.
- Reuse kept worker sessions across Cargo and Zig builds.
- Link Rust binaries on workers from Debian/Ubuntu clients using GCC.
- `make ccodecheck` verifying C-code cache invalidation against syscall traces.

## 0.7.0 - 2026-12-31

### Added

- Multiplex concurrent Zig jobs per worker over one session (`GUST_WORKER_SLOTS`), bounding compiles by worker CPU capacity and deduplicating shared uploads; only the first job waits for session open.
- Pluggable providers via `GUST_PROVIDER` (`ssh` or [custom command](docs/cookbook/providers.md)); Sortie remains default.
- O(1) worker selection for arbitrary fleet sizes: unused machines cost nothing, failed opens fail over to the next worker, and busy SSH gateway rejections retry.
- Gateway [relay](docs/decisions/0005-relay.md) multiplexing all worker streams over one SSH connection and retaining idle workers (falls back to per-stream SSH if unable to run).
- Cargo worker compilation on Linux x86-64 (libraries, proc macros, build scripts, and [supported executables](docs/cookbook/traditional.md#cargo-and-rustc)), shipping the client's `rustc` once while Cargo runs build scripts locally.
- Cargo overflow routing when `-j` exceeds local CPUs (e.g., `gust cargo build -j 32`); workers receive jobs only after toolchain setup, and lower `-j` keeps `sccache` ([measurements](docs/reports/rust-routing.md)).
- `gust workers set --rustc` and `GUST_RUSTC` to select a portable `rustc` (Cargo settings take precedence); unsupported worker CPUs report once and fall back locally.
- Rust JSON trace breakdown (scan, connection, tool setup, queue, transfer, compile) and up to four concurrent Sortie transfer connections per worker.

### Changed

- Memoize `zig env`, native CPU, and build runner path on Linux until inputs change; parallelize toolchain checks (warm build graph [15.5→8.9 ms](docs/reports/startup.md), warm object 8.4→3.9 ms).
- Cache compiled `build.zig` on Linux with Zig 0.17 (clean example rebuild ~620→60 ms).
- Skip rewriting already-matching Zig outputs (warm 8-binary rebuild [60.8→10.3 ms](docs/reports/outputs.md)).
- Use reflinks for large cached outputs on supporting Linux filesystems (Btrfs, XFS); copy elsewhere.

### Fixed

- Reclaim worker processes and upload locks ~1 minute after an abrupt client kill.
- Allow clean SIGTERM shutdown while workers wait for a client.

## 0.6.0 - 2026-12-31

### Added

- `gust schema` JSON CLI description and structured `--json` errors with `kind`, `hint`, and retryability.
- Command typo suggestions, `--dry-run` for `gust cache prune`/`clear`, and `gust version --json`.
- One-command unauthenticated installer (`release-install.sh`) and `gust update` (`--check`, `--version`, `--from`, `--json`).
- Session reuse via keeper (repeated 4-worker check ~4.4→0.26 s), `GUST_KEEPALIVE`, `gust workers list`/`check --json`, and `gust workers disconnect`.
- Offline `gust doctor` with suggested fixes and JSON output.
- `gust cache` inspect, verify, LRU prune (safe during builds), and clear.
- `gust completion` (Bash, Zsh, Fish), `gust help <cmd>`, and `make install-skill`.
- Project handbook (brief, configuration, trust model, glossary, troubleshooting, development guide) with automated coverage tests.
- Rust compass example demonstrating `sccache` reuse.

### Changed

- Local-first Zig scheduling: workers connect in the background and handle overflow, and an idle client overtakes slow workers (24 debug programs [32.6→2.3 s](docs/reports/routing.md)); configure via `GUST_ROUTE=remote` and `GUST_LOCAL_JOBS`.
- Share Zig source reads, hashes, and scans across compilations in one build (300 shared files: 7.3→1.4 ms per action).
- AVX2 SIMD Zig scanner on x86-64 with lookup-table fallback (Zig stdlib [131→3 ms](docs/reports/scanner.md)).
- Memory/process limits and process-group cleanup in `scripts/headless.sh`.
- Milestone-based plan, designs, dated research, templates, incident report, and performance/Zig-version/docs cookbooks.
- Disabled project agent memory and enforced background execution for slow commands.
- Parallelized native CPU query with `zig env` (warm single-object ~11.4→8.6 ms in [paired runs](docs/reports/native.md)).
- Atomic `make install` refusing symlinks and directories.
- Skip compressing worker binary when workers already hold the matching digest; reverify on upload.
- Adopted Go 1.27.5, `make go-latest`, portable CPU baseline checks, and macOS 13 minimum checks.

## 0.5.0 - 2026-12-31

### Added

- Opt-in `GUST_DISTCC=sortie` running installed `distcc` over one-shot Sortie stdio streams with client `ccache`.
- Offline and live `distcc` verifier checking outputs, cache replay, and header invalidation.
- Reproducible Make/Cargo benchmarks, paired worker startup checks, and C++/Rust input experiments.
- Single-command `release-check.sh` testing staged packages against multiple Zig versions, installed caches, and optional live fleets.

## 0.4.0 - 2026-12-31

### Added

- Unified embedded Zig shim for Zig, C, C++, and Rust; Go selects installed `ccache`/`sccache`/`distcc` while preserving explicit wrappers.
- `gust ninja`, `gust cmake` (persistent launcher for absolute paths), and `gust rustc`.
- Offline `scripts/release-install.sh --from DIR TAG` with full checksum verification.

### Changed

- Pipeline compiler identity behind Sortie startup so cached workers validate immediately, saving one round trip.

### Fixed

- Respect nested build settings and skip automatic `sccache` for explicitly incremental Cargo builds.
- Handle project-relative Zig library/cache paths and spaces in cache paths.
- Discard remote replies when local inputs change mid-compile so Zig rebuilds current sources.

## 0.3.0 - 2026-12-30

### Added

- Automatic `ccache`/`distcc`/`sccache` wrapping for Make, Cargo, and C/C++ compilers (preserving explicit wrappers and passing through when unavailable).
- Headless checks for recursive Make, direct compiles, Cargo, and optional installed cache tools.
- Eight-way Go/Zig shim/coordinator/worker comparison verifying cache and output equivalence independently of timing.

### Changed

- Parallelize build runner prep, host CPU check, and toolchain verification.

## 0.2.0 - 2026-12-30

### Added

- Trusted Sortie Zig worker dispatch with toolchain verification, missing-input uploads, and local retry on failure.
- Filtered Zig library preflight excluding ineligible trees; reject undeclared compiler inputs.
- Respect repeated target flags and module boundaries; recheck inputs before storing.
- Recover from dead sessions or corrupted blobs; reuse connections and compression buffers.
- Unified headless fleet checks for simulated and real workers.
- Embedded native Zig shim with length-prefixed frames and delivery acknowledgments.

## 0.1.0 - 2026-12-30

### Added

- Headless verification by default with opt-in Gamescope headless mode.
- Four native release binaries and checksums from tagged, tested commits.
- Transparent Zig 0.17.1 and 0.16.0 build-graph caching (including cross-compilation, generated modules, and `@embedFile`) with verified restoration after clean.
- Local-only test/program execution and `gust --trace zig build`.
- Preserved Windows PDB/import libraries on direct builds, including renamed executables and DLLs.
