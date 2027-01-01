---
kind: research
topic: C and C++ caching, distribution and linkers
audience: contributors
date: 2026-12-31
---

# C and C++ caching, distribution and linkers

Read 2026-12-31. **Tested** = local experiment with GCC 16.2.1, Clang 23.1.7, or `rustc` 1.100.1.

## Finding what a compilation reads

[GCC preprocessor docs](https://gcc.gnu.org/onlinedocs/gcc/Preprocessor-Options.html) confirm `-MD` does not imply `-E` (worker milestone 1 runs GCC dep flags in sandbox for exact quoting/order); [CMake launcher docs](https://cmake.org/cmake/help/latest/prop_tgt/LANG_COMPILER_LAUNCHER.html) confirm Ninja/Make pass compiler + args to the launcher.

| Finding | Source | Implication |
| --- | --- | --- |
| `gcc -M` omits `__has_include`-only files (Clang includes them) | Tested, [Clang](https://github.com/llvm/llvm-project/blob/main/clang/lib/Frontend/DependencyFile.cpp) | `-M` alone is incomplete for GCC |
| New headers earlier in search path can poison caches (`sccache`/`ccache` caveat) | [sccache](https://github.com/mozilla/sccache/blob/main/docs/Local.md), [ccache](https://ccache.dev/manual/latest.html) | Record negative search paths |
| GCC prefers sibling `header.gch` without listing it in `-M` | Tested, [GCC PCH](https://gcc.gnu.org/onlinedocs/gcc/Precompiled-Headers.html) | Record missing `.gch` paths too |
| `-M` with `-o`/`-MD`/`-MF` clobbers outputs | Tested | Strip output flags before scanning |
| Both compilers list `#embed` files in dep output | Tested | Support `#embed` from the start |
| `ccache` skips files modified at/after scan start | [ccache](https://ccache.dev/manual/latest.html) | Enforce same mtime/ctime guard |
| `CPATH`, `C_INCLUDE_PATH`, `GCC_EXEC_PREFIX`, `COMPILER_PATH`, `SOURCE_DATE_EPOCH` affect output | [GCC env](https://gcc.gnu.org/onlinedocs/gcc/Environment-Variables.html) | Key & forward, or exclude |

## CMake assembly rules

Checked 2027-01-01 against the installed CMake 4.5.2 manual and `Modules/CMakeASMInformation.cmake` on Linux x86-64. The [launcher property](https://cmake.org/cmake/help/v4.5/prop_tgt/LANG_COMPILER_LAUNCHER.html) excludes ASM. A Ninja build with `-DCMAKE_ASM_COMPILER_LAUNCHER=/bin/false` still compiled a `.S` object using the C driver. CMake warned that the variable was unused.

The [project-specific include](https://cmake.org/cmake/help/v4.5/variable/CMAKE_PROJECT_PROJECT-NAME_INCLUDE.html) runs at the end of `project()`. A [deferred call](https://cmake.org/cmake/help/v4.5/command/cmake_language.html) there saw the directory's targets and prepended a test command to the existing [object rule](https://cmake.org/cmake/help/v4.5/variable/CMAKE_LANG_COMPILE_OBJECT.html). Verbose Ninja and Unix Makefiles builds both showed the prefix and original compiler. The [existing parser](../../internal/cppcompile/action.go) admits preprocessed assembly and excludes unknown inputs. Other generators and custom assembly dialects remain unverified.

## GCC precompiled header consumers

Checked 2027-01-01 on Linux x86-64 with GCC 16.2.1. [GCC searches each directory for a precompiled header](https://gcc.gnu.org/onlinedocs/gcc/Precompiled-Headers.html) before trying the header text. A `.gch` can also be a directory of variants. [Preprocessor options](https://gcc.gnu.org/onlinedocs/gcc/Preprocessor-Options.html) explain how `-fpch-preprocess` enables this search during preprocessing and `-H` identifies valid and invalid candidates. In a private `-M` scan the pair exposed a source-directory `.gch` shadowing a header under `-I`. Plain `-M` reported only the text. With a malformed candidate, `-M` suppressed the warning even though a real compile with `-Werror=invalid-pch` failed.

Gust `0a1055b` reproduced the difference with a fresh `val.h.gch`. The header defined `const char value[] = __BASE_FILE__;` and `read.c` included it. [The macro](https://gcc.gnu.org/onlinedocs/cpp/Common-Predefined-Macros.html) records the main input at expansion time. After `gcc -x c-header val.h -o val.h.gch`, plain `gcc -c -MMD read.c -o read.o` embedded `val.h` and listed only `read.c` in the depfile. An isolated worker compiled header text, embedded `read.c` and added `val.h` to the depfile. A clean replay restored both incorrect outputs. Adding the PCH after caching the text-only build also returned that entry with the worker offline.

## Native Node tasks in Turborepo

Checked 2027-01-01 on Linux x86-64 with Node 24.22.3, npm 12.2.3 and [Turborepo 2.11.19](https://registry.npmjs.org/@turbo%2flinux-64/2.11.19). Verified the archive against the registry's SHA-512 integrity field before extracting the CLI. Ran an offline npm workspace under Bubblewrap with network access disabled and [telemetry off](https://turborepo.dev/docs/telemetry).

Turborepo's [strict mode](https://turborepo.dev/docs/crafting-your-repository/using-environment-variables) filters task variables. In a real task a temporary `gcc` on `PATH` still ran. It received neither `GUST_INTERNAL_TRAD_DIR`, `GUST_INTERNAL_CPP_SOCKET` nor `CCACHE_PREFIX`. In loose mode the same task saw all three. A symlink to the [normal dispatcher](../../internal/shim/delegate.zig) would lack the original compiler path under the default policy. Changing the environment policy would expose unrelated variables.

The [run options](https://turborepo.dev/docs/reference/run) separate whole-task caching from compiler invocation. This CLI rejected combining `--force` with `--cache`. Using `--cache=local:w` executed the task regardless of saved results. A compiled [Node-API addon](https://nodejs.org/api/n-api.html) gives a runnable check of both compilation and local linking. JavaScript-only tasks have no native compiler action to distribute.

## Compiler identity, paths & prior art

- `-print-prog-name` may return bare names needing `PATH` lookup; shared libs (`libLLVM`, `libisl`) affect output (**tested**); Clang auto-loads [config files](https://clang.llvm.org/docs/UsersManual.html).
- `-ffile-prefix-map` ([GCC](https://gcc.gnu.org/onlinedocs/gcc/Overall-Options.html), [Clang](https://clang.llvm.org/docs/ClangCommandLineReference.html)) normalizes debug info and `__FILE__` (**tested**: identical `-g -O2` C objects across dirs; C++ untested), but **diagnostics still show real paths**.
- Prior art: avoid [distcc pump](https://github.com/distcc/distcc/blob/master/man/distcc.1) (assumes identical system headers) and [sccache-dist](https://github.com/mozilla/sccache/blob/main/docs/Distributed.md) preprocessing ([counterexamples](../reports/cpp-preprocessing.md)); adopt [icecream](https://github.com/icecc/icecream)'s packaged compiler + isolated root; watch scan cost like [recc](https://gitlab.com/BuildGrid/buildbox/buildbox) / [reclient](https://github.com/bazelbuild/reclient).

## Linkers

| Linker | Version | Linux arches | License | GCC min / prog | Clang prog |
| --- | --- | --- | --- | --- | --- |
| [mold](https://github.com/rui314/mold) | 3.1.0 (2026-12-24) | x86, ARM, RISC-V, PPC, s390x, LoongArch+ | MIT | [12](https://github.com/gcc-mirror/gcc/blob/releases/gcc-12/gcc/common.opt) / `ld.mold` | `ld.mold` |
| LLD | 23.1.8 (2026-12-15) | x86, ARM, RISC-V, PPC, LoongArch+ | Apache-2.0+LLVM | 9 / `ld.lld` | `ld.lld` |
| [Wild](https://github.com/wild-linker/wild) | 0.11.0 (2026-10-24) | x86-64, ARM64, RISC-V, LoongArch, early PPC | Apache-2.0/MIT | [16](https://github.com/gcc-mirror/gcc/blob/releases/gcc-16/gcc/common.opt) / `wild` | `ld.wild` (use `--ld-path=wild`) |
| GNU `ld` | 2.47 (2026-07-26) | All | GPL | Default | Default |

[GNU gold is deprecated](https://lists.gnu.org/archive/html/info-gnu/2025-02/msg00001.html) (do not support).

- **Rust:** [LLD default on x86-64 Linux since 1.90](https://blog.rust-lang.org/2025/09/01/rust-lld-on-1.90.0-stable/) (`-fuse-ld=lld`); [Cargo fingerprints](https://github.com/rust-lang/cargo/blob/HEAD/src/compiler/fingerprint/mod.rs) include `RUSTFLAGS`/linker; [rustc link.rs](https://github.com/rust-lang/rust/blob/main/compiler/rustc_codegen_ssa/src/back/link.rs) parses linker stderr for retries and prints extra output as warnings since 1.97.
- **Published speed:** mold README reports Clang 21 debug link in 1.34 s vs 3.71 s (Wild) and 6.19 s (LLD) on 64-core Threadripper (Wild ahead on M1 Ultra). Both cap at 32 threads (`MOLD_JOBS=1` saves RAM).

### Comparing linked ELF programs

Checked 2027-01-01. [ELF dynamic linking](https://gabi.xinuos.com/elf/08-dynamic.html) defines the ordered dependencies, runtime search path and shared object name. The [ELF symbol table](https://gabi.xinuos.com/elf/05-symtab.html) distinguishes binding, visibility, type and undefined references. Different linkers can place functions at different addresses without changing these properties. Compare named application symbols, dynamic metadata and actual execution. Inspect the stack and RELRO headers and check for build IDs separately.

The local test host provided LLD 23.1.7. Isolated, package-digest-verified copies of mold 3.0.0 and Wild 0.11.0 expose `ld.mold`, `wild` and `ld.wild`. Test the driver-selected linker using its banner. Named executables alone provide insufficient evidence.

## Not verified

- `zig cc` `-M` and prefix-map parity with Clang, and the single-core GNU `ld` claim.

### Native link selection

Checked 2027-01-01 on x86-64 Linux. [GCC link options](https://gcc.gnu.org/onlinedocs/gcc/Link-Options.html) select a flavor. [collect2](https://github.com/gcc-mirror/gcc/blob/master/gcc/collect2.cc) looks for `ld.mold`, `ld.lld` and **`wild`**. [Clang's driver](https://github.com/llvm/llvm-project/blob/main/clang/lib/Driver/ToolChain.cpp) accepts an absolute `--ld-path`, which takes precedence over `-fuse-ld`. Reject either existing option before selecting a linker.

Local GCC and G++ 16.2.1 with `-fuse-ld=lld` and Clang and Clang++ 23.1.7 with `--ld-path` each built and ran a minimal program in both `-x c` and `-x c++` modes. `-Wl,-v` during the link identified LLD 23.1.7. GCC also printed its collect2 invocation. A compiler process exiting successfully alone does not prove the selected linker ran.

[CMake's linker launcher](https://cmake.org/cmake/help/latest/prop_tgt/LANG_LINKER_LAUNCHER.html) covers executable, shared and module links with Ninja and Makefile generators since 3.21. Its [environment default](https://cmake.org/cmake/help/latest/envvar/CMAKE_LANG_LINKER_LAUNCHER.html) only fills an undefined variable at initial configuration. A compiler launcher alone misses CMake's absolute-path link commands.

Two exclusions emerged in local checks on 2027-01-01. Wild 0.11.0 weakened a strong undefined reference to a weak shared-library definition. GCC 16.2.1 with `-ffunction-sections -fdata-sections -Wl,--gc-sections` discarded an unused function calling `puts`. Only mold 3.0.0 retained the undefined `puts` import in `readelf -W --dyn-syms`. GNU BFD, LLD 23.1.7 and Wild 0.11.0 omitted it. Treat these as compatibility limits even when the test executable runs.

Another Wild 0.11.0 difference affects repeated object paths. Linking the same constructor object twice by name executed its constructor once. GNU BFD, LLD and mold ran it twice. Two different names for the same inode also ran it twice with Wild. Check paths after response file expansion.

### Memory pressure during concurrent links

Checked 2027-01-01 using the installed Linux manuals, the live memory counters and Gust's existing [compiler slot calculation](../../internal/fleet/route.go). [MemAvailable](https://man7.org/linux/man-pages/man5/proc_meminfo.5.html) estimates host memory available without swapping. Inside a 3 GiB headless scope it still reported over 38 GiB. [The unified cgroup hierarchy](https://man7.org/linux/man-pages/man7/cgroups.7.html) exposes a process's group through `/proc/self/cgroup`. [MemoryHigh and MemoryMax](https://www.freedesktop.org/software/systemd/man/latest/systemd.resource-control.html) apply at the unit and parent slices. In the test scope `memory.max` reported 3,221,225,472 bytes, `memory.high` was unlimited and `memory.current` tracked group usage.

[Linux flock](https://man7.org/linux/man-pages/man2/flock.2.html) associates each shared or exclusive lock with an open file description. A child with a separate open can detect contention without blocking. Closing the last descriptor releases its lock. [Worker slots](../../internal/worker/slots.go) already use this model with cancellable polling. The launcher processes that drive native links cannot share a Go semaphore.

Checked the installed [execve manual](https://man7.org/linux/man-pages/man2/execve.2.html) on 2027-01-01. Arguments and environment share the Linux size limit. At `902190b`, an argument vector accepted by `/bin/true` caused `E2BIG` before startup after the recursion marker was added. The marked original retry returned 126. A retry without that marker must first release the lease to avoid blocking a recursive driver.

### Archive search order

Checked 2027-01-01. [GNU ld](https://sourceware.org/binutils/docs/ld/Options.html) resolves outstanding references when it reaches an archive. Groups can rescan archives and `--whole-archive` forces all members into the link. All `-L` paths apply to every `-l`, including earlier ones. [LLD](https://lld.llvm.org/ELF/warn_backrefs.html) can extract a member when a later input first needs it. Its backward-reference warning misses competing definitions in two archives.

On Linux x86-64 at `0a1055b`, GCC 16.2.1 and Clang 23.1.7 linked `libfirst.a main.o libsecond.a`. Both archives defined the function called by `main`. GNU ld 2.47 chose the second (printed 2). Gust with LLD 23.1.7 chose the first (printed 1), even with `--warn-backrefs --fatal-warnings` passed directly to LLD. Without the second archive GNU ld failed and LLD succeeded. GDB attributed the function to different source files.

GCC, G++, Clang and Clang++ also disagreed with LLD for `use.o -L. -lfirst -lwrap -lsecond`, where the wrapping function introduced the reference. All four agreed for `main.o libsecond.a`. The alternative linkers mold and Wild were unavailable for this experiment.

### Implicit link-time optimization

Checked 2027-01-01 with GCC 16.2.1, Clang 23.1.7, GNU `ar` and `readelf -SW`. Both drivers wrote native ELF relocatables with `-flto -ffat-lto-objects` and ordinary archive members retained the extra sections. [GCC's LTO layout](https://gcc.gnu.org/onlinedocs/gccint/LTO-object-file-layout.html) uses `.gnu.lto_` names and [LLVM FatLTO](https://llvm.org/docs/FatLTO.html) uses `.llvm.lto`. A native ELF header and the absence of `-flto` on the final driver command do not rule out LTO. Inspect section names, including inside [ordinary ar records](https://github.com/bminor/glibc/blob/master/misc/ar.h). Leave thin archives and unknown members with the project linker.

## AArch64 GCC for Kbuild

Checked 2027-01-01. [Kbuild](https://docs.kernel.org/kbuild/kbuild.html#cross-compile) uses `ARCH` for the target architecture and `CROSS_COMPILE` for the tool prefix. Linux 6.19's Makefile invokes `$(CROSS_COMPILE)gcc` for the target and `gcc` for host programs. [GCC's developer options](https://gcc.gnu.org/onlinedocs/gcc/Developer-Options.html) expose the target and subprogram paths. On the x86-64 client, GCC 16.2.0 reports `aarch64-linux-gnu`, resolves the frontend under `/usr/lib/gcc` and uses binutils from `/usr/aarch64-linux-gnu/bin`. The compile-only Make probe produced an AArch64 ELF object before any changes to Gust's worker route.

Review on 2027-01-01 reproduced four [AArch64 CPU option](https://gcc.gnu.org/onlinedocs/gcc/AArch64-Options.html) cases that bypassed the exact `=native` check. The x86-64 hosted cross compiler rejected `-march=native+crypto`, `-mcpu=native+crc` and an assembler `-march=native` locally. The worker planner should leave these diagnostics with that compiler. GCC accepted the versioned `-Wa,-march=armv8.5-a` for AArch64. Compiler and target are separate checks. The [ELF header](https://gabi.xinuos.com/elf/02-eheader.html) identifies the machine even when an interpreter path is present.

The saved kernel audit accepted a native ELF and an empty C inventory with 1,000 assembly records. Repeating the audit without the cross environment skipped C reconciliation. Check the architecture recorded during preparation against the actual reference ELF and require a positive count of Kbuild C compilations.

## Cross GCC and separate Kbuild output

Checked 2027-01-01. Both installed `mipsel-linux-gnu-gcc` and `mipsel-linux-gnu-g++` 16.1.0 produced ELF32 little-endian MIPS relocatable objects. [GCC's MIPS options](https://gcc.gnu.org/onlinedocs/gcc/MIPS-Options.html) allow byte-order overrides. Verify the actual ELF, including byte order, in a default-target comparison. [Driver queries](https://gcc.gnu.org/onlinedocs/gcc/Developer-Options.html) reported `mipsel-linux-gnu`, a frontend under `/usr/lib/gcc` and binutils via `/usr/mipsel-linux-gnu/bin` resolving to prefixed executables in `/usr/bin`. This installation lacks libstdc++. Freestanding code can exercise both frontends without a target runtime.

[Kbuild](https://docs.kernel.org/kbuild/kbuild.html#kbuild-output) gives `O=` priority over `KBUILD_OUTPUT`. [The LLVM guide](https://docs.kernel.org/kbuild/llvm.html#the-llvm-argument) requires the same `LLVM=` selection throughout configuration and compilation. Linux 6.19's Makefile also selects the host compiler with this setting. Collect artifacts from the output tree and exclude host compilations from the target placement count. A same-path comparison avoids path changes in generated files and compiler arguments.

The Linux 6.19 sources checked on 2027-01-01 use `.incbin` to embed [real-mode payloads on x86](https://github.com/torvalds/linux/blob/v6.19/arch/x86/realmode/rmpiggy.S), [the vDSO on arm64](https://github.com/torvalds/linux/blob/v6.19/arch/arm64/kernel/vdso-wrap.S) and [a compiled device tree](https://github.com/torvalds/linux/blob/v6.19/scripts/Makefile.dtbs) in the generated arm64 `empty_root.dtb.S`. Each produced a local action with an unreported-input diagnostic in the corresponding tinyconfig run. Check the exact architecture-specific exceptions and compare all resulting object bytes.
