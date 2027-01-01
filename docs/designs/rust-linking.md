---
kind: design
topic: opt-in native Rust linking
audience: contributors
status: in progress
---

# Native Rust links

## Goal

Apply [linker selection](linking.md) to native Linux x86-64 Rust binaries without editing Cargo configuration, changing rustc arguments or replaying a link from a worker cache.

## Current behavior

Gust wraps Cargo with installed cache tools or a worker coordinator. Those routes can see rustc arguments. Only rustc knows the actual link command. The [compiler probe](../research/rust.md#native-linker-selection) found a prefixed GCC driver and system LLD.

## Design

Use three checks.

1. For Cargo, inspect resolved rustc arguments through a temporary outer `RUSTC_WRAPPER` only when Cargo has no explicit wrapper. Pass compiler queries, libraries and unsupported actions to the previous route. For direct `gust rustc`, inspect the arguments before delegation. Keep accelerated links local. Skip custom linkers, link arguments, LTO, response files, foreign targets and unsupported code generation options.
2. Give just the accepted rustc process temporary aliases for its native C driver on `PATH`. These names execute Gust's Go coordinator. Remove that directory before finding the real driver. Require the native rustlib search path and expected GNU link shape, reject ambiguous selections and remove only rustc's default LLD selection from the candidate. Let the shared selector probe the driver, run the candidate and retain the exact original arguments for fallback.
3. Stage the candidate in a private sibling directory before publication. Check the native ELF type, machine and dynamic version requirements. Reject [unused library versions](../research/rust.md#runtime-version-requirements) with no matching relocation except the verified TLS relaxation. Skip Wild's incompatible dynamic bindings. Publish by rename only on success. Otherwise run the original command against its original output path.

The compiler sees the alias directory in `PATH`. Programs embedding compiler environment variables can observe it. Keep Cargo, build scripts and other child tools outside that path. Rustc captures linker stderr, so forward trace events independently to the invoking Gust process. Never send alias paths or the fast link command to a worker.

## Settings

`GUST_LINKER` uses the [shared settings](linking.md#settings). Rust `auto` tries LLD, mold and Wild in that order. Disabled by default and with `--no-cache`. Changing the preference takes effect on the next actual link. Leave Cargo's freshness decisions intact.

### Preserve a self-contained LLD selection

For `auto` or `lld`, recognize only [rustc's paired driver options](../research/rust.md#bundled-lld) with one absolute native rustlib directory and its matching `bin/gcc-ld` prefix. Explicit rustc linker arguments still bypass selection. Require a native GCC driver, native executable `ld.lld` and `rust-lld`, and a GCC lookup resolving the exact prefixed entry. Never look up a substitute LLD on PATH for this case.

Probe C and C++ with the same prefix, LLD banner and native execution checks. Key the successful probe on the driver, both linker files and the existing environment inputs. Preserve the prefix on the staged candidate and the complete original command on retry. If any bundled check is unsupported, return the untouched command to the original driver. Verify a real self-contained rustc invocation with a deliberately unusable system linker, a failed link and an explicit driver choice.

## Failure handling

Preserve explicit settings and fall back to the ordinary route if aliases cannot be prepared. If an accelerated command fails, the [shared retry](linking.md#failure-handling) runs the original driver before returning its diagnostics to rustc. Cancellation stops retries. A missing explicitly requested linker must fail visibly on an eligible link.

## Implementation steps

1. Test filters against resolved rustc arguments and real driver command shapes.
2. Connect Cargo, direct rustc, opt-in aliases, probes and trace forwarding.
3. Verify real Cargo output, fallback and performance.

## Checks

Run an offline Rust program calling a native C library. Compare behavior, required symbols, dynamic dependencies and hardening with plain Cargo. Assert linker choice, no-op rebuilds, custom selections, failures, fallback and direct rustc behavior. Keep cross probes compile-only.

## Measurement

Compare ordinary Cargo, unchanged Gust and forced LLD, mold and Wild. Report repeated edit wall time, CPU and peak RSS with the installed default. No timing gates.

## Out of scope

Changing Cargo fingerprints, replacing custom wrappers, LTO, remote fast links, foreign targets and non-GNU toolchains.
