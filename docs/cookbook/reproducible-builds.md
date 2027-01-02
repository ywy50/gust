---
kind: cookbook
topic: reproducible builds
audience: users, contributors, maintainers
---

# Reproducible builds

[reproducible-builds.org](https://reproducible-builds.org/) compatibility is non-negotiable for Gust and the builds it accelerates.

## Specifications supported

| Spec / feature | Behavior |
| --- | --- |
| [`SOURCE_DATE_EPOCH`](https://reproducible-builds.org/specs/source-date-epoch/) | Validated in [`internal/repro`](../../internal/repro/repro.go) as ASCII decimal in `[0, 2^63-1]`. Included in [Zig keys](../../internal/zig/plan.go): `gust-zig-lib-v5` for [libraries](../designs/zig-workers.md#static-library-member-paths), `gust-zig-c-object-v2` or `gust-zig-c-object-search-v1` for [portable C objects](../designs/zig-workers.md#first-worker-route-for-zig-c-objects), `gust-zig-foreign-v6` for Linux client C and system-library compiles, and `gust-zig-v4` otherwise. Forwarded to local and remote Zig, isolated from worker env. Malformed values (including `""`) pass through to preserve compiler diagnostics and exit codes. Preserved unchanged for Make, Ninja, CMake, Cargo, C/C++, and `rustc`. |
| [`BUILD_PATH_PREFIX_MAP`](https://reproducible-builds.org/specs/build-path-prefix-map/) | Parser, encoder (`%`→`%#`, `=`→`%+`, `:`→`%.`), and right-to-left applier in [`internal/repro`](../../internal/repro/repro.go). Preserved verbatim for traditional tools; never sent to remote Zig workers (contains local paths; unread by Zig 0.16/0.17). |
| Prefix-map flags | `-ffile-prefix-map`, `-fdebug-prefix-map`, `-fmacro-prefix-map`, and `--remap-path-prefix` pass through unchanged to GCC, Clang, `rustc`, `ccache`, and `sccache`. With `--remap-path-prefix`, Gust can reuse a Rust library [in another folder](traditional.md#the-same-code-in-another-folder) under a `gust-rust-shared-v1` key. Its own C and C++ cache does not do this for the GCC and Clang options, so the same code compiles once per folder. |
| Env & output normalization | Zig runs with `LC_ALL=C` and validated `SOURCE_DATE_EPOCH`. The compiler keeps the caller's `TZ`, including an unset `TZ`, so `__DATE__` and `__TIME__` match plain Zig. Cached outputs use fixed modes (`0644`/`0755`, independent of `umask`); manifests and walks sort lexically. |
| Nondeterministic flags | Zig `--build-id=uuid` passes through uncached. |

## Verify reproducible builds

```mermaid
flowchart TD
    accTitle: Verify reproducibility by comparing artifact bytes
    Inputs([Same pinned source, toolchain, and flags]) --> A[Build in environment A]
    Inputs --> B[Build in environment B]
    A --> HA[Hash artifact A]
    B --> HB[Hash artifact B]
    HA --> Compare{SHA-256 hashes match?}
    HB --> Compare
    Compare -->|Yes| Pass([Byte-for-byte match])
    Compare -->|No| Diagnose[Inspect differences with diffoscope]

    classDef control fill:#e0f2fe,stroke:#0369a1,color:#0c4a6e,stroke-width:2px;
    classDef verified fill:#ccfbf1,stroke:#0f766e,color:#134e4a,stroke-width:2px;
    classDef diagnose fill:#ffedd5,stroke:#b45309,color:#78350f,stroke-width:2px;
    class Inputs,A,B,HA,HB control;
    class Compare,Pass verified;
    class Diagnose diagnose;
```

Compares SHA-256 hashes (never timing) across two differently named directories with varied `TZ`, `LC_ALL`, `LANG`, and `umask`, printing `diffoscope` output on mismatch:

```sh
make reprocheck
```

Verify Gust itself builds bit-for-bit identically from two clones of `HEAD` (including embedded Zig shim; `--all-targets` covers all four release binaries; `--no-traditional` runs Zig checks only; `--zig PATH` selects Zig):

```sh
scripts/headless.sh go run ./scripts/reprocheck --self
scripts/headless.sh go run ./scripts/reprocheck --self --all-targets
```

## Verified Zig 0.17.1 reproducibility matrix

Measured with `diffoscope` across two build dirs, `TZ` (`UTC` vs `Pacific/Auckland`), `LC_ALL` (`C` vs `C.UTF-8`), and `umask` (`0022` vs `0077`):

| Mode | Plain Zig across paths | Gust cold vs plain | Gust cross-path hit | Gust worker (different dir) |
| --- | --- | --- | --- | --- |
| `build-obj -Osmall` | Identical with equal [thread counts](#known-upstream-compiler-limitations) | Identical | Identical (hit) | Identical |
| `build-obj -Osafe -fstrip` | Identical with equal [thread counts](#known-upstream-compiler-limitations) | Identical | Identical (hit) | Identical |
| `build-obj -Ofast -fstrip` | Identical with equal [thread counts](#known-upstream-compiler-limitations) | Identical | Identical (hit) | Identical |
| `build-obj -Odebug -fstrip -j1` | Identical | Identical | Identical (hit) | Identical |
| `build` graph `-Doptimize=small` | Identical | Identical | Identical (4/4 hits) | Eligible |
| Unstripped `-Odebug`/`-Osafe`/`-Ofast` | Differs | Local matches plain | Local key ignores cwd | Differs (worker cwd in DWARF) |
| `-Odebug -fstrip` without `-j1` | Differs (same dir) | Upstream nondeterministic | Upstream nondeterministic | Upstream nondeterministic |

### Known upstream compiler limitations

- **Fil-C 0.687 musl** produced different `.text` sections across repeated plain builds of zlib 1.4's `test/example.c` with `-O3`, even with a fixed `SOURCE_DATE_EPOCH`. A repeat of a plain `-O0 -g` build also changed `deflate.o`. A verified hit preserves the original compilation's bytes.

- **Unstripped Zig artifacts embed paths:** Zig 0.17.1 embeds cwd, Zig lib path, and global cache path in `DW_AT_comp_dir`. Use `-fstrip` or `-Osmall` for path-independent builds, or `--local`/`--no-cache` when local `DW_AT_comp_dir` is required.
- **Zig `-Odebug` without `-j1`:** Parallel semantic analysis assigns `__anon_XXXX` suffixes nondeterministically even in one directory; pass `-j1` with `-Odebug -fstrip`.
- **Zig release objects depend on the number of compiler threads.** With `-Osafe`, `-Ofast` or `-Osmall`, plain `zig build-obj -fstrip` gives one file with `-j1` or a single CPU and another with more threads. Only the numbers in internal names such as `.L__anon_15800` differ. On two busy CPUs, 60 identical builds gave four different files. A cached or worker object can therefore differ from a local one in these numbers. Pass `-j1` for the same object everywhere. Stripped programs and shared libraries were identical with 1, 2, 4 and 16 threads.
- **Zig release static libraries differ in every build.** With `-Osafe`, `-Ofast` or `-Osmall`, plain `zig build-lib` for Linux stores the random name of a temporary directory, such as `c/tmp/eefd1587a6f85ce1/demo_zcu.o`, even with `-j1`. A cache hit returns the first library unchanged.
- **GCC/Clang/`rustc` and `BUILD_PATH_PREFIX_MAP`:** GCC 16.2.1, Clang 23.1.7, Zig 0.17.1 (`zig cc`), and `rustc` 1.101.0 ignore `BUILD_PATH_PREFIX_MAP`; pass `-ffile-prefix-map`/`-fdebug-prefix-map` or `--remap-path-prefix`. Gust preserves `BUILD_PATH_PREFIX_MAP` for tools that translate it.
- **`ccache` `SOURCE_DATE_EPOCH`:** Verified on `ccache` 4.14.2—distinct values (`1000` vs `2000`) yield distinct GCC-matching objects; malformed/empty values fail as GCC expects.

## Running with `reprotest` and `diffoscope`

Works in either nesting order:

```sh
reprotest 'gust --local zig build -Doptimize=small' 'zig-out/bin/*'
reprotest 'gust make -j4' 'build/*'
gust --local reprotest 'zig build -Doptimize=small' 'zig-out/bin/*'
gust reprotest 'make -j4' 'build/*'
```

On local (`null` server) runs, `gust reprotest` injects private `PATH` wrappers for C/C++ (reusing the native shim), `zig` (forwarding `--local`, `--trace`, `--trace=json`, `--workers`, `--via`, and resolving `GUST_CACHE_DIR` before `reprotest` varies `HOME`), and `cargo`/`rustc` (if `sccache` is installed and not `--local`). All `reprotest` variations reach compilers unchanged, and explicit `gust` inside the build command avoids recursion. Non-`null` virtual servers (`chroot`, `qemu`, `lxc`, `ssh`, ...), `--help`, `--version`, and `--no-cache` pass through unmodified. Use a fresh cache or `--local` for unstripped Zig debug targets.

## Reproducing Gust releases

[`scripts/build.sh`](../../scripts/build.sh) sets `LC_ALL=C`, `TZ=UTC`, `GOENV=off`, `GOWORK=off`, `GOFIPS140=off`, empty `GOFLAGS`, and `GOTOOLCHAIN` from `go.mod`, builds the embedded Zig shim with `-Osafe -fsingle-threaded -fstrip -fPIE -mcpu baseline`, and builds Go with `CGO_ENABLED=0 GOAMD64=v1 GOARM64=v8.0 go build -trimpath`. [`scripts/release`](../../scripts/release/main.go) pins Go `1.27.5`, sorts `checksums.txt`, and writes `build-info.json` without host paths, timestamps, or usernames. Verify tagged releases via `scripts/reprocheck --self --all-targets`, `sha256sum -c checksums.txt`, and `diffoscope`.
