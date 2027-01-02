---
kind: cookbook
topic: development
audience: contributors, agents
---

# Develop Gust

Read [the brief](../brief.md), run `make plan`, then build and test from the repo root (requires Go 1.27.5, Git, Make, Bash, Node.js; Zig 0.17.1 for embedded shim and compiler tests):

```sh
make build
GUST_TEST_ZIG=zig make check
```

Run one test or one package:

```sh
scripts/headless.sh go test ./docs -run '^TestHandbook$'
scripts/headless.sh env GUST_TEST_ZIG=zig go test ./internal/zig -run '^TestRealBuildRunner$'
```

## Code map

| Path | Responsibility |
| --- | --- |
| `cmd/gust` | Entry point, signals and version |
| `internal/app` | Command line, build coordination, traces and the shim's Go counterpart |
| `internal/zig` | Zig discovery, fingerprints, input scanning, action keys and compiler protocol |
| `internal/compiler` | ELF, library, sandbox and GCC response-file helpers shared by the native compilers |
| `internal/linker` | Native compiler checks, linker smoke probes and local fallback |
| `internal/cppcompile` | GCC, Clang and Fil-C options, input discovery, action keys and isolated worker execution |
| `internal/rustcompile` | Rust compiler identity, dependency scans, action keys and isolated worker execution |
| `internal/gocompile` | Go package action admission, portable manifests and isolated execution |
| `internal/harecompile` | Hare module imports, typedefs, portable SSA and assembly output validation |
| `internal/store` | Verified blobs, action records and safe output staging |
| `internal/fleet` | Worker enrollment, scheduling and Sortie transport |
| `internal/relay` | Many worker streams over one connection, and the relay that runs on a gateway |
| `internal/delta` | Deterministic pure-Go binary delta codec and base similarity matcher |
| `internal/worker` | Worker process, wire protocol and toolchain verification |
| `internal/traditional` | Make, CMake, Ninja, Cargo, [other build tools](traditional.md#autotools) and compiler wrapper selection |
| `internal/c3compile` | Static C3 compiler admission, complete input manifests and ELF output checks |
| `internal/rebrewcompile` | Private Rebrew compiler handoff, object validation and embedded stock client adapter |
| `internal/cosmo` | Cosmopolitan (`cosmocc` / `cosmocross`) driver parsing, two-leg dependency discovery and verified multi-output caching |
| `internal/repro` | `SOURCE_DATE_EPOCH` and `BUILD_PATH_PREFIX_MAP` as [reproducible-builds.org](https://reproducible-builds.org/) defines them |
| `internal/shim` | The universal Zig shim, its embedding and socket protocol |
| `internal/upgrade` | Verified self-update |
| `internal/report` | Structured errors, hints, exit codes |
| `internal/resultindex` | Worker result locations, paging and conditional removal of stale publications |
| `scripts` | Release tooling, benchmarks, end-to-end checks |
| `skills/gust` | Agent usage instructions |

See [architecture/build.md](../architecture/build.md) for the end-to-end build flow.

## Make targets

| Target | Purpose |
| --- | --- |
| `make help` | List the contributor targets |
| `make plan` | List open roadmap tasks |
| `make nixcheck` | [Build Zig objects through Nix](traditional.md#nix) with a pinned isolated store on Linux x86-64 |
| `make build` | Build `bin/gust` and reuse a [verified native shim](../reports/shim.md#building-gust-itself) on eligible development builds |
| `make install` | Build and install to `BINDIR` (default `~/.local/bin`) |
| `make install-skill` | Link agent skill into `SKILLDIR` (default `~/.agents/skills`) |
| `make test` | Run unit tests |
| `make coverage` | Run the Go suite and handbook checks and [show untested changes](verification.md#review-test-coverage) |
| `make check` | Check Go formatting (including `examples` and `gofmt -s`), Zig formatting and `zig fmt --ast-check` when Zig is on `PATH` (the `scripts/projectcheck/build.zig` template is excluded from AST check because `SIZE` is substituted later), modules, vet, race tests and documentation, including Pages examples when Node.js is available. Prefix with `GUST_TEST_ZIG=zig` to run the same Zig compiler tests as CI. The target prints each skipped Go test, the skip count, and a skip line when Zig, uv or Node.js is missing |
| `make pagescheck` | [Check the interactive pages](documentation.md#keep-github-pages-current) against Gust and changes from `BASE` (default `origin/main`). Requires Node.js and Go. |
| `make smoke` | Build the Zig example end to end |
| `make walkthrough` | [Follow the README and the agent skill](verification.md#follow-the-readme-as-a-new-user) in an empty home, and require a failure for broken pages. Requires Linux x86-64, `curl` and Zig 0.17.1 |
| `make nativeclientscheck` | [Verify Bazel and Buck2](traditional.md#bazel-and-buck2) with isolated, offline C actions using installed tools. Add `NATIVECLIENTS_FLAGS=--pinned` to fetch verified binaries |
| `make projectcheck` | [Compare generated Zig graphs](verification.md#generated-zig-projects), cache coverage and worker placement |
| `make zigsurvey` | [Rank uncached Zig steps](verification.md#survey-public-zig-projects) in the local example, a prepared project or pinned public packages |
| `make zigsurvey-public-coverage` | Combine offline tests with the instrumented [public survey](verification.md#survey-public-zig-projects). Downloads pinned packages, verifies shared link hits and reports Go coverage |
| `make fleetcheck` | Test distribution with simulated workers |
| `make wirecheck` | Verify Protocol v9 wire byte reduction across edits, siblings, replays and upgrades |
| `make turbocheck` | [Check a native npm workspace](traditional.md#turborepo) with a verified Turborepo download or a supplied Linux CLI |
| `make kernelwire` | Set `KERNEL_ARCHIVE` to a trusted Linux source tarball to compare [cold Linux worker traffic](../reports/wire.md#kernel-build) and plain build artifacts on Linux x86-64 |
| `scripts/headless.sh bash scripts/kernelwire/check.sh --kbuild gcc out bin/gust "$KERNEL_ARCHIVE"` | [Compare a kernel and module](../reports/wire.md#kernel-and-module-comparison), trace placement and verify a no-op rebuild. Also accepts `clang` and `in` |
| `scripts/headless.sh go run ./scripts/wirebench --save-pairs .scratch/wire-pairs` | Save real Zig outputs in a new directory for [full round-trip measurements](../reports/wire.md#sender-and-receiver-together) |
| `scripts/headless.sh go test ./internal/worker -run '^$' -bench WorkerTransfer -cpu 1` | Compare [framing, verified sends and delta reconstruction](../reports/wire.md#incremental-output-processing) |
| `make containercheck` | Build in two throwaway Docker containers. Needs a local image, by default `debian:stable-slim` |
| `make ccodecheck` | Test the cache for Zig programs with C code and system libraries |
| `make cosmocheck` | Test Cosmopolitan (`cosmocc`, `cosmoc++`, cross drivers, Make, Ninja and CMake) end to end |
| `make harecheck` | Compare Hare module outputs, binaries, worker placement, no-op, clean replay, edits, errors and worker outage. Set `HARE_PROJECT` to check an additional local project |
| `make c3check` | Verify the pinned C3 release, compare the public nolibc program and check object placement with an offline worker. Set `C3_PROJECT` to an existing nolibc directory and put static 0.8.7 on `PATH` to skip downloads. |
| `make filccheck` | Run the [Fil-C compiler and zlib checks](traditional.md#verify-fil-c) on Linux x86-64 with an isolated offline worker |
| `make portagecheck` | Compare [Gentoo source packages](traditional.md#gentoo-portage) with and without compiler caching inside a private amd64 stage |
| `make distcccheck` | Test distcc over a simulated Sortie connection |
| `make rebrew-stock-check` | Check stock Rebrew OCI and [parallel unshare dispatch](../reports/rebrew.md#stock-unshare-loopback) through CMake and Verify with a native cross compiler |
| `make traditional-smoke` | Test Make, Ninja, CMake and Cargo |
| `make buildtoolcheck` | Compare [Autotools, Meson and SCons builds](traditional.md#verify-the-integration) against plain GCC on an offline worker |
| `make bitbakecheck` | Stage Gust as a [BitBake native dependency](traditional.md#bitbake) and check worker placement, object parity and replay |
| `make rustcheck` | Compare a [Cargo workspace](verification.md#cargo-workspace) with plain builds, including worker placement, edit invalidation, errors, worker loss and reuse in another folder |
| `make shimcheck` | Test the embedded Zig shim |
| `make reprocheck` | Compare outputs across directories, time zones, workers and tools for [reproducible builds](reproducible-builds.md) |
| `make enginecheck` | Verify the comparison engines |
| `make engines` | Build the comparison engines |
| `make enginebench` | Time the Go and Zig component combinations |
| `make shimbench` | Time the compiler shim |
| `make input-check` | Reproduce the C++ and Rust input experiments |
| `make links` | Request every external link in the documentation |
| `make rebuildcheck` | [Compare selective rebuilds](verification.md#selective-rebuilds-in-every-language) with the plain tool in every supported language except Rust and Zig. Lists missing tools as not verified. Set `REBUILD_REQUIRE=all` to fail on them |
| `make rebuildtools` | Download pinned Gradle, Maven, sbt, C3, Hare and Swift into `.scratch/rebuild-tools` for `make rebuildcheck`. Installs nothing on the system |
| `make jvmcheck` | Measure [JVM shared caches](#jvm-build-checks) with real Gradle, Maven and sbt. Downloads build dependencies |
| `make go-latest` | Compare the pinned Go version with the official feed |
| `make clean` | Remove `bin` and `dist` |

## Which checks to run

| Change | Run |
| --- | --- |
| Any | `GUST_TEST_ZIG=zig make check`. Pull requests also run `make coverage` and `make pagescheck` |
| Zig discovery, planning, cache | `make smoke`, `make projectcheck` and `make ccodecheck` across [supported versions](verification.md) |
| Worker, transport, protocol | `make fleetcheck`, then [live check](fleet.md#check-enrolled-sortie-workers) |
| Shim | `GUST_BUILD_SHIM=on make build`, `make shimcheck`, `make enginecheck` |
| Make, CMake, Ninja, Cargo, wrappers | `make traditional-smoke` |
| Autotools, Meson, SCons | `make buildtoolcheck` |
| C/C++ workers | Offline `cppcheck` below and [Clang checks](traditional.md#clang-workers) |
| Cosmopolitan (`internal/cosmo`) | `make check`, `make shimcheck`, `make cosmocheck` |
| Hare | `make harecheck` on Linux x86-64 with Hare and harec 0.26.3, QBE 1.3, GNU binutils and time, Bubblewrap, jq and enabled user namespaces |
| `distcc` | `make distcccheck` |
| Performance | [Paired comparison](verification.md#compare-two-gust-revisions) |
| Release tooling | [Release rehearsal](../../RELEASES.md) |

Run the offline C and C++ worker check on Linux x86-64 with Bubblewrap, GCC, CMake, Ninja and Make. It builds one CMake project plainly and through a local stand-in worker, for both generators, and compares objects, libraries, the program and messages. It then repeats the build without the worker, edits and adds headers, and breaks a source. The nesting checks cover recursive builds, shell wrappers and `--local` inside and outside the shell. They compare objects against plain builds and check where compilation ran. `--part projects` or `--part nested` runs one half.

```sh
make build
scripts/headless.sh go run ./scripts/cppcheck --gust bin/gust
```

Offline Rust worker check (Linux x86-64 with Bubblewrap, native Rust, C toolchain, util-linux `script`): checks bytes, clean replay, edits, errors, worker loss, full local queue, terminal input, and interruption. Pass real compiler paths if `PATH` uses a dispatcher; add `-rustc-on-path` to verify enrolled-compiler selection, or `-native-link` (with GNU driver and system/bundled linker) to byte-compare a thin-LTO binary, build script, and proc macro (checks local build-script execution and macro loading on client and worker):

```sh
scripts/headless.sh go run ./scripts/rustcheck -gust bin/gust -rustc /usr/bin/rustc -cargo /usr/bin/cargo
```

## Go package workers

On Linux amd64 with Go 1.27, Bubblewrap and user namespaces, compare assembly-backed archives and linked programs against plain Go on a simulated worker. The offline test checks a read-only `GOCACHEPROG` and, with a C compiler, byte parity and local execution for cgo. It prints placement, cache state, wall time, CPU time, peak RSS and worker traffic. The [self-build](../reports/go-builds.md#building-gust-itself) compares all non-standard packages against `go list` on two isolated workers with empty and warm Go caches. The Go suite skips unsupported hosts and omits the self-build under `-short`.

```sh
scripts/headless.sh go test -count=1 -v ./scripts/gocheck
```

For a live comparison, select a single enrolled session so all three sequential package actions and their replays reach the same worker. Replace `gust-1` with the allocated name.

```sh
scripts/headless.sh go test -count=1 -v ./scripts/gocheck -args -live -workers=gust-1
```

## MSBuild

The [mixed SDK checker](../../scripts/msbuildcheck/msbuild_test.go) uses a simulated Linux amd64 worker, GCC, Bubblewrap and the installed .NET SDK. It isolates SDK homes, clears project package feeds, disables telemetry and node reuse and compares native and managed outputs. The Go suite runs it on supported hosts.

```sh
scripts/headless.sh go test -count=1 -v ./scripts/msbuildcheck
```

To verify a specific installed SDK, pass its exact version. The checker pins it inside the temporary project.

```sh
scripts/headless.sh go test -count=1 -v ./scripts/msbuildcheck -args -sdk=8.0.134
```

## Test settings

| Variable | Effect |
| --- | --- |
| `GUST_BUILD_SHIM` | `auto`, `on`, or `off` for embedding Zig shim |
| `GUST_HEADLESS_MEMORY`, `GUST_HEADLESS_TASKS` | [Headless resource limits](headless.md#resource-limits) |
| `GUST_TEST_CLONE_DIR` | Reflink-capable directory for clone tests |
| `GUST_TEST_POOL_PRESSURE` | Set to `1` for the [automatic allocation test](../reports/routing.md#automatic-allocation-with-a-full-client) through one million ready workers |
| `GUST_TEST_ZIG` | Zig binary for real compiler tests (skipped if unset) |
| `GUST_TEST_CLANG` | Set to `1` on Linux x86-64 with system Clang++ and Bubblewrap to stage the toolchain and byte-compare a sandboxed AArch64 compile |
| `GUST_TEST_SHIM` | Native shim binary under test |
| `GUST_TEST_RUSTC` | Real `rustc` for Rust wrapper tests |
| `GUST_TEST_FILC` | Absolute path to the Fil-C 0.687 musl `build/bin/filcc` for the installed compiler test |
| `GUST_TEST_SWIFT` | Absolute path to the Swift driver for [SwiftPM artifact comparisons](traditional.md#swift-package-manager-and-xcode) on Linux x86-64 |
| `GUST_TEST_UPDATE_FROM`, `GUST_TEST_UPDATE_TAG` | Release dir and tag for packaged update test |

## JVM build checks

Install a JDK and put `gradle`, `mvn` and `sbt` on PATH. The [fixtures](../../scripts/jvmcheck/testdata) target Java 17. Tested versions are OpenJDK 27.0.1.1, Gradle 9.9.4, Maven 3.9.16 and sbt 1.13.2. Maven and sbt download plugins and dependencies from Maven Central using temporary homes.

```sh
make jvmcheck
```

The [test](../../scripts/jvmcheck/jvm_test.go) primes dependencies, compares plain and Gust-prefixed builds with separate empty output caches, deletes outputs, restores, edits the source and checks a compiler error. Gradle and Maven use private loopback HTTP servers. sbt uses a temporary Maven repository. Inspect the log for time, CPU, peak RSS, HTTP payload bytes and sbt artifact size. A missing restore, extra compilation on a hit, changed class or JAR bytes or unexpected Gust route fails the check. Timings never determine success.

## Before you commit

1. Update owning docs, [CHANGELOG.md](../../CHANGELOG.md), and [plan.md](../roadmaps/plan.md).
2. Run applicable checks.
3. Stage explicit paths; leave unrelated work intact.
4. Write a concise commit message with no tool attribution.
5. Push, run `make plan`, and continue.
