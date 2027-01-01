---
kind: report
topic: Native C and C++ link times and ELF behavior
audience: contributors
date: 2027-01-01
---

# Linking native Linux programs

On the largest GCC debug workload, the fastest eligible link through Gust was **5.47× faster** than the default driver with [implicit LTO checks](#after-implicit-lto-checks), compared with 6.1× in the earlier run. The same choice changed program behavior on two other inputs. Keep the project linker by default and restrict [opt-in selection](../designs/linking.md) to compatible links.

## Reproduce the checks

The [Linux test](../../scripts/linkcheck/link_test.go) uses installed GCC, G++, Clang, Clang++, ar, LLD, mold and Wild. Put the linkers on PATH under their driver names, including `ld.wild` and `wild`. To compare the drivers directly, run this from the repository root.

```sh
scripts/headless.sh go test -timeout 8m -v -count=1 ./scripts/linkcheck -link-drivers=gcc,clang -linkers=lld,mold,wild -link-sizes=1,64,512 -link-rounds=4
```

To include Gust's local driver selection, use a Gust build with native linking enabled. The default column still runs the unwrapped driver. Each alternative must identify itself and emit the expected trace. A silent retry fails the test.

```sh
scripts/headless.sh go test -timeout 8m -v -count=1 ./scripts/linkcheck -link-drivers=gcc,clang -linkers=lld,mold,wild -link-sizes=1,64,512 -link-rounds=4 -link-gust="$(command -v gust)"
```

Without flags, the ordinary Go suite checks the default GCC route when installed. The explicit matrix requires all named tools. Only native Linux x86-64 and AArch64 outputs are eligible to run.

## Four rotated rounds

Linux x86-64, Ryzen 9 5950X, Btrfs, GCC 16.2.1, Clang 23.1.7, GNU ld 2.47, LLD 23.1.7, mold 3.0.0 and Wild 0.11.0. Go 1.27.5, `GOMAXPROCS=8`, 9 GiB headless limit, selection revision `6223077`. Medians are milliseconds. Each cell for an alternative shows **direct / through Gust**. The two default values are the plain driver in the respective runs. Other jobs shared the host.

| Driver | Extra objects | Extra debug info | GNU ld | LLD | mold | Wild |
| --- | ---: | --- | ---: | ---: | ---: | ---: |
| G++ | 1 | No | 29.97 / 30.75 | 14.89 / 18.42 | 22.97 / 25.42 | 7.55 / 11.67 |
| G++ | 1 | Yes | 30.66 / 30.81 | 15.34 / 17.99 | 23.81 / 25.29 | 8.05 / 11.15 |
| G++ | 64 | No | 45.25 / 45.61 | 19.19 / 23.93 | 33.61 / 36.58 | 9.65 / 14.35 |
| G++ | 64 | Yes | 50.31 / 52.42 | 20.54 / 25.91 | 36.70 / 39.78 | 10.80 / 15.24 |
| G++ | 512 | No | 162.60 / 164.04 | 52.13 / 62.29 | 48.37 / 54.68 | 23.04 / 30.54 |
| G++ | 512 | Yes | 215.34 / 214.64 | 62.16 / 72.56 | 51.54 / 55.40 | 25.47 / 35.21 |
| Clang++ | 1 | No | 38.41 / 37.66 | 24.06 / 37.51 | 33.48 / 45.52 | 17.77 / 30.91 |
| Clang++ | 1 | Yes | 36.93 / 38.52 | 23.79 / 37.74 | 31.69 / 44.56 | 18.23 / 31.82 |
| Clang++ | 64 | No | 53.44 / 53.13 | 28.34 / 42.72 | 38.57 / 55.08 | 18.92 / 33.26 |
| Clang++ | 64 | Yes | 58.52 / 57.79 | 30.03 / 44.53 | 42.61 / 58.79 | 20.80 / 34.98 |
| Clang++ | 512 | No | 165.14 / 165.66 | 60.60 / 78.86 | 51.39 / 71.63 | 31.71 / 47.61 |
| Clang++ | 512 | Yes | 218.68 / 215.79 | 68.92 / 85.04 | 60.83 / 79.08 | 38.99 / 54.82 |

The small Clang++ links regressed with mold through Gust. The measurements exclude object compilation and first-time driver probes. Extra inputs are distinct names for identical relocatables with 128 referenced local functions each. The test removes the executable between links and checks every constructor ran. Real source diversity, cold disk reads, project-specific libraries and initial setup can change the ranking.

On the 512-object G++ debug case the default consumed 212.8 ms CPU and peaked at 79,322 KiB. LLD through Gust consumed 232.7 ms CPU and peaked at 135,542 KiB. Output sizes were 18,069,688 bytes for GNU ld and 18,614,968 to 18,627,472 bytes for the alternatives. Process accounting misses detached work, especially for mold and Wild. The reported CPU and peak RSS are therefore insufficient to establish whole-build resource savings. These runs do not establish a 10,000× speedup or 99% resource reduction.

## After implicit LTO checks

After adding object and archive inspection in `ddc5648`, four rotating rounds on the same Linux x86-64 host gave these median times for a native C++ link with 512 extra debug objects. The baseline ran the driver directly with GNU ld 2.47. Accelerated runs included Gust. The fixture verified ELF metadata, symbols, execution and the constructor count.

| Driver | Plain | LLD 23.1.7 | mold 3.0.0 | Wild 0.11.0 |
| --- | ---: | ---: | ---: | ---: |
| G++ 16.2.1 | 204.0 ms | 68.4 ms | 58.8 ms | 37.3 ms |
| Clang++ 23.1.7 | 206.6 ms | 86.8 ms | 81.8 ms | 56.8 ms |

The best ratio was 5.47×. Recorded G++ peak RSS fell from 79,688 to 15,778 KiB with Wild, about 80%. The counters can miss detached linker work. These results establish neither a 10,000× speedup nor a 99% resource reduction. A fresh compilation still runs the real compiler. Cache hits still validate inputs and restore verified outputs.

The [native Rust fixture](rust-links.md) used LLD by default and saw no gain from explicit selection. The [diagnostic checks](../contracts/cli.md#installation-check) test compatibility independently of the timings.

## Rejected substitutions

Two shared libraries and a PIE exercise TLS, weak imports, constructor order, exception unwinding, versioned symbols, duplicate archive basenames and dynamic search paths. Check application symbols, interpreter, dependencies, SONAME, RUNPATH, RELRO, non-executable stack, build ID and observed output against the default. A separate executable repeats one object name and requires its constructor twice.

Wild 0.11.0 weakened a strong undefined reference to a weak shared-library definition. It also coalesced repeated object paths and ran a constructor once. Direct mode uses the original linker for those cases. Add `-link-raw-wild` to expose the incompatibility directly. Instrumented mode requires the corresponding default-linker trace and unchanged behavior. No timing threshold can override a failed check.

## Concurrent native links

On 2027-01-01 two simultaneous C++ links used LLD 23.1.7 and an identical precompiled C object with 32 MiB of initialized data. Six paired rounds alternated order on Linux x86-64, GCC 16.2.1, Clang 23.1.7 and Go 1.27.5 with two CPUs and a 3 GiB cgroup. Both routes used warm probes and empty output paths. The [fixture](../../scripts/linkcheck/memory_test.go) checked each linker banner, trace without retry, executable hash and exit status.

| Driver and revision | Median pair ms | Sum of CPU ms | Peak simultaneous linkers | Peak summed linker RSS KiB |
| --- | ---: | ---: | ---: | ---: |
| G++ before, `d266d59` | 51.125 | 82.151 | 2 | 239,718 |
| G++ scheduled, `139a4ee` | 92.400 | 91.201 | 1 | 122,254 |
| Clang++ before, `d266d59` | 69.542 | 115.685 | 2 | 238,938 |
| Clang++ scheduled, `139a4ee` | 134.961 | 135.815 | 1 | 122,168 |
| G++ repeat before, `d266d59` | 64.211 | 108.921 | 2 | 240,038 |
| G++ with recursive admission, `6984a09` | 113.436 | 112.266 | 1 | 121,798 |
| Clang++ repeat before, `d266d59` | 91.821 | 154.582 | 2 | 239,674 |
| Clang++ with recursive admission, `6984a09` | 150.724 | 165.238 | 1 | 121,790 |

Each column is the median of the paired launches. Peak counts and RSS sample LLD processes every 2 ms, can miss short peaks and can double-count shared pages. They exclude drivers, file cache and other work. Under pressure, sampled peak RSS fell 49.0% for G++ and 48.9% for Clang++. Wall time grew 1.81× and 1.94×. After adding recursion protection, repeating the six rounds with the full test suite sharing the host reduced sampled RSS by 49.3% and 49.2%. Wall time grew 1.77× and 1.64×. The [admission rule](../designs/linking.md#memory-pressure-on-c-and-c-links) trades parallelism for lower concurrent memory use. Neither stretch target was reached.

The [admission tests](../../internal/linker/memory_test.go) verified separate driver processes, cancellation, recursive calls, retry and unavailable locks. The ordinary project linker and compile-only routes created no admission file. Real GCC and LLD held an exclusive lock under 3 GiB and a shared lock under 6 GiB. Different cache directories do not coordinate. A single large link can still exhaust memory.

The [argument-limit regression](../../internal/linker/argmax_linux_test.go) finds the largest accepted payload using the current Linux stack and environment. At `902190b` the extra marker prevented even the original driver from starting and Gust returned 126. The fix released the lease and ran the unmarked command successfully. Retry, cancellation, recursive admission and linker race tests passed, with all 78 changed statements covered against `d266d59`.

Local checks for `6984a09` passed with `GUST_TEST_ZIG=zig make check`, Zig 0.17.1 smoke, traditional smoke and the GCC and Clang ELF fixture with LLD using Go-only and embedded builds. Both Darwin targets cross-compiled with Go and were inspected without execution. The updated race tests in `d7a2eeb` covered all 75 changed statements against `d266d59`. Repeat the pressure and lock checks on Linux with GCC and LLD installed.

```sh
GUST_HEADLESS_MEMORY=3G scripts/headless.sh go test -count=1 -race -v ./internal/linker
GUST_HEADLESS_MEMORY=6G scripts/headless.sh go test -count=1 -v -run '^TestNativeLinkLease$' ./internal/linker
```

To repeat with a Go-only baseline at `.scratch/baseline` built from `d266d59`, use a host with cgroup v2, a systemd user session and CPUs 0 and 1 available.

```sh
scripts/headless.sh go build -trimpath -o .scratch/candidate ./cmd/gust
GOMAXPROCS=2 GUST_HEADLESS_MEMORY=3G scripts/headless.sh taskset -c 0-1 go test -count=1 -timeout=120s -v ./scripts/linkcheck -run '^TestConcurrentLinkMemory$' -args -link-drivers=gcc,clang -link-rounds=6 -link-memory-baseline="$PWD/.scratch/baseline" -link-gust="$PWD/.scratch/candidate"
```

## Archive order

The [driver regression](../../internal/traditional/linker_test.go) compares native GCC and Clang against Gust. It needs Linux, GNU `ar`, LLD and the compiler drivers. Check that both driver subtests ran.

```sh
scripts/headless.sh go test -count=1 -v -run '^TestNativeArchiveOrder$' ./internal/traditional
```

On 2027-01-01, Linux x86-64, GCC 16.2.1, Clang 23.1.7, GNU ld 2.47, LLD 23.1.7. The [unprotected route](../research/cpp-and-linkers.md#archive-search-order) failed three cases per driver at `454c8b6`. At `e83e7af` the same cases passed for `auto`, `lld`, `mold` and `wild`. The guard ran before probing any candidate. Only LLD was installed.

| Inputs | Before with automatic LLD | After | Plain driver |
| --- | --- | --- | --- |
| First archive, caller, second archive | Program returned 1 | Program returned 2 | Program returned 2 |
| First archive, caller | Link succeeded | Original error and exit 1 | Undefined reference, exit 1 |
| Named archives around a wrapper in a response file | Program returned 1 | Program returned 2 | Program returned 2 |

With explicit LLD, the caller followed by a single archive returned 2 and a whole archive followed by its caller returned 1, matching plain builds. Both traces confirmed LLD without retry. These tests cover explicit driver inputs. They do not establish equivalence for all runtime libraries a driver may add.

At `6d3cdbb`, Go 1.27.5 and Zig 0.17.1 passed `GUST_TEST_ZIG=zig make check`, `make smoke`, `make traditional-smoke` and `make shimcheck`. The [strict coverage check](../cookbook/verification.md#review-test-coverage) exercised all 39 changed statements against `0a1055b` and all of `internal/linker`. The first handbook check flagged an unassigned roadmap item. Linking the passing tests and closing the item resolved it.

The native matrix also passed with both driver families and the embedded shim. Reproduce the compatibility check with an existing native build.

```sh
scripts/headless.sh go test -count=1 -timeout 120s -v ./scripts/linkcheck -link-drivers=gcc,clang -linkers=lld -link-sizes=1,16 -link-rounds=2 -link-gust="$PWD/bin/gust"
```
