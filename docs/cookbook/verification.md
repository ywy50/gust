---
kind: cookbook
topic: verification
audience: contributors
---

# Verify Gust

Run all checks [headlessly](headless.md); keep foreign binaries compile-only. Requires Go 1.27.5+, Git, Make, Bash, Node.js, `file`, and Zig 0.17.1:

```sh
GUST_TEST_ZIG=zig make check
make smoke
```

## Follow the README as a new user

Build a local release, then run the commands of the [README](../../README.md) and the [agent skill](../../skills/gust/SKILL.md) as the pages print them:

```sh
make walkthrough
```

[The walkthrough](../../scripts/walkthrough/main.go) reads the code blocks and inline `gust` commands from the pages. Each page starts with an empty home and a PATH of `/usr/bin`, `/bin`, Zig and stand-ins for `sortie`, `ssh` and `docker`. The real `curl` and installer reach a [local release double](../../scripts/walkthrough/double.go) through a proxy setting. Any other host is refused. The simulated workers run the real worker program.

It checks the installed version, program output after the first build, four hits after the second, a fresh compile on every simulated worker of each provider, `doctor`, the update check and uninstall. It also runs the [CLI Spec check](../research/cli-standards.md#cli-spec-03-check). At the end it compares the installed Gust, settings and skill in the real home with their state before the run, and looks for its own results in the real cache.

Every `gust` command on the pages has to match `gust schema`, including those that do not run. List the commands that do not run, with reasons:

```sh
go run ./scripts/walkthrough --list
```

To change a command, edit the page. Add an expectation to [pages.go](../../scripts/walkthrough/pages.go) when the result needs more than exit status 0.

Pull requests and release builds run the walkthrough on the packaged files. After publishing, a job with read access repeats it with the public installer, GitHub and the new release. Run it from a checkout of the latest release tag, because newer pages can name commands that the release lacks:

```sh
scripts/headless.sh go run ./scripts/walkthrough --published "v$(cat VERSION)"
```

On 2027-01-03 this passed with the published v0.10.4, for the README and the skill. It refused v0.10.1, which lacks the documented `gust upgrade` and `gust uninstall`. The automatic job first runs with the next release tag.

Not covered: macOS, Linux ARM64, real workers, and the replacement of an older version by `gust update`.

## Main checks

`make smoke` verifies clean rebuilds, 3/4 hits after editing one embedded file, local test execution, AArch64 cross-objects, local runs, and compiler errors. Also test Zig 0.16 (`zig16`) if installed:

```sh
scripts/headless.sh env GUST_TEST_ZIG=zig16 go test ./internal/zig
GUST_ZIG=zig16 make smoke
```

Verify C-code caching with header edits, library swaps and an optional `strace` cross-check. The fixture defines a quoted header in one directory and includes it from another. Both an earlier search result and a sibling of the including source must change the program. Editing a file named only in an ordinary string must hit. Computed includes must run locally twice. Zig 0.16 requires release mode on newer glibc.

```sh
make ccodecheck
scripts/headless.sh go run ./scripts/ccodecheck --zig zig16 --optimize ReleaseFast
scripts/headless.sh go run ./scripts/ccodecheck --target x86_64-linux-musl
```

Always check traces—correct outputs alone do not prove cache hits or remote placement.

The [retained-cache test](../../internal/app/cobject_test.go) seeds a Zig manifest, adds a sibling header and compares local and restored objects with fresh plain builds. It runs under `GUST_TEST_ZIG=zig make check`. Repeat with Zig 0.16.0 installed as `zig16`.

```sh
scripts/headless.sh env GUST_TEST_ZIG=zig16 go test ./internal/app -run '^TestRetainedCManifestShadow$' -count=1
```

Check [header identity](../../internal/app/cobject_test.go) with fresh Zig project caches and a retained Gust store. Each change between linked and separate headers must match fresh plain Zig, then replay from Gust. The `sub/../optional.h` existence test must compile locally each time. The `../optional.h` probe must detect a new search directory and hit on replay.

```sh
for compiler in zig zig16; do
    scripts/headless.sh env GUST_TEST_ZIG="$compiler" go test ./internal/app -run '^TestCHeaderIdentity$' -count=1 -v || exit 1
done
```

Check [long commands](../../internal/app/long_commands_test.go) with a generated program of 400 modules. The second clean build must be one `hit`. Altered, missing, foreign, symlinked and oddly quoted argument files must give the exit code and output of plain Zig and one `pass` event. Set `GUST_TEST_SHIM` to test the embedded shim and also require a compile on a simulated worker. Without it the Go fallback runs on the client only.

```sh
GUST_BUILD_SHIM=on make build
for compiler in zig zig16; do
    scripts/headless.sh env GUST_TEST_ZIG="$compiler" GUST_TEST_SHIM="$PWD/internal/shim/generated/linux_amd64" go test ./internal/app -run '^TestLongZigCommand$' -count=1 -v || exit 1
done
```

## Zig translation

On Linux, `GUST_TEST_ZIG=zig make check` runs the [translation fixture](../../internal/app/translate_test.go) with Zig 0.17.1 and the Go fallback shim. To check the embedded shim, point the same fixture at the built binary. It compares generated Zig bytes with plain builds, including header edits, a new shadowing file, an optional header, macros, target changes, unsupported options and compiler errors.

```sh
make build
scripts/headless.sh env GUST_TEST_ZIG=zig go test ./internal/app -run '^TestTranslationGraph$' -count=1 -translate-gust="$PWD/bin/gust"
```

For a paired benchmark, install the verified 0.10.0 binary in a temporary directory. The fixture adds 2,048 declarations and measures unchanged builds, clean rebuilds and header edits. It checks output bytes and the candidate route outside the timer.

```sh
baseline=$(mktemp -d)
scripts/headless.sh env BINDIR="$baseline" scripts/release-install.sh v0.10.0
scripts/headless.sh env GUST_TEST_ZIG=zig GOMAXPROCS=4 go test ./internal/app -run '^$' -bench '^BenchmarkTranslation$' -benchtime=12x -count=3 -translate-gust="$PWD/bin/gust" -translate-baseline="$baseline/gust"
```

## Shared library consumers

On Linux x86-64 the [generated project](#generated-zig-projects) links a program with `$ORIGIN/../lib`. The `library` phase edits the shared library. The consumer must relink locally, return the new value and hit in the `relinked` phase. The [planner tests](../../internal/zig/shared_object_test.go) also replace a versioned library under Zig's cache at the same size and modification time, remove it, restore it and check path order and unsafe inputs.

Compare [direct links](../../internal/app/shared_object_test.go) with plain Zig, including a changed SONAME under the same filename, ordered RUNPATH edits, mixed C links and delegation of a text linker script disguised as a versioned shared object. The run fixture puts a library where only Zig's global-cache executable can find it through `$ORIGIN`.

```sh
scripts/headless.sh env GUST_TEST_ZIG=zig go test ./internal/app -run '^TestSharedLink' -count=1
scripts/headless.sh env GUST_TEST_ZIG=zig16 go test ./internal/app -run '^TestSharedLink' -count=1
```

## Generated Zig projects

On Linux x86-64, run the [mixed graph](../designs/project-coverage.md) with plain Zig, local Gust and four simulated workers. The default is eight programs, seed 1 and four jobs. The checker fetches a generated local archive and runs the real worker protocol offline. It shares Zig's global tool cache and gives each run fresh project, Gust and simulated worker directories.

```sh
make projectcheck
```

The default clean rebuild must restore all 14 actions. In the `embed` phase a same-size edit to `café data.txt` must recompile the eight numbered programs and `computed`, whose [path joins two literals](../designs/zig-workers.md#concatenated-embed-paths). On the worker route, all nine must compile remotely. The five unaffected actions must hit.

Increase the number of programs and change concurrency to check larger builds.

```sh
make projectcheck PROJECTCHECK_FLAGS="--size 256 --jobs 16"
```

After building Gust, run both supported compilers at the two concurrency settings used for verification.

```sh
for compiler in zig zig16; do
    for jobs in 1 16; do
        scripts/headless.sh go run ./scripts/projectcheck --zig "$compiler" --jobs "$jobs" || exit 1
    done
done
```

To compare with trusted [enrolled Sortie workers](fleet.md#check-enrolled-sortie-workers), replace the simulated workers with the live fleet. Use `--workers` to select a comma-separated subset of one to four sessions. The check never starts or releases VMs.

```sh
scripts/headless.sh go run ./scripts/projectcheck --live --size 64 --seed 42 --jobs 16
```

Read the **clean** row for the client hit share after deleting Zig's outputs and cache. **PASS** in the table counts actions delegated to Zig. Below that row each affected artifact appears with its actual trace reason. **REMOTE** includes worker cache hits, marked with an asterisk in the placement list. A retry, a missing action or an unexpected route fails the check even if the programs still work.

Each row gives wall and CPU milliseconds, peak single-process RSS and block reads and writes in KiB on the client. These include local simulator processes and exclude live VM resource use. Times are informational. Run with `--keep` to inspect the generated files, `--local` to omit workers, `--gust` to select the binary or `--timeout` to change the 20-minute bound. Update the [phase expectations](../../scripts/projectcheck/phases.go) and [route checks](../../scripts/projectcheck/coverage.go) alongside intentional changes to coverage.

## Survey public Zig projects

On Linux x86-64 use Bubblewrap with user namespaces, GNU time at `/usr/bin/time`, and the Zig 0.17.1 distribution. The default checks the local example offline.

```sh
make zigsurvey
```

To reproduce the [public measurements](../reports/zig-survey.md), install Zig 0.16.0 as `zig16` alongside `zig`, plus `curl` and GNU tar. This opt-in command downloads four [pinned projects](../../scripts/zigsurvey/public.go), checks SHA-256 and Zig package hashes, then runs their builds without network access. It fails if a pin changes.

```sh
make zigsurvey ZIGSURVEY_FLAGS="--public --samples 3"
```

To verify the [shared link cache](#shared-library-consumers), add `--check-shared`. Each pinned Capstone, Gifsicle and Expat action must compile locally and hit after deletion. The [checker](../../scripts/zigsurvey/shared.go) requires all eight named actions, including the three libraries, and identical installed trees between cold and clean Gust builds. A changed RUNPATH fails this comparison even if independent plain builds varied.

```sh
make zigsurvey ZIGSURVEY_FLAGS="--public --samples 3 --check-shared"
```

After building Gust, use `--project` for a trusted source directory with dependencies already in `zig-pkg`. Build arguments go after `--`. The project must install files under `zig-out` and support read-only inputs. Top-level symlinks are refused. Keep secrets out of the source tree. The runner omits `.git`, `.scratch`, existing Zig outputs and host worker settings.

```sh
scripts/headless.sh go run ./scripts/zigsurvey --project examples/zig --zig zig16 --jobs 2 -- -Doptimize=ReleaseSmall
```

Use `--gust`, `--zig`, `--zig16` and `--timeout` to select executables and change the 15-minute limit. Each sample compares plain Zig, a new local Gust cache and a clean rebuild retaining only that Gust cache and Zig's global tool cache. A preliminary plain build provides an independent reference. Source files remain untouched. The checker compares installed file names, bytes, executable bits and link targets. The only exception is a [witnessed RUNPATH difference](../designs/project-coverage.md#public-project-survey) on specific public consumers.

Read `TIMED/TOTAL` to see which pass-throughs could be associated with a unique compiler duration. A dash means no attributable timing. The bounds sum Zig's reported steps across samples, which can overlap. The wall column measures each entire build. A local recompile appears separately. Tool failure, invalid trace or artifact mismatch exits nonzero. No timing threshold affects the result.

To measure the survey tool's own statement coverage, combine its offline tests and one instrumented public run. Use an unprivileged account for permission tests and a C compiler for the ELF and malformed symlink cases.

```sh
make zigsurvey-public-coverage
```

## Compare two Gust revisions

[scripts/compare-builds.py](../../scripts/compare-builds.py) (stdlib-only via `uv`) alternates baseline and candidate builds in isolated homes/caches across the 4-target example and a direct object, failing on unexpected misses/fallbacks (`--zig zig16` for 0.16.0; `--out FILE` for nanosecond timings; use [engines.md](../reports/engines.md) for per-role comparisons):

```sh
make build
scripts/headless.sh uv run --no-project scripts/compare-builds.py "$HOME/.local/bin/gust" bin/gust --samples 80
```

## Compare worker startup

Times `workers check` in alternating pairs against [enrolled sessions](sortie.md). The script validates the absolute config path, sends no project and sets `GUST_KEEPALIVE=off` in its isolated environment. Each sample opens fresh connections while keeping the compiler and worker caches from the warm-up.

```sh
scripts/headless.sh uv run --offline --no-project scripts/compare-builds.py "$HOME/.local/bin/gust" bin/gust --live-workers "$HOME/.config/gust/workers.json"
scripts/headless.sh uv run --offline --no-project scripts/compare-builds-test.py
```

## Verify future compiler inputs

Reproduce [C/C++](../reports/cpp-preprocessing.md) and [Rust](../reports/rust-inputs.md) input counterexamples locally on Linux x86-64 (GCC/G++/Clang/Clang++/`rustc`) before changing eligibility or keys:

```sh
make input-check
```

## Cargo workspace

On Linux x86-64 use a native Rust toolchain, GNU C driver and Bubblewrap with user namespaces. The default uses `/usr/bin/rustc` and Cargo beside it. Set `GUST_TEST_RUSTC` to another real compiler with the same layout. The local cache check hides sccache and uses no workers.

```sh
GUST_TEST_RUSTC=/usr/bin/rustc scripts/headless.sh go test ./internal/app -run '^TestCargoLocalReplay$' -count=1
```

Compare clean release builds of 16 libraries, a procedural macro and a program with plain Cargo. One isolated offline worker is the default. Each phase checks SHA-256, executable bits, program output and placement. The error case checks Cargo exit 101 and the rendered diagnostic. The last phase repairs the source and simulates a lost worker.

The controlled workspace grants permission for its pure macro consumer. The offline candidate also withdraws permission after a cache hit and compares two [private input values](../reports/rust-rebuilds.md#private-macro-inputs) against plain Cargo. Both consumer builds must stay local.

The command also compares [development builds](../../scripts/rustcheck/incremental_test.go) of a library, a program, tests, a build script and a procedural macro. It checks every output in the target directory except Cargo's own records, Cargo's messages, edits with and without local state, errors, a lost worker and each setting that turns incremental compilation on or off. It masks the [random characters](../research/incremental-builds.md#rust) in which two plain builds differ. At the end it interrupts a worker and looks for leftover incremental state in every store.

Then it builds the same code in [two folders with one cache](../../scripts/rustcheck/folders_test.go). Each build must equal plain Cargo in its own folder, including dependency files and messages. The 13 cases cover remap spellings, order, nesting, target names, debug information, a registry package and a worker. They name the crates that must be hits and those that [must compile again](traditional.md#the-same-code-in-another-folder). Set `GUST_TEST_RUSTC` to check another toolchain.

```sh
make rustcheck
```

[When a worker has held a crate for a minute](../designs/scheduling.md#c-c-rust-go-and-hare), an idle client compiles it too. Check both outcomes with the real delay, leftover processes included. This takes about three minutes:

```sh
make rustcheck RUSTCHECK_FLAGS="-rust-repeat"
```

Compare eight offline workers with independent stores. Allow several GiB of scratch disk. To compare another Gust executable add `-rust-baseline` and its absolute path to `RUSTCHECK_FLAGS`.

```sh
make rustcheck RUSTCHECK_FLAGS="-rust-workers=8 -rust-size=32"
```

On a system where rustc already uses the installed LLD, include [an edited library on a worker and the final link on the client](../reports/rust-links.md). The comparison requires one LLD selection, no linker retry and byte parity with plain Cargo. This option only uses the offline workers.

```sh
make rustcheck RUSTCHECK_FLAGS="-rust-size=2 -rust-local-link"
```

Use up to four trusted, already enrolled Sortie workers. Unset `GUST_WORKERS` first. This run never provisions or clears machines. The failure simulation remains offline.

```sh
make rustcheck RUSTCHECK_FLAGS="-rust-live"
```

The [workspace fixture](../../scripts/rustcheck/workspace_test.go) reports wall and CPU milliseconds, peak single-process RSS in KiB, block reads and writes, action wire bytes sent/received, setup payload/wire bytes sent and summed phase milliseconds. Simulated workers share the client's resource accounting. Timings have no pass threshold.

### Two ThinLTO links

Compare two native programs sharing 16 library crates, first with plain Cargo and then with two streams on one offline worker. Use a Linux host with readable procfs `children` and `smaps_rollup` files. This mode requires local simulation. `-rust-size` sets the number of libraries with 128 generated functions apiece.

```sh
make rustcheck RUSTCHECK_FLAGS="-rust-lto -rust-size=16"
```

The [test](../../scripts/rustcheck/lto_test.go) compares archive, metadata, dependency file and executable bytes, runs both binaries against independent expected values, and rejects cache hits, missing worker actions and local retries. The [sampler](../../scripts/rustcheck/link_memory_test.go) follows children of the launched command every 50 ms. It sums proportional set size (PSS) for linking rustc processes and their descendants. `peak_pss_kib` is the largest observed sum. `concurrent` is the largest observed number of simultaneous ThinLTO compilers. Every link must yield an observation. Timing and memory values never gate correctness.

## Selective rebuilds in every language

After an edit, your build tool compiles only the files or packages that need it. With `gust` it must compile exactly the same ones. This check proves it per language. It runs on every pull request. It does not test [incremental compilation](../contracts/languages.md#what-an-edit-recompiles), where a compiler redoes only part of a file or package.

Download the pinned Gradle, Maven, sbt, C3, Hare and Swift once. They go into `.scratch/rebuild-tools`, about 6 GB with their dependencies, and nothing is installed on the system. You need GCC, G++, Make, Ninja, CMake, Go, a JDK, the .NET SDK and Bubblewrap yourself.

```sh
make rebuildtools
```

Run every language.

```sh
make rebuildcheck
```

Each language has a small project with several source files. The [check](../../scripts/rebuildcheck/rebuild_test.go) builds it four times in a fresh copy: a first build, a second build without changes, one edit, and that edit undone. It does this with the plain tool, with `gust` and no workers, and with `gust` and one simulated worker where Gust can use workers.

After each step it compares three things with the plain tool:

- **What was compiled**, taken from the build tool's own messages. Kotlin and Scala do not print it, so the check looks at which class files were written again. Where Gust caches or distributes the compile, its trace must name each unit with the expected `local`, `remote` or `hit`. Where Gust leaves the build to the tool, the trace must say so once.
- **Exit code.**
- **Outputs and what the program prints.** Outputs are compared byte for byte. Hare is compared by what the program prints only, because Hare puts file modification times into its output names.

A missing tool gives a `SKIP` line with `NOT VERIFIED` and the tool's name. To fail instead, as the hosted build does, run this.

```sh
make rebuildcheck REBUILD_REQUIRE=all
```

### What is verified

All rows ran on Linux x86-64 on 2027-01-03. "Worker" is a simulated worker on the same machine. The hosted Ubuntu 24.04 build passed the same checks with GNU Make 4.3 and CMake 3.31.6.

| Language and tool | Version | Recompiled after one edit | Without workers | With a worker |
| --- | --- | --- | --- | --- |
| C with Make | GNU Make 4.4.1 | The edited source file | Verified | Verified |
| C with Ninja | Ninja 1.13.2 | The edited source file | Verified | Verified |
| C with CMake | CMake 4.5.2 | The edited source file | Verified | Verified |
| C++ with Make | GNU Make 4.4.1 | The edited source file | Verified | Verified |
| C++ with Ninja | Ninja 1.13.2 | The edited source file | Verified | Verified |
| C++ with CMake | CMake 4.5.2 | The edited source file | Verified | Verified |
| Go | Go 1.27.5 | The edited package and the two that depend on it | Verified | Verified |
| Swift with SwiftPM | Swift 6.4.4 | The edited source file | Verified | Gust does not send Swift to workers |
| Java with Gradle | Gradle 9.9.4, OpenJDK 27.0.1.1 | The edited class and the one that uses it | Verified | Gust does not send Java to workers |
| Java with Maven | Maven 3.9.16, OpenJDK 27.0.1.1 | The edited module and the one that depends on it | Verified | Gust does not send Java to workers |
| Kotlin with Gradle | Kotlin 2.5.0, Gradle 9.9.4 | The edited file and the one that uses it | Verified | Gust does not send Kotlin to workers |
| Scala with sbt | Scala 2.13.18, sbt 1.13.2 | The edited file and the one that uses it | Verified | Gust does not send Scala to workers |
| C# with dotnet | .NET SDK 11.0.100 | The edited project and the two that depend on it | Verified | Gust does not send C# to workers |
| C3 program with `c3c build` | C3 0.8.7 | The whole program | Verified | Gust does not send whole C3 programs to workers |
| C3 object with `c3c compile-only` | C3 0.8.7 | The whole object | Verified | Verified |
| Hare | Hare 0.26.3 | The edited module and the one that uses it | Verified | Verified |

Three results differ from "one edit, one compile", with and without `gust`:

- **Go:** undoing the edit compiles nothing, because Go's own cache still has the earlier packages.
- **C3:** `c3c` has no selective rebuild and compiles everything on every call. With `gust`, an unchanged build and an undone edit are a `hit`. Gust does this only when `c3c` [is a regular file and prints no warning](../roadmaps/plan.md#c3-programs-and-objects).
- **Hare:** undoing the edit compiles the edited module again, because its file is newer. With `gust` that compile is a `hit`. Hare also recompiles the main module when its directory changes, so the check writes the program to another directory.

On Arch Linux, Swift also needs `libncurses.so.6`. Link the system's `libncursesw.so.6` under that name into the downloaded toolchain's `usr/lib/swift/linux` directory.

Rust and Zig are not part of this check. Zig has [its own tests](#generated-zig-projects). Rust has the [Cargo workspace check](#cargo-workspace).

## Review test coverage

Run the Go suite and [handbook checks](../docs_test.go) with instrumentation. The [change report](../../scripts/changecheck/main.go) compares tracked files to the merge base with `origin/main`. Fetch the base first and stage new files so Git includes them. PR checks use the base commit from GitHub.

```sh
make coverage
```

To compare against a specific release instead, select its tag.

```sh
make coverage BASE=v0.10.0
```

To require every changed Go block to have run, check the fresh profile from the same checkout. A missing profile for a changed file also fails this command.

```sh
scripts/headless.sh go run ./scripts/changecheck --require-full .scratch/coverage.out
```

Each count includes all statements in a Go coverage block touching an added or modified line. A block crossing several hunks counts once. When `-coverpkg` emits the same block for several test binaries, a hit in any binary covers the block. A file outside the current build may have no profile. Test files and deleted lines are excluded. The complete function report is in `.scratch/coverage-functions.txt`.

An exercised block can still have untested conditions. Separate commands such as Zig smoke tests do not contribute to this profile. Verify the relevant compiler, worker and failure cases independently.

## Adding a check

Encode deterministic checks once in code/tests and share them locally and in CI, asserting explicit inputs, expected outputs, and clear failures ([automation policy](../../AGENTS.md#deterministic-automation-is-the-default)).
