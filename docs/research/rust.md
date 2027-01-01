---
kind: research
topic: Rust compilation caching
audience: contributors
date: 2026-12-31
---

# Caching and distributing Rust compilations

## Unreported procedural macro inputs

On 2027-01-01 the [Rust Reference](https://doc.rust-lang.org/reference/procedural-macros.html) describes procedural macros as code executing at compile time with access to compiler resources. A successful dependency scan cannot prove that a macro never consulted a private input.

Reproduced at `ca0b62a` with a two-crate offline release workspace on Linux x86-64. A macro expanded `std::env::var("FIXTURE_NUMBER")` or a default value of 1. The client value was 2. Plain Cargo printed 2. A forced worker printed 1 and clean replay printed 1 again. Selecting the consumer with `GUST_RUST_LOCAL_PACKAGES` restored 2. The sandbox correctly excluded the private environment, but the action was ineligible for distribution. A successful remote exit gave no reason to retry.

Sources read 2026-12-31: [sccache Rust docs](https://github.com/mozilla/sccache/blob/main/docs/Rust.md) & `src/compiler/rust.rs`, [Cargo source](https://github.com/rust-lang/cargo), [rustc book](https://doc.rust-lang.org/rustc/).

| Finding | Implication for Gust |
| --- | --- |
| `rustc` emits staticlibs without system linker (`sccache` caches them) | Staticlibs are eligible |
| `sccache` excludes `CARGO_MAKEFLAGS`, `CARGO_TARGET_DIR`, `CARGO_BUILD_*`, `CARGO_REGISTRIES_*` | Exclude too (**registry vars hold tokens—never send to workers**) |
| Dep-info distinguishes unset vs empty env vars | Preserve distinction in key |
| Proc-macro dependency tracking APIs are unstable | Stable macros can read unreported files |
| `sccache` runs `rustc` dep-info scan before every compile | Enables cold-machine hits |
| Cargo unblocks dependents on `.rmeta` artifact message | Prioritize `.rmeta` delivery |
| `--remap-path-prefix` breaks on paths containing `=` | Mark ineligible |
| Generated files may embed absolute paths | Mirror exact client paths on workers |
| Without a jobserver, `rustc` uses all host CPUs | Worker must supply concurrency control |
| Distro `rustc` uses `/usr/lib` | Hash only `rustc`, its loaded libs, and `rustlib` |
| Cargo honors `RUSTC_WRAPPER`, `CARGO_BUILD_RUSTC_WRAPPER`, `build.rustc-wrapper` | Respect all three |
| Official manifests share the download server | Pin checksums in Gust |

**Upcoming Cargo changes:** 1.103 (est. March 2027) stops embedding metadata in libs by default (must support flag); 1.100 changed build-dir layout (test both); 1.99+ disables incremental under `CI`. Cargo has no built-in replacement cache.

## Not verified

Cross-host `.rmeta` byte identity (needs test in [rust-workers.md](../designs/rust-workers.md)); share of crates using proc macros.

## Native linker selection

Sources checked 2027-01-01.

| Primary source | Boundary |
| --- | --- |
| [Rust 1.90 release notes](https://blog.rust-lang.org/2025/09/18/Rust-1.90.0/), [rustc code generation options](https://doc.rust-lang.org/rustc/codegen-options/index.html#linker-features) | The x86-64 GNU/Linux target tries LLD. rustc passes `-fuse-ld=lld` to its C driver, can retry without it and puts user link arguments last. A single LLD flag at the driver cannot prove user intent. |
| [Cargo target configuration](https://doc.rust-lang.org/cargo/reference/config.html#targettuplelinker) | Triple and cfg selectors, including `CARGO_TARGET_<tuple>_LINKER`, reach rustc as `-C linker`. Inspect the effective rustc invocation after Cargo resolves target and flags. |
| [Cargo compiler wrappers](https://doc.rust-lang.org/cargo/reference/environment-variables.html#environment-variables-cargo-reads) | Cargo passes the compiler as the wrapper's first argument. Workspace wrappers affect artifact names. Respect explicit wrappers, including the empty override. |

Local probe with Arch Rust 1.100.1 and GCC 16.2.1 on x86-64 Linux used `rustc --print link-args` on a minimal program. The default was `x86_64-linux-gnu-gcc -m64` with `-fuse-ld=lld` and system LLD. Explicitly setting `-Clinker` to that same driver removed the LLD flag. Replacing rustc's linker setting can therefore change the fallback. Bundled LLD and additional distributions need separate checks.

### Runtime version requirements

Checked 2027-01-01 with `readelf -W --dyn-syms`, `readelf -Wr` and `readelf --version-info` on the same minimal Rust executable. All three candidates ran on the build host and had 64 distinct versioned relocation names. [mold 3.0.0](https://github.com/rui314/mold/releases/tag/v3.0.0) retained an unused `GLIBC_2.39` requirement for `pidfd_getpid` and `pidfd_spawnp`. LLD 23.1.7 stopped at `GLIBC_2.34`. A discarded C function calling `puts` also left an unused import with mold and `--gc-sections`. Wild 0.11.0 changed dynamic symbol bindings, including `close` from global to weak.

Use [Go ELF dynamic symbols and version requirements](https://pkg.go.dev/debug/elf#File.DynamicVersionNeeds) and the relocation symbol indices to detect versions required only by discarded imports. Go omits symbol zero from `DynamicSymbols`. Version names are scoped to their library.

One verified exception is `__tls_get_addr@GLIBC_2.3` from `ld-linux-x86-64.so.2`. Both the original and explicitly selected LLD programs retained that import without a relocation. [LLD's x86-64 TLS relaxation](https://github.com/llvm/llvm-project/blob/main/lld/ELF/Arch/X86_64.cpp#L724-L760) can replace the call with direct thread-local access. Checked 2027-01-01.

### Bundled LLD

Checked 2027-01-01. The [rustc book](https://doc.rust-lang.org/rustc/codegen-options/index.html#link-self-contained) describes the native x86-64 Linux GNU self-contained linker. Rustc supplies a driver prefix and `-fuse-ld=lld`. The [Rust LLD wrapper](https://github.com/rust-lang/rust/blob/master/src/tools/lld-wrapper/src/main.rs) dispatches GNU invocations from `gcc-ld/ld.lld` to the adjacent `../rust-lld`. [GCC's directory options](https://gcc.gnu.org/onlinedocs/gcc/Directory-Options.html) give `-B` precedence over PATH for subprograms and also affect library searches. Removing that prefix can select a different linker or lose an installed linker entirely.

Arch Rust 1.100.1 uses system LLD by default. A local `--print link-args` probe with test-only `RUSTC_BOOTSTRAP=1`, `-Z unstable-options` and `-C link-self-contained=+linker` emitted a joined `-B` pointing at the native target's `bin/gcc-ld`. GCC 16.2.1 resolved `ld.lld` there with `-print-prog-name=ld.lld`. The installed Rust linker entries are symlinks to the distribution's LLD. The upstream two-file installation needs separate qualification. The compiler rejects explicit `+linker` without the unstable option on this distribution.

## Cargo jobs and sysroot selection

Checked 2027-01-01.

- [Cargo's environment](https://doc.rust-lang.org/cargo/reference/environment-variables.html) distinguishes an unset wrapper from an empty override. Workspace wrappers can change artifact names. Preserve both settings, including empty values.
- [Cargo build](https://doc.rust-lang.org/cargo/commands/cargo-build.html#miscellaneous-options) accepts positive, negative and default job counts. Cargo owns parallelism even when the client's CPUs cover every job. A cache lookup requires no idle worker.
- [The rustc book](https://doc.rust-lang.org/rustc/command-line-arguments.html#--sysroot-override-the-system-root) describes sysroot crate lookup and `--extern` candidates. A Linux x86-64 rustc 1.100.1 binary dependency scan of a library returning a constant selected 107 MiB of metadata from a 378 MiB target library directory. Uploading the whole directory would include unrelated compiler and sanitizer artifacts.
- [The worker](../../internal/worker/slots.go) locks missing digests in order. [The stream](../../internal/worker/wire.go) allows one missing-input request per exchange. A cold runtime and the selected standard files can share one request, with per-file verification and no changes to the Cargo action key.

## Concurrent link memory

Checked 2027-01-01.

- [Cargo profile LTO](https://doc.rust-lang.org/cargo/reference/profiles.html#lto) can request full graph ThinLTO even when codegen uses one unit. Inspect the actual `-C lto=thin` and `--emit` arguments because dependencies and compiler probes can use different modes.
- [Linux procfs](https://www.kernel.org/doc/html/latest/filesystems/proc.html) exposes proportional set size (PSS) in `smaps_rollup`. It apportions shared resident pages between processes. Summed RSS counts shared pages repeatedly. The per-thread `children` file lists only direct children and can miss processes exiting during enumeration. Periodic samples can miss short peaks and read processes at slightly different instants.
