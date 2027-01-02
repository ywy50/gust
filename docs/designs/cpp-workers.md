---
kind: design
topic: native C and C++ workers
audience: contributors
status: in progress
---

# Compile C and C++ on Gust workers

## Goal

Distribute `gust make`, `gust cmake --build`, and `gust ninja` C/C++ compiles across enrolled Sortie workers without `distcc`, sharing Zig's trust and caching guarantees.

## Current behavior

Make, CMake and Ninja can [cache eligible GCC and Clang compilations and send them to enrolled Linux x86-64 workers](../cookbook/traditional.md#workers-for-c-and-c). Direct compiler commands still use installed `ccache`/`distcc`/`sccache` wrappers. [distcc over Sortie](../cookbook/distcc.md) remains available and sends preprocessed source, which [can alter behavior or diagnostics](../reports/cpp-preprocessing.md).

## Design

### Kernel build measurement

Measure a stock Linux x86-64 build using an isolated local worker. Compare the actual bidirectional worker stream with the uncompressed files required by each action, counting shared inputs once per action in the baseline. Report tool setup, action traffic and local exceptions separately. Compare artifacts with plain GCC. Never count a fallback as a saving.

The Linux 6.19 x86 headers mention assembler directives in explanatory comments. Recognize only unambiguous block comments when checking for hidden reads. Keep actual assembler directives and ambiguous cases local.

Reuse the Zig worker's connection, cache and safety checks. Add an adapter that understands C compiler commands. Keep a compile on the client when a reported input path contains a credential name such as `.ssh`, `id_rsa` or `*.pem`.

### AArch64 GCC on x86-64 workers

Wrap the bare `aarch64-linux-gnu-gcc` driver when native C workers are active. Keep the build driver's original arguments, variable precedence and host tools. GCC's reported target must match the driver, and the driver, frontend, assembler and objcopy must remain x86-64 executables with the supported loader. Permit only the corresponding system cross-binutils tree in addition to the existing executable roots. Keep native-CPU flags local for the cross driver. Hash the verified tool bundle and the headers read from the target sysroot through the existing action planner. Keep links local.

Verify remote AArch64 object placement and byte parity on the same-path Linux `defconfig` comparison. Use an absolute host compiler path so host objects cannot satisfy the placement check. See [the cross-toolchain probe](../research/cpp-and-linkers.md#aarch64-gcc-for-kbuild).

Apply the same target checks before planning and during worker validation. Only the cross route accepts the versioned ARM assembler option. Reject native CPU overrides hidden in feature lists and assembler flags. Check the host ELF machine independently of GCC's target. Preserve the original argv for local fallback.

Save the kernel target with the reference and verify it against the ELF machine before comparing or replaying a run. A conflicting selection must fail. A cross audit needs a nonempty Kbuild C inventory and a matching count of remote C actions plus the known embedded configuration exception. Keep parity separate from placement.

### More cross drivers and Kbuild comparisons

Extend the [verified layouts](../research/cpp-and-linkers.md#cross-gcc-and-separate-kbuild-output) to both `gcc` and `g++` with the exact `mipsel-linux-gnu-` and `aarch64-linux-gnu-` prefixes. Check the reported target against the driver, restrict target-specific binutils to its own prefix and keep the versioned ARM assembler option exclusive to AArch64. Use the existing bundle hash, which includes driver name and bytes, and the normal dependency scan. Leave unknown prefixes and unverified compiler layouts local. Exercise both shims, exact object and dependency bytes, ELF identity, cache replay and header edits without executing target code.

Extend the isolated Kbuild comparison to select GCC or `LLVM=1` consistently, with or without `O=`. Use an absolute host compiler, identical paths and fixed build metadata. Capture the plain kernel, configuration, symbol map, object inventory and any requested modules before cleaning and reconfiguring. Check the ELF machine, match target C and assembly compilations to worker traces, then repeat the wrapped build without cleaning. Reject unexpected local work, worker errors, missing traces and object recompilation. Keep the full-size wire budget separate from small correctness checks and preserve the existing live audit.

Reuse the exact [AArch64 Kbuild selection](../research/cpp-and-linkers.md#aarch64-gcc-for-kbuild) for the isolated comparison. Record the target alongside the reference. Check the prefixed command saved by Kbuild, the GCC trace and the machine, class and byte order of both kernel and module. A conflicting environment or mismatched target must fail the audit.

### Clang on Linux x86-64

Use the same Make, Ninja, CMake and package-build route for system `clang` and `clang++`. Keep explicit wrappers and project settings. See [driver discovery](../research/clang-workers.md).

1. Verify the x86-64 ELF driver, interpreter and loaded libraries. Ship the integrated toolchain once by content. Recreate the invoked name and canonical driver path so C++ mode, diagnostics and resource lookup survive. Keep Clang tool and action keys distinct from GCC.
2. Check the original driver's `-###` plan per invocation, including user config lookup on the client only. Admit native x86-64 and explicit x86-64 or AArch64 Linux GNU targets. Keep implicit configs, CPU detection, plugins, modules, precompiled headers, external assemblers and undeclared outputs local. Validate options on both sides.
3. Reuse the source, symlink, header, existence-query and output checks. Include the selected GCC installation's lookup marker when necessary. Hash the dry run, normalizing only the temporary file between the two integrated assembly stages. Recheck that digest in the worker sandbox before executing the original command. Retry locally on any discrepancy.
4. Compare plain and remote objects, depfiles and diagnostics for C, C++ and assembly. Test replay, header changes, missing headers, target changes, unsupported flags and worker loss. Inspect foreign objects without executing them. Trace Clang actions under `clang`.

[Kbuild real-mode assembly](../research/clang-workers.md#kbuild-real-mode-assembly) may repeat an identical target. Preserve both occurrences and reject conflicting ones. Admit Clang `-m16` only for preprocessed assembly with explicit `x86_64-linux-gnu` and matching `i386-unknown-linux-code16` stages. Compare the resulting i386 object without executing it.

Check [clock expansion](../research/clang-workers.md#clock-diagnostics) by exit status during Clang dependency discovery without `SOURCE_DATE_EPOCH`. GCC asks `-Wdate-time` whether a clock macro expanded, including token-pasted names. With `SOURCE_DATE_EPOCH`, GCC still rejects `__TIMESTAMP__` because that macro formats the file time in the local zone. Keep warning suppression on the actual compile. Inspect every forwarded `-Wp,-D` macro alongside direct definitions. Reject uncertain reads before consulting the cache.

### Eligible commands

Accept single-source `-c` compiles whose expanded `@file` args all belong to known option families. Optimization flags are the exact set `-O`, `-O0`, `-O1`, `-O2`, `-O3`, `-Os`, `-Og`, `-Ofast` and `-Oz`. Flags such as `-ObjC` stay on the original route.

| Group | Examples | Treatment |
| --- | --- | --- |
| Codegen | `-O2`, `-g`, `-fPIC`, `-std=` | Keyed, passed unchanged |
| Input paths | `-I`, `-isystem`, `-iquote`, `-include` | Keyed, rewritten for worker |
| Defines | `-D`, `-U` | Keyed |
| Depfiles | `-MD`, `-MMD`, `-MF`, `-MT`, `-MQ` | Generated on client from known inputs |
| Diagnostics | `-W…`, `-fdiagnostics-color` | Keyed (messages replay) |

GCC accepts `-gsplit-dwarf` and `-gsplit-dwarf=split` and restores the `.dwo` file with the object. Clang accepts `-gsplit-dwarf` and keeps `-gsplit-dwarf=` forms local. Fil-C split DWARF stays local.

Ineligible (stay on existing route): `-E`/`-S`, multiple sources, stdin, PCH, modules, plugins, profile/coverage, `-save-temps`, unresolved `-march=native`/`-mtune=native`, `.include`/`.incbin`, and unknown flags.

### Precompiled header consumers

Keep GCC and Clang precompiled header consumers on the original client command, before cache lookup, local recording or worker dispatch. [GCC can change the object and dependency list](../research/cpp-and-linkers.md#gcc-precompiled-header-consumers) even with a fresh PCH. Enable PCH discovery and include tracing in GCC's existing private C and C++ dependency scan. Both accepted and rejected candidates require local compilation to preserve diagnostics. Keep private flags and scan output away from the actual compile.

Retire earlier GCC action keys because a PCH and its text could share an entry. Preserve Clang keys. Test plain object and depfile bytes, cached text followed by a new PCH, edits, removal, invalid PCH diagnostics and CMake placement. Distributed PCH production and consumption remain open.

### CMake assembly

Use a [project-specific include](../research/cpp-and-linkers.md#cmake-assembly-rules) only when configuring a new, ordinary Ninja or Unix Makefiles tree with direct workers and a literal project declaring ASM. Store the module beside the durable compile launcher. At directory completion verify the native Linux compiler, stock ASM rule, generator and project choices before prefixing the original object command. Keep links and non-ASM rules unchanged. Do not override project hooks, cache settings, presets, toolchain files or explicit launchers, including empty choices.

Leave action eligibility to the existing compiler parser, tool inspection and dependency scanner. Without a Gust route, the stored launcher executes the original compiler. Verify the generated tree with both generators, including a linked program, actual worker placement, deletion and replay, assembly header edits, fallback and user-defined settings.

### Turborepo native tasks

Keep Turborepo's npm graph, task cache, arguments, environment policy and concurrency intact. For `gust turbo run` and `gust turbo build` on Linux x86-64, reuse Gust's C and C++ coordinator. Run locally with verified object caching when no workers are configured or `--local` is set. A task may run a parallel native build even with task concurrency one. Respect explicit compiler paths and existing wrapper settings. Delegate management commands, unsupported configurations and `--no-cache` to the installed CLI.

[Strict mode](../research/cpp-and-linkers.md#native-node-tasks-in-turborepo) preserves the executable search path and can drop the usual shim variables. Reuse the private generated aliases. Each compiler alias restores the task's search path and supplies the coordinator socket only to the compiler launcher. Let explicit launchers and CMake resolve the original compiler. Keep Gust trace events in the coordinator so replaying a cached task log cannot invent compiler events.

Use a local npm workspace with a real Node-API addon. Compare both compiled objects, dependency files, linked addon and its loaded value with plain builds. Distinguish a whole-task hit with no invocations from a forced rebuild with object hits. Check a header edit, a failing compile, a worker outage and worker placement with the offline provider. Report timings and resource use without timing gates.

### Finding inputs

Per [cpp-and-linkers.md](../research/cpp-and-linkers.md#finding-what-a-compilation-reads), `-M` alone is incomplete:

1. Run local compiler with `-M` and original flags (stripping `-o`/`-MD`/`-MMD`/`-MF` so outputs are not clobbered) to list read headers and `#embed` files.
2. Query compiler search directories including `--embed-dir`.
3. For `#include`, `#include_next`, `__has_include`, and `__has_embed`, record earlier negative search paths (plus missing `.gch` siblings for GCC) so later additions invalidate.
4. Add existing files tested only via `__has_include` (omitted by GCC `-M`).
5. Hash every input, including system headers. Skip caching if a change time is at or after scan start, or if a whole-second change time is not yet two seconds old. Memoize input lists per source and option set until an input or negative path changes.

### Environment, compiler identity, and execution

- Key and forward `CPATH`, `C_INCLUDE_PATH`, `CPLUS_INCLUDE_PATH`, `SOURCE_DATE_EPOCH`, color settings and a normalized `LC_ALL` of `C` or `C.UTF-8`. Keep the compile local when `GCC_EXEC_PREFIX`, `COMPILER_PATH`, `DEPENDENCIES_OUTPUT`, `SUNPRO_DEPENDENCIES` or another listed compiler override is set, when messages use a translated locale, or when a source uses `__DATE__`, `__TIME__` or `__TIMESTAMP__`.
- Hash driver, `-print-prog-name` tools (resolved on `PATH`), loaded shared libs (e.g., `libLLVM`), built-in headers, version, target, GCC specs, and Clang auto-loaded configs; expand `-march=native`/`-mtune=native` via `-###`.
- Worker compilers: ship the client's GCC or Clang by content. Never install system packages. Report a mismatch in `workers check`.
- Materialize inputs at original absolute paths inside a Bubblewrap mount namespace. Keep the compile local if Bubblewrap is missing. Forward only keyed env vars, cache successes only and rerun compiler errors locally.

## Settings

Use the existing [worker and cache settings](../contracts/configuration.md). Enrolling workers enables eligible GCC and Clang compiles. Explicit `ccache`, `sccache` and `distcc` keep their own routes.

## Failure handling

Unknown options fall back to existing wrappers; mid-build header edits discard results and run locally; compiler mismatch skips worker for C/C++ only; worker loss requeues via [scheduling.md](scheduling.md); any object mismatch marks the construct ineligible.

## Implementation steps

**Milestone 1 (shipped for GCC on Linux x86-64, see [traditional.md](../cookbook/traditional.md#workers-for-c-and-c)).** Enrolling workers enables GCC. Gust accepts options by family, rejects undeclared-file flags and retries locally after sandbox failures. It runs `-M` per compile with per-build file and stat caching, resolves `__has_include` and replaces `-march=native` via GCC specs. Workers write depfiles directly and preserve terminal colors. Silent compilations share cache entries. The initial PCH route compiled header text on workers, requiring the [consumer correction](#precompiled-header-consumers).

**Milestone 2 (`gust makepkg` shipped).** Local GCC and Clang caching and matching GCC and Clang workers are in use. Remaining: C++ modules and precompiled header creation.

## Checks

Verify machine code, symbols, relocations, and debug info across C/C++, `x86_64`/`aarch64`, and opt levels; test header edit/add/delete/shadow (including system headers, symlinks, `__has_include`, `.gch`, mid-compile edits); vary every keyed env var; test `__FILE__`, `assert`, `__COUNTER__`, `#line`, byte-exact diagnostics/colors/exit codes, Make/Ninja depfiles (with spaces/`$`/`#`), worker loss at every stage, and unchanged wrapper tests with explicit `ccache`, `sccache` or `distcc`.

## Measurement

Compare plain, `ccache`, `distcc` over Sortie, and Gust on at least one public C and one C++ project across clean, warm, and single-header-edit builds (wall time, client CPU, wire bytes).

## Out of scope

Distributed linking, Windows compilers, Objective-C, CUDA, C++ modules.

## Open questions

- Is `-M` cheap enough on large projects, or does Gust need its own include scanner?
- Do GCC and Clang emit identical C++ objects across working directories with prefix maps?
- Does `zig cc` match Clang's dependency reporting and prefix mapping?
