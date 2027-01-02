---
kind: report
topic: caching Zig programs with C code
audience: users, contributors
date: 2026-12-31
---

# Caching Zig programs that use C

**Clean rebuilds dropped from 827 to 49 ms on a 2-file C+Zig program and from 2.5 to 0.13 s on zstd; all four public C packages restored byte-for-byte.**

## Results

| Project | Zig | Build | Zig alone | With Gust |
| --- | --- | --- | ---: | ---: |
| 2 C files + libc | 0.17.1 | Clean | 827 ms | **49 ms** |
| 2 C files + libc | 0.17.1 | Unchanged | 18.3 ms | **15.4 ms** |
| [lz4](https://github.com/allyourcodebase/lz4) (1 compile) | 0.17.1 | Clean | 2,191 ms | **61 ms** |
| [zstd](https://github.com/allyourcodebase/zstd) (10 compiles) | 0.17.1 | Clean | 2,473 ms | **129 ms** |
| [libpng](https://github.com/allyourcodebase/libpng) (2 compiles) | 0.16.0 | Clean | 1,438 ms | **993 ms** |
| [libxml2](https://github.com/allyourcodebase/libxml2) (3 compiles) | 0.16.0 | Clean | 2,467 ms | **1,109 ms** |

All package compiles hit Gust's cache; remaining time on 0.16.0 is uncached `build.zig` compilation ([build.md](../architecture/build.md#the-build-script)). Cold first builds added 8–28% hashing overhead (zstd 2.7 vs 2.5 s; libpng 1.8 vs 1.4 s).

## What the public packages revealed

Three gaps found and fixed with tests:
- C-only Zig modules without a `.zig` file fell back to Zig.
- Module-level macros arrived outside C flags (also destabilizing downstream cache dirs until the static lib itself cached).
- Linked static libraries appeared in Zig's read list and failed header scanning.

## Header rules that real packages need

On 2027-01-03 a clean build of four public packages restored 5 of 34 C steps with Gust 0.10.2. It restores all 34 with the [generated header fix](../designs/zig-c-code.md#generated-headers) and the [new header rules](../designs/zig-c-code.md#include-macros-with-several-or-no-definitions).

Each cell shows restored steps of all C steps. "Native" builds for this computer in ReleaseFast. "musl" builds for `x86_64-linux-musl` in ReleaseSmall.

| Package | Build | Before | With generated headers | With the new header rules too |
| --- | --- | ---: | ---: | ---: |
| [libpng](https://github.com/allyourcodebase/libpng/tree/a87c4b6284a826d53b0db5b52373edfdbce46639) | Native | 1 of 2 | 1 of 2 | **2 of 2** |
| [libpng](https://github.com/allyourcodebase/libpng/tree/a87c4b6284a826d53b0db5b52373edfdbce46639) | musl | 1 of 2 | 1 of 2 | **2 of 2** |
| [libxml2](https://github.com/allyourcodebase/libxml2/tree/5df5e2832f9427aa3e587247fc9b1891549e8022) | Native | 0 of 3 | **3 of 3** | **3 of 3** |
| [libxml2](https://github.com/allyourcodebase/libxml2/tree/5df5e2832f9427aa3e587247fc9b1891549e8022) | musl | 3 of 3 | 3 of 3 | 3 of 3 |
| [mbedTLS](https://github.com/allyourcodebase/mbedtls/tree/55f2af148634945e9508a3a50de2ccfe65eb971f) | Native | 0 of 2 | 0 of 2 | **2 of 2** |
| [mbedTLS](https://github.com/allyourcodebase/mbedtls/tree/55f2af148634945e9508a3a50de2ccfe65eb971f) | musl | 0 of 2 | 0 of 2 | **2 of 2** |
| [zstd](https://github.com/allyourcodebase/zstd/tree/4ccb01e6fceae86fb9fe36c60b8a103cdc058155) | Native | 0 of 10 | 0 of 10 | **10 of 10** |
| [zstd](https://github.com/allyourcodebase/zstd/tree/4ccb01e6fceae86fb9fe36c60b8a103cdc058155) | musl | 0 of 10 | 0 of 10 | **10 of 10** |

What stopped each package:

- **mbedTLS** includes `MBEDTLS_CONFIG_FILE`, which nobody has to define. Its conditions also paste names with `##`.
- **zstd** calls `__has_include` through its own macro. Only the library itself was refused. Its nine example programs compiled again because Zig puts a recompiled library into a new directory.
- **libpng** links zlib, whose installed headers Gust took for a concurrent edit. Its conditions also paste names.
- **libxml2** generates a header in a subdirectory.

The [survey tool](../cookbook/verification.md#survey-public-zig-projects) built each package with plain Zig, then with an empty Gust cache, then again after deleting Zig's outputs and project cache. All 180 installed paths per target had the same contents as with plain Zig. One sample per cell, Zig 0.16.0, Linux x86-64, four jobs, no workers. "Before" is revision `7e37337`, whose C caching equals 0.10.2. I chose these four packages because their failures were known or expected, so the counts do not predict other projects.

## Header paths and file identity

On 2027-01-01, [four stale replays](../research/zig-c-inputs.md#header-paths-and-file-identity) reproduced on Linux x86-64 with Zig 0.16.0 and 0.17.1 at `0a1055b`. The [regression fixture](../../internal/app/cobject_test.go) at `98dd171` matched fresh plain ReleaseSmall objects before and after each edit on both versions. Every comparison used a new Zig project cache and retained Gust's store.

| Change | First result after edit | Repeat |
| --- | --- | --- |
| Replace a hard link or symlink with a separate identical copy | Local compile | Hit |
| Replace an identical copy with a hard link | Local compile | Hit |
| Create `sub` for `__has_include("sub/../optional.h")` | Local compile | Uncached |
| Create the search directory `inc/sub` for `__has_include("../optional.h")` | Local compile | Hit |

The [unit checks](../../internal/zig/foreign_test.go) also reject a link replaced during compilation and recover the original result after restoring an alias. [Parent checks](../../internal/zig/headers_test.go) reject traversal through a directory symlink that resolves to another file.

The first conservative implementation at `5fca960` left Capstone's `X86Disassembler.c` uncached. After retaining verifiable leading parents, the [pinned survey](../cookbook/verification.md#survey-public-zig-projects) verified 47 installed paths and nine clean hits in one sample with two jobs and no workers. Capstone and Gifsicle each restored two actions, Expat four and libffi one. No clean compile or pass-through occurred. Five executables had the [known RUNPATH variation](zig-survey.md#linux-shared-library-consumers) between plain builds. Gust's clean and cold outputs agreed.

The [verification checks](../cookbook/verification.md) passed with `GUST_TEST_ZIG=zig make check`, both Zig smoke runs, `make shimcheck` and all 61 changed statements covered. The compiler trace matched all 333 observed files on Zig 0.17.1 and 300 on 0.16.0 in ReleaseSmall. The [earlier 0.16 ReleaseFast procedure](../cookbook/verification.md) shared a 420 s limit with the 0.17.1 check and timed out after compiler selection. Only ReleaseSmall completed on 0.16.0. An initial translation test exceeded a 100 s package limit and passed in isolation and in the full suite. One Go worker binary comparison differed during concurrent commits. It passed again with the revision held fixed. The headless wrapper reported no systemd user session, so its cgroup limits were unavailable.

Run the [five object checks](../cookbook/verification.md), then reproduce the survey from the checkout root.

```sh
make zigsurvey ZIGSURVEY_FLAGS="--public --samples 1 --check-shared"
```

Repeat the completed Zig 0.16 C comparison using the binary from the survey build.

```sh
scripts/headless.sh go run ./scripts/ccodecheck --zig zig16 --optimize ReleaseSmall
```

The isolated ReleaseFast rerun at `570b29c` with Zig 0.16.0 and four Go threads completed within its separate 16-minute limit. All 304 compiler observations appeared in the notes. The outputs matched plain Zig byte for byte, including the edit, undo and diagnostic checks.

```sh
GOMAXPROCS=4 scripts/headless.sh go run ./scripts/ccodecheck --gust bin/gust --zig zig16 --optimize ReleaseFast
```

### Cost of checking aliases

The [existing benchmark](../../internal/zig/header_notes_bench_test.go) collects four facts with zero or 128 unrelated string constants. Medians of five alternating 300 ms samples per revision on a shared Ryzen 9 7950X, Go 1.27.5, one benchmark CPU. Time varied with other jobs. Both routes allocated 87 and 352 times per call respectively.

| Constants | Time µs, baseline → fixed | Heap bytes, baseline → fixed |
| ---: | ---: | ---: |
| 0 | 51.24 → 54.45 | 10,877 → 11,261 |
| 128 | 181.66 → 176.95 | 42,570 → 42,956 |

These samples show a small increase in memory use and no consistent speedup. They exclude compilation and restoration. Run [the header benchmark](zig-survey.md#header-note-cost) at `0a1055b` and `98dd171` to compare.

## Explicit-target objects on Sortie

On 2027-01-01 the [fleet fixture](../cookbook/fleet.md#verify-c-objects-in-zig-builds) compared plain Zig, Gust 0.10.0 and the new worker route. Both Zig versions produced byte-identical stripped AArch64 Linux musl objects, including one with mixed Zig and C. All four workers served one initial request each. There were no retries. With clean project directories the next build restored four client hits. Editing a project header invalidated only its consumer. A direct x86-64 object replayed from worker cache with zero source bytes. Custom includes stayed local and a missing header reproduced plain Zig's error.

The first three-worker trial compiled all three objects remotely on both versions. The following four-worker sample used fresh client stores and existing worker stores. Each first graph had one remote compilation and three worker hits. Unit 0 through 3 went to workers 3, 2, 4, 1 on Zig 0.17.1 and 1, 3, 2, 4 on Zig 0.16.0. Only unit 2 required compilation. Both edited requests hit worker 1. The other three objects stayed on the client.

| Zig | Phase | Plain ms | 0.10.0 / candidate ms | Client CPU ms | Largest RSS KiB | Wire bytes |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| 0.17.1 | First | 511 | 1022 / 6721 | 1782 / 1577 | 209940 / 207428 | 0 / 7575 |
| 0.17.1 | Clean | 482 | 71 / 71 | 120 / 122 | 27236 / 27096 | 0 / 0 |
| 0.17.1 | Header edit | 491 | 90 / 5156 | 143 / 137 | 67164 / 29304 | 0 / 868 |
| 0.16.0 | First | 953 | 2018 / 7755 | 2550 / 2299 | 220948 / 226860 | 0 / 7454 |
| 0.16.0 | Clean | 873 | 861 / 847 | 1610 / 1568 | 229108 / 227492 | 0 / 0 |
| 0.16.0 | Header edit | 849 | 868 / 5948 | 1605 / 1601 | 224136 / 225756 | 0 / 867 |

Each pair lists 0.10.0 then the candidate. One sample per row, 32-thread Ryzen 9 7950X Linux client, Go 1.27.5, four jobs and a 5 GiB headless memory limit. Other checks overlapped. Wire counts both directions on accepted actions, excluding session startup. Worker CPU and memory are excluded.

Forced remote placement paid connection setup on every miss. The first Zig 0.17.1 graph took 6.58× as long as 0.10.0 while reducing client CPU by 11.5%. The clean rebuild tied 0.10.0 and ran 6.79× faster than clean plain Zig. Neither the 10,000× speed target nor 99% resource reduction was reached. New compilations still run the real compiler. Hits still verify inputs and restore checked outputs.

## Project include directories on an offline worker

On 2027-01-01, [the include-order test](../../scripts/fleetcheck/cinclude_test.go) compared `6d21d17` with `d266d59` and plain Zig. Each round built one stripped AArch64 Linux musl object with `-I early -Ilate`. The source selected a quoted header from the second directory. That header selected an angle-bracket dependency. We edited the dependency, then added an earlier match and finally a sibling beside the source. Fresh plain objects changed at each step. Gust's bytes matched at every step.

All six rounds produced four new compilations on the simulated `gust-1` and two client hits apiece. No retries or pass-throughs occurred. The old route used local compilation. The [mixed Zig/C build graph](../../scripts/fleetcheck/cobjects.go) independently verified `addIncludePath`, placement, cache replay, edits and diagnostic parity on both versions. No live sessions or foreign executable runs were involved.

Local `GUST_TEST_ZIG=zig make check` passed, as did `make smoke` with Zig 0.17.1 and `GUST_ZIG=zig16 make smoke` with Zig 0.16.0. [Search and fallback tests](../../internal/zig/cinclude_test.go) cover deleted inputs, changed search order, an unstaged earlier directory, links and ambiguous options. The focused profile exercised all 79 changed statements. Reproduce the coverage check from the repository root.

```sh
mkdir -p .scratch
scripts/headless.sh env GUST_TEST_ZIG=zig go test -count=1 -covermode=atomic -coverprofile=.scratch/c.cover ./internal/zig ./scripts/fleetcheck -run 'Test(CObject|CInput|CGraph|CFixture|PortableInclude|RelativeC|CCompile|CDirect)'
scripts/headless.sh go run ./scripts/changecheck --base d266d59 --require-full .scratch/c.cover
```

Medians of three rounds per version. Times are milliseconds. Each pair lists the previous local route then the candidate with forced worker routing. Wire bytes count both directions of accepted actions, excluding worker startup. CPU includes the local simulator. RSS is the largest process in KiB.

| Zig | Phase | Plain | Gust wall | Gust CPU | Peak RSS | Candidate wire bytes |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| 0.17.1 | Cold | 55 | 1,876 / 2,712 | 623 / 1,451 | 65,860 / 65,860 | 1,407 |
| 0.17.1 | Clean replay | 63 | 160 / 121 | 79 / 77 | 23,824 / 21,932 | 0 |
| 0.17.1 | Nested header edit | 66 | 195 / 398 | 109 / 222 | 65,860 / 65,860 | 903 |
| 0.17.1 | Earlier directory | 43 | 145 / 348 | 102 / 206 | 65,860 / 65,860 | 852 |
| 0.17.1 | Sibling shadow | 50 | 158 / 346 | 113 / 209 | 65,860 / 65,860 | 851 |
| 0.16.0 | Cold | 31 | 857 / 1,604 | 651 / 1,294 | 103,660 / 63,300 | 1,399 |
| 0.16.0 | Clean replay | 46 | 122 / 88 | 91 / 77 | 24,160 / 24,104 | 0 |
| 0.16.0 | Nested header edit | 31 | 108 / 219 | 105 / 199 | 63,300 / 63,300 | 897 |
| 0.16.0 | Earlier directory | 33 | 108 / 225 | 101 / 218 | 63,300 / 63,300 | 847 |
| 0.16.0 | Sibling shadow | 33 | 123 / 227 | 113 / 215 | 63,044 / 63,300 | 848 |

Plain Zig was fastest for this small input. Forced worker setup made cold builds 1.45× and 1.87× as long as the old route. Clean client hits were 1.32× and 1.39× faster than the old route. Only 16 input bytes were sent for each change after 92 initial bytes. Neither 10,000× acceleration nor 99% resource reduction was reached. A miss runs the compiler. A hit checks inputs and restores verified outputs.

Linux x86-64, Go 1.27.5, two logical CPUs, 3 GiB headless memory limit, shared host with other checks running. Each round used fresh Gust stores, a populated Zig global cache and a clean Zig local cache per phase. An initial untrimmed test binary caused a worker retry, and using Zig's implicit cache hid a shadow in the plain reference. The fixture now builds with `-trimpath` and selects an explicit local cache.

Prepare the previous binary in a temporary source tree. Zig 0.17.1 and 0.16.0 must be installed as `zig` and `zig16`.

```sh
base=$(mktemp -d)
git archive d266d59 | tar -x -C "$base"
scripts/headless.sh env CGO_ENABLED=0 go build -C "$base" -trimpath -o "$base/gust" ./cmd/gust
```

Run three comparisons per compiler with the same binary.

```sh
for z in zig zig16; do
    scripts/headless.sh env GOMAXPROCS=2 GUST_TEST_ZIG="$z" go test ./scripts/fleetcheck -run '^TestPortableIncludeOrder$' -count=3 -v -args -c-include-baseline="$base/gust" || exit 1
done
```

Run both mixed graphs with one simulated worker and a newly built Gust.

```sh
make build
for z in zig zig16; do
    scripts/headless.sh env GUST_ZIG="$z" go run ./scripts/fleetcheck --c-objects --workers gust-1 || exit 1
done
```

## Header translation

On 2027-01-01, [Zig 0.17.1 translation caching](../designs/zig-c-code.md#translate-c-headers) cut an unchanged build from **19.4 ms to 9.9 ms**. A header edit took 35% longer. The [fixture](../cookbook/verification.md#zig-translation) installs one translated header with 2,048 extra function declarations. It compares bytes and checks that Gust hits for warm and clean builds and recompiles edits.

| Build | 0.10.0 wall ms | Candidate wall ms | Speed ratio | CPU ms before / after | Peak RSS KiB before / after |
| --- | ---: | ---: | ---: | ---: | ---: |
| Unchanged | 19.40 | 9.91 | 1.96× | 29.73 / 18.98 | 39,316 / 20,135 |
| Delete Zig outputs and cache | 67.97 | 51.18 | 1.33× | 77.24 / 61.13 | 40,815 / 20,558 |
| Edit an included header | 29.56 | 39.96 | 0.74× | 39.15 / 52.29 | 40,932 / 40,783 |

Published 0.10.0 versus the embedded-shim build on Linux x86-64, Ryzen 9 7950X, Go 1.27.5 and a 5 GiB headless limit. Values are medians of three groups of 12 runs after priming, on a shared host. CPU sums user and system time. Maximum resident size measures the largest process for each build. Warm CPU fell 36% and peak RSS fell 49%. Neither performance target was met. A new translation still runs the compiler in a fresh cache and checks header dependencies. A hit must still verify inputs and restore the generated file.

## Setup, limits & reproduce

32-thread Ryzen 9 7950X, no workers, debug mode; "Clean" deletes `.zig-cache` and `zig-out` (3–5 medians for small program; 1–2 sandboxed offline runs for packages). Small single-host samples; Zig debug builds match byte-for-byte only where plain Zig is deterministic ([exclusions](../designs/zig-c-code.md#what-stays-with-zig)). Verify via `make ccodecheck` ([verification.md](../cookbook/verification.md)).
