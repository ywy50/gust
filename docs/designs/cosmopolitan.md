---
kind: design
topic: Cosmopolitan toolchain support
audience: contributors
status: implemented
---

# Cache Cosmopolitan builds transparently

## Goal

Support `gust` with all eight Cosmopolitan drivers (`cosmocc`, `cosmoc++`, `unknown-unknown-cosmo-cc/c++`, `x86_64-unknown-cosmo-cc/c++`, `aarch64-unknown-cosmo-cc/c++`) directly and inside `make`, `ninja`, and `cmake`, caching verified multi-architecture objects without project edits or `ccache`.

## Current behavior

[`gust cosmocc`](../cookbook/traditional.md#cosmopolitan-cosmocc) and the other seven Cosmopolitan drivers cache verified multi-architecture objects in Gust's local cache, including inside Make, Ninja and CMake. Hits restore both arch objects and depfiles together.

## Design

`internal/cosmo` backs all eight drivers with `internal/store` via CLI and universal shim:

| Driver | Kind | Language |
| --- | --- | --- |
| `cosmocc`, `unknown-unknown-cosmo-cc` | Fat (`x86_64` + `aarch64`) | C |
| `cosmoc++`, `unknown-unknown-cosmo-c++` | Fat (`x86_64` + `aarch64`) | C++ |
| `x86_64-unknown-cosmo-cc` / `c++` | Single (`x86_64`) | C / C++ |
| `aarch64-unknown-cosmo-cc` / `c++` | Single (`aarch64`) | C / C++ |

### Eligibility

Caches single-source `-c` compiles with recognized flags. Optimization flags are the exact set `-O`, `-O0`, `-O1`, `-O2`, `-O3`, `-Os`, `-Og`, `-Ofast` and `-Oz`. Passes through: links, `-E`/`-M`/`-MM`, `-S`, stdin (`-`), PCH, `@file`, plugins, coverage/profile, `-save-temps`, `-v`, `-MQ` or args with spaces on fat drivers, `BUILDLOG`/`DEPENDENCIES_OUTPUT`/`SUNPRO_DEPENDENCIES`, `-ObjC`, and unknown flags.

Runs real driver without storing when: inputs contain `__DATE__`/`__TIME__`/`__TIMESTAMP__`/`__has_include`/`__has_embed`/`.incbin`/`.include`; `-march=native`/`-mtune=native` or non-color diagnostic formats; missing depfiles, missing output dirs, or non-regular outputs; or inputs/second scan change mid-compile. On a TTY, adds `-fdiagnostics-color=always` (keyed so logs never get terminal color).

### Discovery, key, and storage

1. **Toolchain fingerprint:** Memoized SHA-256 in `<cache>/support/fingerprints/` over `(path, size, mode, mtime, ctime)` of driver, `tlscc`, `fixupobj`, `mktemper`, arch `gcc`/`g++` or `libexec/clang`, and `cc1`/`cc1plus`/`as`.
2. **Per-arch dependency scan:** Never calls `cosmocc -M` (undefines arch macros). Fat compiles run x86_64 and aarch64 backends in parallel with `-M -MF <tmp>` and exact leg defines/`-include libc/integral/normalize.inc`/`-nostdinc`/`-isystem`/`-X*` flags; single-arch runs matching cross compiler with `COSMOS` and mode flags.
3. **Edit safety:** Skips caching if any non-toolchain input has clock macros or changed at/after scan start; rehashes all inputs post-compile before storing.
4. **Key (`gust-cosmo-v1`):** Format tag, driver, fingerprint, cwd, argv, env (`MODE`, `COSMOS`, `SOURCE_DATE_EPOCH`, `CPATH`, `C_INCLUDE_PATH`, `CPLUS_INCLUDE_PATH`, `GCC_EXEC_PREFIX`, `COMPILER_PATH`, `LANG`, `LC_ALL`, `LC_CTYPE`, `LC_MESSAGES`, `LANGUAGE`, `GCC_COLORS`, `CCC_OVERRIDE_OPTIONS`), and sorted `(path, sha256)` inputs.
5. **Storage:** One `store.Result` holds `<out>`, `<dir>/.aarch64/<base>` (fat), optional `<dep>` / `<dir>/.aarch64/<dep>`, and `stdout`/`stderr` in `Result.Reply`. Hits verify blobs, create `.aarch64`, restore atomically, and touch action records; non-zero exits never cache.

### Integration

- `cmd/gust/main.go` dispatches `gust-cosmo` symlinks to `app.CosmoShim`.
- `internal/shim/delegate.zig` adds `.cosmo` for all eight drivers and detects Cosmopolitan compilers passed to `gust-cc` (CMake), forwarding to `GUST_INTERNAL_TRAD_COSMO` without `ccache`/`sccache`.
- `internal/traditional` creates Make/Ninja `PATH` shims and persistent CMake launchers even without `ccache`/`distcc`/`sccache` (outside Gust, runs original compiler directly).

## Settings

No new env vars; honors `GUST_CACHE_DIR`, `GUST_TRACE`, `--trace`, `--trace=json`, and `--no-cache`.

## Failure handling

Unsupported calls, scan/layout errors, or corrupt cache entries fall back to the real driver; non-zero exits return verbatim uncached; mid-compile edits keep compiler output without caching; CMake launchers outside Gust execute the original compiler directly.

## Implementation steps

1. Record Cosmopolitan research and design.
2. Implement `internal/cosmo` (driver detection, option parsing, fingerprinting, parallel two-leg scans, multi-output store, unit tests).
3. Wire CLI, `gust-cosmo`, `internal/traditional`, `gust doctor`, and `delegate.zig`.
4. Add `examples/cosmopolitan` and `make cosmocheck`.
5. Update docs and verify with `make check`, `make shimcheck`, `make traditional-smoke`, and `make cosmocheck`.

## Checks

Unit tests in `internal/cosmo`, `delegate.zig`, `internal/traditional`, and `internal/app`; end-to-end `make cosmocheck` verifying byte parity, fat/depfile restoration, arch/shadowed header invalidation, `cosmoc++`, cross drivers, Make/Ninja/CMake, and plain CMake rebuilds.

## Measurement

Compare cold vs warm builds on `examples/cosmopolitan` and multi-file fixtures via `make cosmocheck` and `--trace=json`.

## Out of scope

Remote worker execution, APE link (`apelink`) caching, `binfmt_misc`/Wine execution.

## Open questions

- Add remote `cosmocc` workers later by shipping the portable APE toolchain bundle?
