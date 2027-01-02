---
kind: design
topic: Zig programs with C code and system libraries
audience: contributors
status: in progress
---

# Cache Zig programs that use C

## Goal

Cache `gust zig build` targets that compile C/C++ files or link libc/system libraries, invalidating on any input change including newly added shadowing headers.

## Current behavior

Linux clients [cache Zig compilations that use C sources or system libraries](../architecture/build.md#c-code-and-system-libraries), including quoted macro includes and [Zig 0.17.1 header translation](#translate-c-headers). Explicit-target C objects can compile on workers. Remaining exclusions stay in [What stays with Zig](#what-stays-with-zig).

## Design

### Two-step lookup

Because C inputs are discovered [from the compiler after compilation](../research/zig-c-inputs.md), lookup uses two stages (retaining up to 8 note entries per request key for fast branch switching):

1. **Request key:** args, Zig sources, project path, full Zig library, native system/CPU, and the `CC` Zig queries for libc.
2. **Notes:** `(path, sha256)` for every read file plus negative paths where nothing existed; a hit requires all hashes and absences to hold.

Version 2 of the C request key invalidated notes made before the [compound condition regression test](../../internal/app/translate_test.go). Collect the literal operand of each header probe independently. Comparison operators surrounding `__has_include("optional.h")` must never be interpreted as a single angle-bracket header in place of that operand.

Notes capture: C sources/headers (compiler report), CLI objects/libs, linker-reported system libs/startfiles (including linker-script refs), negative header search paths (every `#include`/`__has_include` name across all search dirs, including macro-expanded names), and negative library search paths (conservative superset—false misses only, never stale hits).

### Header operands

Move the Linux C request key to version 3. Older notes may lack a shadowing candidate beside a [macro use](../research/zig-c-inputs.md#quoted-macro-includes). Keep the pure Zig key and worker rules unchanged.

After splicing lines, distinguish actual directives and existence queries from comments, comparisons, format strings and other ordinary text. Collect literal names from `include`, `include_next`, `import`, `embed` and literal `__has_*` file queries. Keep the compiler's read list and search-directory checks. A quoted constant by itself must never cause a filesystem probe.

For a bare include macro, retain its use directory. Resolve it after scanning the reported files and command-line definitions so report order cannot matter. Check the same search candidates as a literal at each use. Decline to store results with [computed directives](#include-macros-with-several-or-no-definitions). Keep translation and portable worker inputs literal-only.

For project `#if` and `#elif`, follow the identifiers through their possible replacement lists. If any expansion could paste tokens, leave the action uncached. This includes aliases defined in later reported files and helper macros from system headers. Visit each definition once to bound cycles. Token pasting used only to construct ordinary code need not disable caching.

After a Gust miss, [Zig's own cache can still select the old object](../research/zig-c-inputs.md#a-shadow-with-zigs-cache-retained). Extend the portable C object's fresh local compiler cache to actions compiling C, C++ or assembly on the client. Preserve the global cache, source arguments, include paths and link arguments. Stage captured outputs in the requested cache before replying. Leave links without source inputs and the existing translation isolation unchanged. Verify retained-cache shadowing against a fresh plain object and a subsequent Gust hit.

#### Names in static libraries

Zig names each object in a static library after its path in the local cache, such as `.zig-cache/o/<digest>/add.o`. The digest does not depend on where the cache is. With the private cache above, the library would name a random directory of this computer.

Before capturing the outputs, replace that directory with the requested cache in the archive's name table and [move the offsets](../../internal/zig/archive.go) that follow it. The result must equal a plain build byte for byte. This covers the ELF and Windows formats that Zig writes. Mach-O libraries hold bare file names and need no change.

Then search every output and the compiler reply for the private cache. Anything left means that Zig has to run again by itself. Debug information does this on two systems: macOS programs list their objects, and Windows objects store their own path. The request key of a static library includes the cache directory, because the names contain it. Client keys move to version 5, because version 4 stored libraries that named the private cache.

[TestPrivateCacheStaysPrivate](../../internal/app/cobject_test.go) compares C, C++ and mixed Zig and C libraries for ELF, Mach-O and Windows with plain Zig, and native objects, a dynamic library and a program, each with and without debug information. When Zig builds an ELF or Windows library from Zig and C directly, it names the Zig object after a random directory. The test compares everything else there.

#### Generated headers

After a clean, Zig's build system writes `addConfigHeader` files and the header trees of linked libraries into the project cache just before it calls the compiler. They are always too new for the timestamp check. So retain the project cache location, and before compiling take a snapshot of every regular file below a declared `o/<digest>` include directory. Read at most 10,000 files and 64 MiB per compile.

Require the same bytes in the same file afterwards and on each hit. A digest-shaped directory alone confers no trust. Files over the limit and anything behind a symlink stay on the timestamp check. [ccodecheck](../../scripts/ccodecheck/main.go) requires a hit after a clean build for a header in a subdirectory and for the installed headers of a linked library.

Use a harmless unrelated path in unit and compiler tests. Change its contents and require a hit. Edit the included header, shadow it beside the source and in an earlier include directory, and require misses with the expected program output. Check ambiguous input, restoration after undo and the pinned public survey. Compare dependency counts and scanner cost with version 2.

### Include macros with several or no definitions

C packages name optional headers through a macro, such as `#include MBEDTLS_USER_CONFIG_FILE`, and usually leave it undefined. Others pick one of several definitions by platform. Move the client request key to version 6 and accept both.

- **No definition in any file the compiler read or on the command line.** The compile succeeded, so the directive was in a skipped branch. Names beginning with `__` stay uncached because the compiler can define them itself.
- **Several definitions.** Treat every quoted or angle-bracket value as a name that the directive could use, and follow aliases to other macros. Each candidate gets the same search and absence checks as a literal name.
- **Angle brackets.** The preprocessor expands words between the brackets. Accept the name only if none of its words is a macro in any scanned file or one that Clang predefines, such as `linux`.
- **Anything else**, such as a function-like macro or a stringized argument, stays uncached.

This alone [restores nothing](../reports/zig-c-code.md#header-rules-that-real-packages-need) in mbedTLS, zstd and libpng. They stop at two further rules.

- **Renamed header probes.** Accept `#define HAS __has_include` and `#define HAS(x) __has_include(x)`. After the scan, treat `HAS("x.h")` in any condition as a literal probe. Any other use of the name, for example inside another macro, stays uncached.
- **Pasted names in conditions.** `ID_##id` creates a token that contains `ID_`, so it can never become `__has_include`. Refuse a paste only if its fixed part fits a probe name at the same place, start, middle or end, or if both sides are arguments. Follow every macro whose name the token could be.

[ccodecheck](../../scripts/ccodecheck/main.go) covers a macro without definition, an unused definition, an aliased angle-bracket name with its edit and shadow, a renamed probe and a pasted name. Keep translation literal-only.

### Header paths and aliases

The [Linux comparison](../research/zig-c-inputs.md#header-paths-and-file-identity) found two stale hits. Move the client request key to version 4, leaving pure Zig and portable C objects unchanged. Decline ambiguous parent traversals in header operands, explicit source names and search directories before path cleaning can remove a lookup. Apply the same rules to quoted macros and translation.

Two names for one file can make `#pragma once` skip an inclusion. Compare the file relationships across all regular inputs and lookup candidates using the device and inode from each existing stat. In sorted path order, record which earlier path names the same file. Include this relationship in the result key and check it on lookup even when bytes match. Keep machine identifiers out of the key. New timestamps must still force content verification.

Keep leading parent components in header names such as `../../cs_priv.h`. Check the original lookup from each search directory alongside the cleaned path. Preserve absent candidates. For regular files with parent components, require actual resolution to agree with the cleaned path on publication and replay. Leave interior parents such as `sub/../optional.h` uncached.

Compare cold, changed and repeated objects against fresh plain Zig on both versions. Cover links becoming copies, copies becoming links and a newly created parent path. Keep ordinary header replays and undo hits. Test key migration and check the existing C, translation and shared link fixtures for regressions.

### What stays with Zig

Gust leaves clock macros, assembler file reads, computed header queries, ambiguous include operands, unknown compiler flags (including `-include` and plugins), non-Linux clients and C-toolchain environment variables other than `CC` uncached, including `HOMEBREW_PREFIX`. The clock and assembler checks cover `__DATE__`, `__TIME__`, `__TIMESTAMP__`, `.incbin` and `.include`.

### Client and worker boundary

Host headers and libraries stay on the client. [Selected explicit-target C objects](zig-workers.md#first-worker-route-for-zig-c-objects) use a complete portable input manifest instead of the two-step client lookup.

### Translate C headers

On Linux, let the two shims forward Zig 0.17.1 Maker's one-shot `translate-c` requests to the coordinator. Leave direct invocations and worker eligibility unchanged. Accept a single C source or header, ordinary include directories, defines, target, optimization, libc and known language modes. Pass other commands through unchanged.

Use the existing local C request key and dependency notes. Keep the source spelling, argument order, working directory, toolchain and native environment in the key. Include the actual target and compiler-reported header dependencies. Check negative include probes as well as the files read. Never cache unverifiable translations.

On a miss, give the compiler a fresh private local cache to avoid [stale header selection](../research/zig-c-inputs.md#zig-0171-translation). Accept only a successful, diagnostic-free translation with the root source among its reported inputs, a final digest and exactly the expected generated Zig file. Publish verified bytes through the usual store and return the compiler reply. Keep the ordinary compiler protocol strict about its final error bundle.

Test plain versus Gust output, clean replay, header and macro edits, changed include precedence, unsupported flags, invalid headers and both shims. Compare clean, warm and edited build times against the previous Gust binary. Report CPU and memory alongside wall time.

## Settings

None (`--no-cache` bypasses as usual).

## Failure handling

Files modified during or <0.1 s before compile, Zig-cache hits (silent linker), or compiler warnings run/use results without caching; corrupt notes recompile.

## Implementation steps

1. Accept C args and build request key.
2. Collect and validate notes.
3. Store/restore results with trace events/reasons.
4. Add docs and checks.

## Checks

Edit/add/delete/shadow project and `__has_include` headers; mutate static/system libs, `CC`, and flags; verify `strace`-opened files ⊆ notes; compare output/execution against plain Zig across both Zig versions, C/C++, debug/release, and native/explicit targets.

## Measurement

Compare plain Zig vs Gust on clean-checkout and warm C-containing Zig builds.

## Out of scope

Standalone `zig cc` for other build systems, direct `zig translate-c`, Objective-C.
