---
kind: report
topic: public Zig compiler pass-throughs
audience: users, contributors
date: 2027-01-01
---

# Which Zig links Gust can restore

## Why C steps were not restored or sent to a worker

On 2027-01-03 a clean build of ten public C packages restored **23 of 66** C steps with the C caching of Gust 0.10.2. Half of the other 43 steps had no fault of their own.

| Why the step compiled again | Steps | Packages |
| --- | ---: | --- |
| It links a library that compiled again, which Zig puts into a new directory each time | 22 | zstd, libxml2, libarchive |
| A [generated header](../designs/zig-c-code.md#generated-headers) was taken for a concurrent edit | 8 | libarchive, libgit2, libpng, libressl, libxml2 |
| `#include` with a macro that is undefined or has several definitions | 6 | mbedTLS, libgit2 |
| `##` in a preprocessor condition | 3 | libgit2, libressl |
| A string after a macro name that ends in `R`, taken for a raw string | 2 | libgit2 |
| `__has_include` under another name | 2 | zstd |

A step reports only its first reason. libpng, for example, also pastes names in a condition, which showed up after the generated header was handled.

No C step could use a worker. The trace field [`client_only`](../contracts/cli.md) gives the reason.

| Why no worker may compile the step | Steps |
| --- | ---: |
| The native target uses the headers and libraries of this computer | 33 |
| Explicit target: the step builds a library | 19 |
| Explicit target: the step links a program | 14 |

### Per package

Restored steps of all C steps. Gust skipped no step without a try. "Native" builds for this computer in ReleaseFast. "musl" builds for `x86_64-linux-musl` in ReleaseSmall.

| Package | Zig | Native | musl | Installed paths per build |
| --- | --- | ---: | ---: | ---: |
| bzip2 | 0.16.0 | 2 of 2 | 2 of 2 | 3 |
| libarchive | 0.16.0 | 1 of 3 | 1 of 3 | 45 |
| libgit2 | 0.17.1 | 2 of 6 | 2 of 6 | 94 |
| libpng | 0.16.0 | 1 of 2 | 1 of 2 | 20 |
| libressl | 0.16.0 | 2 of 3 | 2 of 3 | 71 |
| libuv | 0.16.0 | 1 of 1 | 1 of 1 | 7 |
| libxml2 | 0.16.0 | 0 of 3 | 3 of 3 | 49 |
| lz4 | 0.17.1 | 1 of 1 | 1 of 1 | 4 |
| mbedTLS | 0.16.0 | 0 of 2 | 0 of 2 | 98 |
| zstd | 0.16.0 | 0 of 10 | 0 of 10 | 13 |

### How it was counted

The [survey](../cookbook/verification.md#survey-public-zig-projects) builds each [pinned package](../../scripts/zigsurvey/public.go) with plain Zig, then with an empty Gust cache, then again without Zig's outputs and project cache. Every installed file matched plain Zig in all 20 comparisons. One sample per build, revision `7e37337`, Linux x86-64, four jobs, no workers.

I picked 19 well-known packages from one collection, [allyourcodebase](https://github.com/allyourcodebase), before I knew any result. These ten built on a supported Zig version without changes. The other nine are missing for reasons outside Gust: curl, glfw, harfbuzz and opus download more files during the build, which the sandbox blocks. lua uses an older build API. zlib, freetype and sqlite3 could not be fetched. openssl was fetched but not built. The sample says nothing about projects with their own build files.

Run the count again with the current checkout. The first table then shows what is left.

```sh
make zigsurvey ZIGSURVEY_FLAGS="--public-c --jobs 4 --timeout 90m"
```

## Combined header and link checks

The [public matrix](../cookbook/verification.md#survey-public-zig-projects) at `f0d680d` verified 47 installed paths and all 27 clean hits across three samples per project. No clean build recompiled a supported action or passed it through. The five previously skipped shared-library consumers accounted for 15 of the hits. Each clean rebuild kept Gust's store and the Zig global cache, with project outputs and the local Zig cache removed.

| Project | Installed paths | Hits per clean build | Plain ms | Cold ms | Clean ms |
| --- | ---: | ---: | ---: | ---: | ---: |
| Capstone | 30 | 2 | 2,300 | 2,910 | 1,514 |
| Gifsicle | 9 | 2 | 2,001 | 2,519 | 1,915 |
| Expat | 3 | 4 | 3,130 | 4,083 | 2,211 |
| libffi | 5 | 1 | 1,732 | 2,583 | 150 |

Wall times are medians on shared Linux x86-64 with a 4 GiB headless limit. All four cold builds took longer than plain Zig. The largest clean speedup was 11.55× for libffi. Timing varies with concurrent work. These samples include both C isolation and shared-library handling. The separate measurements below isolate earlier stages.

The first combined run declined freshly generated configuration headers after the C compiler moved to a private cache. Gust now snapshots the header in a declared project cache directory before compilation, checks it again at publication and revalidates it at lookup. This keeps the original protection against stale Zig manifests when a new header shadows a previous input.

## Linux shared library consumers

All three clean samples restored **eight of eight** actions across Capstone, Gifsicle and Expat with Zig 0.16.0. These included five consumers that previously passed through. The [strict check](../../scripts/zigsurvey/shared.go) required each named action to compile locally, then hit on a clean rebuild. Every installed byte, executable bit and symlink target matched the cold Gust build. The [RUNPATH check](../../scripts/zigsurvey/snapshot.go) additionally verified the library reached by each executable. Independent plain Zig builds varied in the cache ID in that field.

Medians from two [public surveys](../cookbook/verification.md#survey-public-zig-projects) on Linux x86-64, Ryzen 9 7950X, Go 1.27.5, 3 GiB headless limit, two jobs, no workers. Run `891f1cb` first and the candidate second, with three samples per project and revision. Both used new project caches, retained their own Zig global cache and retained the cold Gust store only for the clean rebuild. Each pair below shows **previous / candidate**. The plain columns give the control for each run.

| Project | Plain ms | Cold ms | Clean ms | Clean CPU ms | Clean peak RSS KiB |
| --- | ---: | ---: | ---: | ---: | ---: |
| Capstone | 2024 / 2574 | 2416 / 3161 | 1418 / 1652 | 2060 / 2330 | 227184 / 225632 |
| Gifsicle | 1764 / 2103 | 1991 / 2332 | 1448 / 1412 | 2010 / 2050 | 229916 / 227920 |
| Expat examples | 1900 / 2228 | 2080 / 2482 | 1343 / 1541 | 1920 / 2270 | 230016 / 230184 |

Gifsicle's clean build took 2.5% less time. Capstone and Expat took 16.5% and 14.7% longer. All three used more CPU than the previous clean builds. Other checks overlapped and the plain controls slowed by 17–27%, so these runs cannot establish a whole-project speedup. The candidate's clean builds were 1.45–1.56× faster than their plain controls, with 38–59% less CPU. The [isolated direct link](project-coverage.md#direct-versioned-library-link) shows the effect of skipping the consumer alone. New compilations still run Zig, and hits check inputs and restore verified outputs. Both the 10,000× and 99% targets remain open.

Reproduce with the [previous and current binaries](project-coverage.md#direct-versioned-library-link) in the same shell. Enable the stricter check only for the candidate because the previous version passes the consumer through.

```sh
scripts/headless.sh go run ./scripts/zigsurvey --gust "$baseline/bin/gust" --public --samples 3
scripts/headless.sh go run ./scripts/zigsurvey --gust bin/gust --public --samples 3 --check-shared
```

## Shared library links account for all 15 original passes

Four public Zig graphs produced five passes per clean rebuild. All were executables linked against a shared library. Twelve of the 15 passes across three samples came from `-rpath`. The other three came from a versioned shared object argument. These are purposefully selected dynamic builds. Their hit rates cannot predict all Zig projects.

| Argument rejected by Gust | Consumers | Timed passes | At least | Less than |
| --- | --- | ---: | ---: | ---: |
| `-rpath` | Capstone `cstool`, Expat `element_declarations`, `elements`, `outline` | 12 | 841 ms | 853 ms |
| `libgifsicle.so.1.98.0` under Zig's cache directory | `gifsicle-cli` | 3 | 583 ms | 586 ms |

The [survey](../cookbook/verification.md#survey-public-zig-projects) joins the clean rebuild's Gust JSON pass names to the unique timed compile steps in Zig's summary. Zig truncates its [per-compiler clock](../research/zig-and-scheduling.md#timing-a-delegated-action) to whole units. The table sums the resulting intervals. Dependency execution and repeated references to earlier steps contribute nothing. Parallel compiler durations may overlap. Caching a step still costs time, so the ranking cannot tell us the wall time a fix would save.

## A separate local recompile

In all three original clean libffi builds the C action ran locally and Gust declined to cache it. The reported reason was a denied probe for `/proc/kmsg`. The source includes `mntent.h`, which on this client includes `paths.h`. That header defines `_PATH_KLOG` as a quoted path. The old scanner treated ordinary strings on preprocessor lines as possible headers. This recompile remains outside the pass totals. The [header fix](#header-discovery-on-linux) restored the library on all three clean builds.

## Whole-build samples

Medians in milliseconds over three samples. Cold uses a new client cache. Clean deletes Zig's local cache and installed outputs while keeping Gust's cache. Each build shares the project's private Zig global tool cache. The last column counts clean client hits, local compilations and passes per sample.

| Project | Zig | Plain | Cold Gust | Clean Gust | Plain / clean | Hit / local / pass |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| [Capstone](https://github.com/allyourcodebase/capstone/tree/d4e27853155e7b52605100aa4b63ad7865cceffc) | 0.16.0 | 1951 | 2463 | 1386 | 1.41× | 1 / 0 / 1 |
| [Gifsicle](https://github.com/allyourcodebase/gifsicle/tree/76e9f4c4ecbc37bc1d42be91be6d2e571249ade9) | 0.16.0 | 1937 | 2061 | 1523 | 1.27× | 1 / 0 / 1 |
| [Expat examples](https://github.com/allyourcodebase/libexpat/tree/bc1c381c6c175e2e506b6a1c3c23e01d0795fb66) | 0.16.0 | 2067 | 2283 | 1498 | 1.38× | 1 / 0 / 3 |
| [libffi](https://github.com/allyourcodebase/libffi/tree/83c3b263ce55d3c05eebcced8c8d09d83b84c706) | 0.17.1 | 798 | 1013 | 315 | 2.53× | 0 / 1 / 0 |

Cold builds took 6–27% longer than plain Zig. The Zig 0.16 build runner still compiles the project script on clean builds. On 0.17.1 Gust can reuse this separate step even when libffi recompiles.

| Project | CPU ms, plain / cold / clean | Peak RSS KiB, plain / cold / clean | CPU saved on clean rebuild |
| --- | ---: | ---: | ---: |
| Capstone | 4300 / 5000 / 1930 | 229060 / 229076 / 228492 | 55% |
| Gifsicle | 4110 / 4080 / 2030 | 225584 / 226668 / 225292 | 51% |
| Expat examples | 3310 / 3600 / 2060 | 229116 / 228240 / 231540 | 38% |
| libffi | 1650 / 1910 / 590 | 216572 / 214492 / 97556 | 64% |

GNU time measured user and system CPU in hundredths of a second and peak single-process RSS inside the sandbox. Median block reads and writes were zero on the temporary memory filesystem, except for 16 KiB read on clean libffi builds. Observed speedups and CPU savings fall short of 10,000× and 99%. A new compilation still runs the compiler, and a hit verifies inputs and restores checked outputs. The survey adds instrumentation only.

## Survey processing cost

The [resource parser](../../scripts/zigsurvey/main.go) reads GNU time's final line directly. Against the first implementation splitting all lines, the [microbenchmark](../../scripts/zigsurvey/main_test.go) measured the following medians over three single-core runs on the same host. These synthetic compiler transcripts test reporting overhead alone.

| Steps | Split / final line ns | Speedup | Allocated bytes per call, split / final line |
| ---: | ---: | ---: | ---: |
| 8 | 573.9 / 454.2 | 1.26× | 976 / 208 |
| 256 | 4203 / 418.1 | 10.05× | 23473 / 208 |
| 10000 | 139152 / 457.7 | 304.02× | 860381 / 208 |

At 256 and 10000 steps the parser allocated over 99% fewer bytes. This optimization leaves compiler behavior unchanged. Repeat with the same single-core settings.

```sh
scripts/headless.sh go test ./scripts/zigsurvey -run '^$' -bench UsageRow -benchtime=250ms -count=3 -cpu 1
```

## Controls and reproduction

Linux x86-64, 32-thread Ryzen 9 7950X, 5 GiB headless memory limit, Go 1.27.5, Gust 0.10.0 code, two build jobs, no workers. Other checks ran on the host. The [pins and flags](../../scripts/zigsurvey/public.go) select dynamic linking and small builds, restrict Capstone to the native instruction set, and use Expat's examples step. Downloads and output validation are outside the measured build times.

The comparison checked 47 installed paths. Five executables varied across independent plain Zig builds only in the shared library cache ID in ELF `DT_RUNPATH`. For each, the [checker](../../scripts/zigsurvey/snapshot.go) validated the library bytes at the referenced path as well as every other executable byte. All other file contents, executable bits and symlink targets matched. No public executable was launched.

Run the same three-sample survey with Zig 0.17.1 as `zig` and 0.16.0 as `zig16`.

```sh
make zigsurvey ZIGSURVEY_FLAGS="--public --samples 3"
```

## Header discovery on Linux

On 2027-01-01 the [revised scanner](../../internal/zig/headers.go) restored all four libraries on each clean build. The survey checked all 47 installed paths and still recorded the 15 separate consumer passes above. The [compiler fixture](../../scripts/ccodecheck/main.go) verified edits to a header selected by a macro, both shadowing locations and an unchanged result after editing an unrelated log file.

Three libffi samples with the initial scanner change (`ea1eb13`), median wall and summed CPU milliseconds, peak process RSS and block I/O in KiB. Each cold run used a new Gust store. Each clean run kept that store and removed Zig's local cache and installed outputs. The three routes shared a populated project-specific Zig global cache.

| Route | Wall ms | CPU ms | RSS KiB | Read / write KiB | Hit / local / pass |
| --- | ---: | ---: | ---: | ---: | --- |
| Plain Zig 0.17.1 | 1,646 | 2,150 | 178,620 | 0 / 70,076 | — |
| Cold Gust | 1,880 | 2,410 | 182,056 | 0 / 99,200 | 0 / 1 / 0 |
| Clean Gust | 77 | 60 | 40,136 | 5,288 / 168 | 1 / 0 / 0 |

The clean rebuild was 21.4× faster and used 97.2% less CPU than plain Zig. Cold took 14% longer. The first cold sample took 4,833 ms. The original survey used different resource limits, so its times give historical context only.

### Header note cost

The [benchmark](../../internal/zig/header_notes_bench_test.go) measures dependency collection without a compiler. A C source includes one real header through a quoted macro. The fixture adds zero or 128 unused path constants and searches two additional directories. Medians of five 300 ms single-core samples compare `891f1cb` with the [token-paste checks](../designs/zig-c-code.md#header-operands) in `dfbab87`.

| Ordinary paths | Time µs, before / after | Facts | Heap bytes | Allocations |
| ---: | ---: | ---: | ---: | ---: |
| 0 | 41.9 / 42.9 | 4 / 4 | 10,280 / 10,936 | 81 / 87 |
| 128 | 904.0 / 136.4 | 388 / 4 | 425,909 / 42,586 | 2,407 / 352 |

With 128 paths, collecting notes was 6.63× faster and allocated 90% fewer bytes. Without them it was 2.5% slower. Both measurements used a shared Ryzen 9 7950X host, Linux x86-64, Go 1.27.5 and a 3 GiB headless limit. The survey used two jobs, CPU affinity limited to three logical CPUs and no workers. Neither comparison met the 10,000× or 99% targets. A new compilation runs the real compiler. A hit checks inputs and restores verified outputs.

Run the survey as above. For the scanner comparison, give the archived baseline the same benchmark file, then run both versions from the repository root.

```sh
baseline=$(mktemp -d)
git archive 891f1cb | tar -x -C "$baseline"
cp internal/zig/header_notes_bench_test.go "$baseline/internal/zig/"
(cd "$baseline" && scripts/headless.sh go test ./internal/zig -run '^$' -bench '^BenchmarkHeaderNotes$' -benchtime=300ms -count=5 -cpu=1)
scripts/headless.sh go test ./internal/zig -run '^$' -bench '^BenchmarkHeaderNotes$' -benchtime=300ms -count=5 -cpu=1
```
