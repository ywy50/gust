---
kind: report
topic: C and C++ on workers
audience: users, contributors, operators
date: 2026-12-31
---

# gRPC, OpenCV and LLVM on eight workers

**Gust compiled gRPC, OpenCV, and LLVM on eight 4-CPU VMs with no installed compiler; 596/596 sampled objects matched local GCC byte-for-byte.** Links, archives, and PCH creation stayed local.

## CMake assembly

On 2027-01-01, Linux x86-64 with GCC/G++ 16.2.1 and CMake 4.5.2 built the [mixed-language fixture](../../scripts/cppcheck/worker.go) with Ninja and Unix Makefiles. Before the change, each generator sent six C and C++ actions to the offline worker. Neither sent `assembly.S`. The [guarded object rule](../designs/cpp-workers.md#cmake-assembly) sent all seven eligible actions to the named worker. The C entry point calls C, C++ and assembly symbols from the archive. Objects, archives and the program matched plain CMake byte for byte.

Deleting the build tree with the worker down produced seven client hits. Editing the shared header rebuilt only the affected C and assembly objects remotely. Other header edits retained the assembly hit. Compiler errors and local recovery still matched the plain fixture. The [launcher tests](../../internal/traditional/cmake_asm_test.go) cover explicit and empty settings, a custom target launcher, an unsupported target, builds outside Gust and unchanged rebuilds.

Reproduce from the checkout with GCC, CMake, Make, Ninja and Bubblewrap installed.

```sh
make build
scripts/headless.sh go run ./scripts/cppcheck --gust bin/gust --part projects
```

The hook requires a fresh explicit `-B` tree and literal top-level `project(... ASM)`. The module recognizes native Linux system `cc`, `gcc` and `clang` drivers and the stock compile rule. Only GCC worker placement was measured here. Assembly outside the preprocessed worker input set stays local. This checks placement and outputs, with no live network or speed claim.

At `b9be9a7`, the Go suites for `internal/traditional` and `scripts/cppcheck` exercised all 72 statements in changed blocks against `d266d59`. Both the shell fallback and embedded Zig launcher were checked. `make shimcheck`, `scripts/traditional-smoke.sh --require-shim` and `GUST_TEST_ZIG=zig make check` passed. An earlier run with `ZIG_LOCAL_CACHE_DIR` redirected the unrelated Zig report test away from its synthetic `.zig-cache` output. The Go fixture then reported a cache miss during a concurrent commit. Both passed with the override unset and the checkout fixed at `b9be9a7`.

The [project hook regression test](../../internal/traditional/cmake_asm_test.go) reproduced a missing required include on `d118fe5`. A file loaded through `CMAKE_SOURCE_DIR` set a cache default before `project()`, and Gust's command-line include took precedence. The corrected scanner finds the cached hook and declines ASM injection for unresolved pre-project paths. Real CMake configurations loaded the required hook through both a source-root path and a variable. Both worker generators and the traditional wrapper smoke tests passed afterward. The traditional tool suite covered all 53 changed Go statements in this correction.

## Four-worker Make and shell check

On 2027-01-01 the [live check](../../scripts/cppcheck/live.sh) ran with Gust at `a7e6fd8` and four Sortie workers. Each row matched all 24 objects and 24 dependency files from a fresh plain GCC build. The check used one slot per worker and forced remote routing to detect local fallback. It verifies placement and correctness, not automatic scheduling speed.

| Build | Remote actions by worker in enrollment order | Client hits | Local compiles |
| --- | --- | ---: | ---: |
| Default Make | 4, 4, 8, 8 | 0 | 0 |
| Delete outputs and rebuild | 0, 0, 0, 0 | 24 | 0 |
| Change the shared header and run Make inside Gust's Bash shell | 7, 7, 4, 6 | 0 | 0 |

## Autotools, Meson and SCons

On 2027-01-01 the [offline check](../../scripts/cppcheck/frontends_test.go) ran a C object and a C++ object with 16 map template instantiations on Linux x86-64. Gust `8375ba3` used Go 1.27.5 with the shell shim fallback, GCC/G++ 16.2.1, Autoconf 2.73, Automake 1.20, Make 4.4.1, Meson 1.13.0, Ninja 1.13.2 and SCons 4.11.1. One local stand-in worker used Bubblewrap 0.13.1, two slots and forced remote routing.

Each tool compiled both sources on the worker, restored both after deleting the outputs, and compiled only the affected C source remotely after a header edit. A second edit with the worker offline compiled locally. All objects and programs matched plain builds byte for byte. No-op builds invoked no GCC actions. Invalid C produced the original diagnostic marker and exit code. A private SCons driver ran without the host environment or worker socket. The embedded Zig shim passed the same comparisons. A follow-up SCons check verified that explicit project launchers received no worker socket and produced a delegation trace.

The [follow-up tests](../../scripts/cppcheck/frontends_test.go) reproduced two failures during review. A Meson manifest saved an expired GCC alias during regeneration. After the fix a plain build compiled the newly added target. A custom SCons `env.Command` action saw a worker socket. It now runs the project's launcher without the socket or any Gust alias.

One sample per phase, excluding configuration. Wall and CPU columns are milliseconds. RSS is Linux's reported command peak in KiB, not summed process memory. The first distributed build had empty client and worker caches. Replay retained the client cache. Reproduce with [the wrapper checks](../cookbook/traditional.md#verify-the-integration) and `GUST_BUILD_SHIM=off make buildtoolcheck`.

| Tool | Plain wall | Cold wall | Replay wall | Replay speedup | CPU plain → replay | RSS plain → replay |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Autotools | 730 | 2,381 | 269 | 2.71× | 723 → 339 | 130,156 → 21,860 |
| Meson | 1,210 | 2,724 | 429 | 2.82× | 1,210 → 492 | 167,972 → 45,720 |
| SCons | 705 | 2,354 | 376 | 1.88× | 681 → 446 | 127,896 → 28,352 |

Cold runs lost time to worker setup. In a smaller probe with a single map instantiation, replay was also slower than plain across all three tools (287 vs 189, 516 vs 421 and 454 vs 278 ms). New compiles still run the real compiler. Hits still check inputs and restore verified outputs. Neither the 10,000× speed goal nor the 99% resource goal was reached. These checks measure the local protocol, with no live network claim.

## BitBake native dependency

The [standalone recipe check](../cookbook/traditional.md#bitbake) passed on 2027-01-01 with [BitBake 2.16.0](https://github.com/openembedded/bitbake/tree/713fbbdb9ecc195ceb2216a2345e0d79dbee2135), GCC 16.2.1 and the embedded Zig shim. The outer command delegated both times. The compile task ran the staged Gust binary, compiled `value.c` on the offline worker and restored a client hit after deletion. Both objects matched plain Make. The task rejected a leaked launcher variable and used its own worker selection while the launcher disabled workers.

## Clang objects and dependency files

On 2027-01-01, [the Make comparison](../cookbook/traditional.md#clang-workers) at `e9701b9` used Clang 23.1.7, Linux x86-64, four Make jobs, one local compiler slot and one slot per worker. Both Gust binaries used the Go shim and `-trimpath`. One sample per row, forced remote routing, fresh client stores and no kept connections. The live workers retained existing files. The offline worker started empty.

Every row matched plain Make byte for byte for 19 objects and 19 dependency files. The sources comprised eight native C files, eight C++ files using system headers, one preprocessed assembly file and two AArch64 C and C++ files using an explicit sysroot. Only readelf inspected foreign objects. Every remote build had 19 compiler runs, no local retries and no worker hits. Replay deleted outputs first and hit the client cache 19 times. Changing the shared header rebuilt all 19 objects.

| Route | First build, s | Replay, s | Header edit, s | User + system CPU, s (first / replay / edit) |
| --- | ---: | ---: | ---: | --- |
| Plain Make in offline run | 0.35 | — | 0.31 | 1.28 / — / 1.14 |
| Gust `891f1cb`, all local | 1.20 | 1.23 | 1.25 | 1.28 / 1.31 / 1.32 |
| One offline worker | 5.26 | 0.75 | 2.22 | 6.50 / 1.72 / 2.05 |
| Plain Make in live run | 0.31 | — | 0.29 | 1.16 / — / 1.08 |
| Four Sortie workers | 38.50 | 0.64 | 10.82 | 4.44 / 1.40 / 1.31 |

GNU time measured the command and its local descendants. It excludes Sortie worker CPU. Live placement was 6/2/6/5 initially and 5/5/5/4 after the edit. The action streams carried 197,464 and 57,555 bytes in both directions, plus 103,713,576 and 9,896 bytes of outgoing toolchain traffic. Client hits used no workers.

The offline replay was 1.64× faster than the previous Gust route, with 31% more CPU. First and edited builds regressed. Even replay lost to plain Make on this small graph. Neither 10,000× speed nor 99% resource savings was reached. Fresh misses run the real compiler. Hits still discover headers, verify inputs and restore outputs.

For a paired offline comparison, pass a third argument to the offline check with the path to a previous Gust executable built with `-trimpath` before Clang support. The check requires local compilation on that baseline.

The [offline fixture](../../scripts/cppcheck/clang.sh) also built a two-source static library with Clang through CMake. Both compiles ran on the stand-in worker. After a clean, both were client hits through Ninja. The two objects, both split debug files and the archive matched plain CMake.

### Recheck after the Clang clock and real-mode guards

At `fe93b8f` the same 19-source checks passed with a fresh client store and previously uploaded compilers on four live workers. Placement was 6/7/5/1 on the first build and 5/4/5/5 after the edit. All 19 replayed locally. The action streams carried 94,102 and 110,011 bytes, plus 8,658 and 9,896 bytes of outgoing toolchain traffic. The toolchain cache state differs from the earlier run.

| Route | First build, s | Replay, s | Header edit, s | User + system CPU, s (first / replay / edit) |
| --- | ---: | ---: | ---: | --- |
| Plain Make in offline run | 0.41 | — | 0.29 | 1.37 / — / 1.09 |
| Gust `891f1cb`, all local | 1.57 | 1.21 | 1.21 | 1.62 / 1.28 / 1.29 |
| One offline worker | 5.39 | 0.72 | 2.10 | 6.68 / 1.65 / 2.00 |
| Plain Make in live run | 0.55 | — | 0.30 | 1.61 / — / 1.10 |
| Four Sortie workers | 16.19 | 0.69 | 11.24 | 1.63 / 1.56 / 1.40 |

The offline replay beat the previous Gust route by 1.68× while using 29% more CPU. It still lost to plain Make. Offline checks also matched a Kbuild-style i386 real-mode assembly object and direct Clang's colored diagnostics and exit statuses for warnings, syntax errors and missing headers.

## GCC precompiled headers

On 2027-01-01, GCC 16.2.1 on Linux x86-64 reproduced a [wrong object and depfile](../research/cpp-and-linkers.md#gcc-precompiled-header-consumers) with Gust `0a1055b`. The [regression test](../../scripts/cppcheck/pch_test.go) at `169d6ef` failed when a new PCH left an earlier text-only entry eligible for replay.

The corrected planner matched plain GCC after adding the PCH, editing the original header, regenerating the PCH and removing it. A malformed PCH with `-Werror=invalid-pch` matched stderr and exit status 1. One isolated worker handled the initial text compile. Every PCH case ran locally and removing the PCH restored a client hit. An [older GCC entry](../../internal/app/cpp_test.go) could no longer satisfy the text compile. Clang keeps its existing action keys.

Run the compiler comparison, CMake Ninja fixture and planner checks on Linux x86-64 with GCC, G++, CMake, Ninja and Bubblewrap. Check for skips if user namespaces or the system GCC layout are unavailable.

```sh
scripts/headless.sh go test -count=1 -v ./internal/app ./internal/cppcompile ./scripts/cppcheck -run 'Test(GCCIgnoresOldPCHEntry|PrecompiledHeadersStayLocal|GCCPrecompiled)'
```

The [correction in 7bb4603](https://github.com/ywy50/gust/commit/7bb4603df1777cf4df4fac340e736fb1e4814805) passed `make check`, `make traditional-smoke` and `make smoke` with Go 1.27.5 and Zig 0.17.1. [Strict coverage](../cookbook/verification.md#review-test-coverage) against `0a1055b` exercised 14 of 14 changed statements. The embedded shim passed both [CMake generators](../cookbook/development.md#which-checks-to-run), [19 Clang actions](#clang-objects-and-dependency-files) and [24 MIPS actions](wire.md#mips-cross-objects) on isolated workers. Three nested wrapper checks skipped because ccache was absent. Initial setup errors required a `-trimpath` worker binary and removing a `ZIG_LOCAL_CACHE_DIR` override that redirected a Zig test fixture.

### C++ modules remain local

G++ 16.2.1 compiled a two-file C++20 module with `-std=c++20 -fmodules-ts -c`. The interface exported `int val() {return 42;}` from module `basic`. A second file imported `basic` and returned `val()`. Both actions ran locally under `gust make` with forced remote routing, including after deleting the outputs. Both objects matched plain Make. The `.gnu.c++.README` section of `gcm.cache/basic.gcm` recorded different build times across a one-second boundary. With `SOURCE_DATE_EPOCH=1600000000` and the same build path, the module file also matched.

## CMake projects

Built via `gust cmake` + Ninja default `-j`, `GUST_ROUTE=remote`, empty client cache:

| Project | Wall | Remote | Local | Client CPU | Sampled parity |
| --- | ---: | ---: | ---: | ---: | --- |
| gRPC 1.86.1 + deps | 293 s | 2,936 | 0 | 352 s | 200/200 |
| OpenCV 5.1.0 (4 modules) | 167 s | 942 | 6 PCH | 109 s | 196/196 |
| LLVM 23.1.8 (Clang+LLD) | 852 s | 3,084 | 537 (fixed since) | 6,083 s | 200/200 |

After fixing the `__DATE__`/`__TIME__` rule below, a warm-store LLVM rebuild hit 3,084 units and compiled all 537 remotely with 0 local (no clean LLVM timing rerun). Client CPU includes dependency scans, codegen, local compiles, archives and links. The table excludes 123 gRPC and 8 OpenCV CMake assembly files without a launcher, plus 27 OpenCV NASM files. It covers per-file ISAs up to AVX-512, generated headers, deep include graphs and PCH consumers under the [earlier worker policy](#gcc-precompiled-headers).

## Zig compiler bootstrap probe

The first flagship probe configured the unmodified [Zig source at `c621b773a4`](https://codeberg.org/ziglang/zig/src/commit/c621b773a424d84e0b0d42c7a6500481fe6fc311) through `gust cmake` with CMake's Ninja generator, GCC 16.2.1 and LLVM 23.1.7. It used a local Sortie stand-in with three worker slots and one local slot.

The trace records worker builds for `zig_llvm-ar.cpp` and `wasi.c`. Both objects matched direct GCC compiles byte for byte. Several other C++ objects stayed local because the LLVM SDK header `MCTargetOptions.h` tripped the scanner's assembler-include check. Generated `zig2.c` also stayed local under the opaque-input rule. CMake invokes the stage-three `zig2 build` step by absolute path. The C/C++ wrapper does not intercept that Zig build step.

Stage two linked during the seven-minute probe. The first run and the five-minute resume both reached their time limits during the local stage-three compile. The probe yielded no installed compiler or bootstrap speed comparison.

A follow-up used two four-core Sortie VMs with the same launcher. A fresh-cache CMake replay sent both sample objects to an actual VM. The two objects still matched the direct GCC references byte for byte. The separate live Zig fleet check used both VMs, compiled all four initial programs remotely, replayed four client hits on the warm run, and rebuilt only the edited program on a worker. Native tests, AArch64 objects, session reuse and the isolated local-retry check passed. These results establish live routing and object parity for the sampled actions. Full flagship acceptance remains open.

The live Zig fixture also compared one and four streams on a single four-core VM. Each run compiled four cold actions remotely and verified the executables. Elapsed times were 17.489 s and 12.097 s respectively. This is one fixture pair, with no timing threshold or flagship speedup claim.

Configure and build a disposable checkout of that revision with the stock CMake bootstrap, an installed LLVM/Clang/LLD 23 toolchain and enrolled Gust workers. Use a fixed install prefix for the plain and Gust runs. For an initial object comparison, replay the final compile command printed by `ninja -t commands OBJECT` from the build directory with the original compiler and temporary object and dependency output paths, then compare SHA-256. A flagship pass still requires full artifact checks, edited-input verification and live worker traces.

## Turborepo native tasks

On 2027-01-01 [`make turbocheck`](../cookbook/traditional.md#verify-a-native-addon) built a real Node-API addon from C and C++ in an npm workspace. One sample with Turbo 2.11.19, Node 24.22.3, npm 12.2.3, GCC 16.2.1, Go 1.27.5, Ryzen 9 7950X, Linux x86-64, a 3 GiB headless limit, one task and one simulated worker. The sandbox had no network access. Other checks shared the host.

The [fixture](../../scripts/cppcheck/turbo_test.go) matched both objects, both dependency files and the linked module byte for byte against plain builds. Loading it in Node returned 42 before a header edit and 43 afterwards. A worker outage compiled locally. A deliberate compiler error preserved the diagnostic marker and exit status.

| Phase | Native compiler trace | Wall s | CPU s | Peak RSS KiB |
| --- | --- | ---: | ---: | ---: |
| Plain, first | No wrapper | 2.10 | 1.07 | 122972 |
| Local, cold | Two local compiles | 1.50 | 1.28 | 125400 |
| Worker, cold | Two remote compiles | 3.55 | 2.93 | 70684 |
| Whole-task hit after worker build | No compiler calls | 0.02 | 0.02 | 60224 |
| Forced rebuild after local build | Two client hits | 0.61 | 0.54 | 70544 |
| Forced rebuild after worker build | Two client hits | 0.44 | 0.46 | 70764 |
| Plain, edited | No wrapper | 0.84 | 0.84 | 127152 |
| Worker, edited | One hit, one remote compile | 1.20 | 0.51 | 71240 |
| Forced rebuild after edit | Two client hits | 0.48 | 0.47 | 70836 |
| Worker unavailable, fresh client | Two local compiles | 1.16 | 1.17 | 127396 |

Every executed task linked locally. Only the whole-task row used Turbo's own restore. The other rows ran the task with a write-only local task cache and removed its output tree first. GNU time measured each complete command inside the sandbox. CPU includes the worker simulator. The plain first build also initialized the temporary home, making the warm plain comparison more useful.

For the same edited input, a forced rebuild from verified objects was 1.75× faster than plain Turbo and used 44% less CPU. Sending the edited compile to a worker took 43% longer than plain execution. Cold worker setup was also more expensive. New compiles still run GCC and cache hits still verify inputs and restore outputs. Neither 10,000× nor 99% was reached.

## Arch Linux packages

Built with `makepkg` vs `gust makepkg` in the same dir with fixed `SOURCE_DATE_EPOCH` (`-march=native`, `-O3`, LTO, `_FORTIFY_SOURCE`):

| Package | Remote | Package parity | Stderr | Wall | Client CPU |
| --- | ---: | --- | --- | ---: | ---: |
| OpenEXR 3.5.5 (CMake/Make) | 334 | 417/417 entries | Identical | 95 vs 100 s | 211 vs 518 s |
| libvpx 1.17.0 (configure/Make) | 359 | 41/41 entries | Identical | 127 vs 54 s | 182 vs 173 s |

`libvpx` regressed because tiny TUs plus 300 extra local dep-gen compiler calls outweighed offload (timings from initial two-dir pair; parity from single-dir pair with 294 hits + 65 remote).

## Problems these projects found

- Optional `ccache` lines disabled Gust → now defers only to cached CMake launchers.
- Unexpanded `__DATE__`/`__TIME__` mentions kept 537 LLVM files local → now checks actual GCC expansion.
- Legacy `__has_include` fallback definitions looked like unknown header queries.
- CMake inside `makepkg` lost the worker route.

## Setup & limits

Client: Ryzen 9 9950X (30 threads, load 20–60 from unrelated work). Workers: eight 4-CPU Sortie VMs over internet, GCC 16.2.1 pre-uploaded (cold upload ~28 MB each for C and C++, +20–70 s/compiler). Single runs without an idle local baseline—evidence proves byte parity and client CPU savings, not wall-time speedup on a 30-thread client.
