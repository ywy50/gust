---
kind: research
topic: selective rebuilds and incremental compilation, and how a cache can work with them
audience: contributors
date: 2027-01-02
---

# Which languages recompile only what changed, and what can Gust add?

**Two terms:** a *selective rebuild* skips unchanged files, packages or crates and works with workers. *Incremental compilation* skips unchanged code inside one of them, using the compiler's state, and works on the client only. The Zig and Rust sections are about incremental compilation. [Other languages](#other-languages) lists mostly selective rebuilds.

Read 2027-01-02 in the linked sources. **Tested** = run locally on Linux x86-64 with Zig 0.17.1 or rustc 1.100.1. **Reported** = one person's account. The [design](../designs/incremental-builds.md) uses these findings.

## Zig keeps and expands incremental compilation

Zig is not removing incremental compilation or `--watch`.

| Question | Answer |
| --- | --- |
| How do I turn it on today? | `zig build -fincremental --watch` ([0.17.0 notes](https://ziglang.org/download/0.17.0/release-notes.html#Incremental-Compilation)) |
| Will it work without `--watch`? | Planned, with no date. The same notes list "adding support for using incremental compilation without `--watch`". No branch or pull request found |
| Will it become the default? | "This is intended to be the default mode for Debug once it is stable enough" ([Andrew Kelley, 2025-12-30](https://codeberg.org/ziglang/zig/issues/30184#issuecomment-9390989)). No date |
| Where does it work? | x86-64 Linux and WebAssembly. Zig's LLVM and C backends accept it but rerun their last stages in full. Windows, macOS and AArch64 are listed as unavailable ([build documentation](https://ziglang.org/documentation/master/build.html#Incremental-Compilation)) |

### Where the state lives

- **In the running compiler.** Zig writes a `.zcs` state file but no revision from 0.16.0 to current master reads it ([0.17.1 source](https://codeberg.org/ziglang/zig/src/tag/0.17.1/src/Compilation.zig#L3587)). "Deserialization is not implemented yet" ([tracking issue](https://github.com/ziglang/zig/issues/6538#issuecomment-2285542731)).
- **`-fincremental` without `--watch` reuses nothing from the previous build.** It recompiles even when no file changed and gives up Zig's ordinary cache hit (**tested**, [also reported](https://codeberg.org/ziglang/zig/issues/37584)).
- **The `--watch` requirement comes from the build system.** It keeps a compiler only with `-fincremental` and either `--watch` or the web interface ([0.17.1 source](https://codeberg.org/ziglang/zig/src/tag/0.17.1/lib/compiler/Maker/Step/Compile.zig#L48)). The compiler accepts repeated updates directly over `--listen=-` (**tested**).
- **`--watch` without `-fincremental` starts a new compiler for every rebuild** and uses the ordinary cache. So do `--webui`, `--fuzz` and the build server.
- After the first build, watch mode reruns only changed steps and their dependants (0.17.1 `lib/compiler/Maker.zig`).

### Limits that matter to a cache

| Limit | Evidence |
| --- | --- |
| Edited C sources are ignored without an error | [Issue 32081](https://codeberg.org/ziglang/zig/issues/32081), **tested** |
| On tmpfs, the installed program can stay old | [Issue 35365](https://codeberg.org/ziglang/zig/issues/35365), **tested**. The same project rebuilt correctly on Btrfs |
| An edit can stay unnoticed if it lands after a rebuild has read the file and before Zig watches it. Saving the file again brings it in | **Tested** with 0.17.1. Zig opens its file watch only after installing the program, and opens a new one after each change that `build.zig` depends on. With that system call delayed by three seconds, plain Zig and Gust each missed 3 of 3 edits made in between, and none of 4 made afterwards |
| The build server can panic with `attempt to unwrap error: Closed` after a build request | **Tested** with 0.17.1. [Maker](https://codeberg.org/ziglang/zig/src/tag/0.17.1/lib/compiler/Maker.zig) cancels its queue of tasks and keeps using it. This fails if the task that read the request has not ended yet. Plain Zig panicked in 1 of 200 sessions on two busy CPUs and in 0 of 200 with idle CPUs |
| A generated module whose path changes stays old | [Issue 35797](https://codeberg.org/ziglang/zig/issues/35797) |
| A kept compiler can block another Zig process | [Issue 30127](https://codeberg.org/ziglang/zig/issues/30127) |
| Output differs from an ordinary build and depends on the edit history | **Tested**. `-fincremental` also selects another linker |
| The reported digest names the options, not the contents | [Cache modes](https://codeberg.org/ziglang/zig/src/tag/0.17.1/src/Compilation.zig#L1356) |

Ordinary multithreaded debug builds also differed between clean runs (**tested**, [issue 37696](https://codeberg.org/ziglang/zig/issues/37696)). Compare behavior for debug builds and bytes for release builds.

### Driving the compiler directly

Zig's build system and compiler talk over standard streams with `--listen=-`. Another program can do the same and send one `update` after each edit. **Read** in the [0.17.1 source](https://ziglang.org/download/0.17.1/zig-0.17.1.tar.xz) on 2027-01-03, and **tested** the same day with the experiments below.

| Question | Answer | Source |
| --- | --- | --- |
| Which messages start an update? | A header of two little-endian 32-bit numbers, the tag and the body length. `update` is tag 1 and `exit` is tag 0, both without a body | `lib/std/zig/Client.zig` |
| What does the compiler answer? | Once: `zig_version`, `config`. After each update: `file_system_inputs`, `emit_digest`, and an `error_bundle` that ends the update. With errors there is no digest | `serve` and `serveUpdateResults` in `src/main.zig` |
| How does it notice an edit? | By size, modification time and inode. An edit that keeps all three is missed. `@embedFile` data uses the same rule | `src/Zcu/PerThread.zig` |
| What does the digest mean? | It names the options, root file and module table. It never changes with the sources, so every update writes to the same `o/DIGEST` directory | `src/Compilation.zig`, cache mode `incremental` |
| What happens to C sources after the first update? | They are skipped without an error | `update` in `src/Compilation.zig` |
| What if the compiler contradicts itself? | It panics with "referenced transitive analysis errors, but none actually emitted" | `src/Compilation.zig` |

**Experiments.** Zig 0.17.1 on x86-64 Linux 7.4, on Btrfs and, where stated, tmpfs. The program imports a second file and embeds a data file. It prints both and returns a chosen exit code. After each `update`, its output and exit code were compared with a new plain compile. The compiler was started with this command and received `update` over its standard input:

```sh
zig build-exe --name app -Odebug -Mroot=main.zig -fincremental --cache-dir .zig-cache --listen=-
```

| Change before the update | Kept compiler compared with a plain compile |
| --- | --- |
| No edit, changed body, undone edit, new function, changed return type, changed exit code | Equal |
| Undeclared name, wrong type, syntax error, deleted file that is still imported | Both report an error. No digest is sent |
| Fix after each of those errors | Equal |
| New file, edit of the new file, import removed again | Equal |
| Changed `@embedFile` data | Equal |
| File replaced with a rename, or given a modification time in the past | Equal |
| Edit that keeps the size, modification time and inode | **Wrong.** The old program is reported as a success |
| 300 further edits, each with a new function | Equal every time. Resident memory grew from 135 to 143 MiB |
| `zig test`: a test broken, a test added, the edit undone | Exit codes as expected |

All edits except the 300 and the `zig test` ones gave the same results on tmpfs.

| Situation | What happened |
| --- | --- |
| Output file after an update | Same path and inode. A hard link made earlier ran the new code. On tmpfs the modification time did not change either |
| An update while the program is running | The compiler exited with `error: FileBusy` |
| The local cache directory was deleted | The compiler exited at the next update |
| A second `-fincremental` compiler in the same local cache | It overwrote the first compiler's program without a warning |
| The compiler was killed during an update | A partial program stayed at the usual path. A new compiler in the same cache worked |
| Standard input was closed, idle or during an update | The compiler exited with `error: EndOfStream` |
| An undone edit | The program behaved as before, but its bytes differed |
| File locks while idle | One shared lock in the global cache, on the entry of Zig's runtime library `compiler_rt` |

**That lock can block plain Zig.** It explains [issue 30127](https://codeberg.org/ziglang/zig/issues/30127) for this case. Tested with a private copy of Zig's library and a private global cache:

| Plain `zig build-exe` while the kept compiler was idle | Result |
| --- | --- |
| Library unchanged | Finished |
| 141 library files with a new time and the same contents | Finished |
| One comment added to `lib/compiler_rt.zig` | **Blocked** until stopped after 45 seconds |
| The same edit, after the lock was released from outside | Finished |

The lock was released by duplicating the compiler's file descriptor with [`pidfd_getfd`](https://man7.org/linux/man-pages/man2/pidfd_getfd.2.html) and unlocking the duplicate. Three later updates gave correct programs, and the compiler did not take the lock again.

### A tool that already keeps the compiler running

[rules_zig](https://github.com/hermeticbuild/rules_zig/blob/b239ccb119272a7f0aaff9e4e14bdd7abed30095/zig/private/worker/README.md) keeps a Zig 0.17 compiler between Bazel requests. This gives incremental rebuilds without `--watch`. It starts a new compiler when arguments or the set of input paths change, replaces changed inputs atomically, copies outputs away because Zig modifies its own in place, and [excludes them from the remote cache](https://github.com/hermeticbuild/rules_zig/blob/b239ccb119272a7f0aaff9e4e14bdd7abed30095/zig/private/common/zig_build.bzl#L311).

No tool was found that distributes Zig compilations to other machines. ccache and sccache do not mention Zig.

### Long compiler commands

From 30 KiB of arguments, Zig's build system writes them to `args/SHA-256` in the local cache and passes `@path` instead (0.17.1 `lib/compiler/Maker/Step/Compile.zig`). Zig 0.16.0 has the same code in `lib/std/Build/Step/Compile.zig`. `--listen=-` is then no longer the last argument, so Gust's shim handed the call to Zig without contacting the coordinator until [this was fixed](../designs/incremental-builds.md#1-long-zig-commands).

**Tested before the fix** with Gust built from `main` at `20ae308`. Each project was built twice after deleting `.zig-cache` and `zig-out`.

| Modules in one program | First build | Second build |
| --- | --- | --- |
| 10 | One `local` event | One `hit` event |
| 400 | No event for the program | No event for the program, compiled again |

The [build test](../../internal/app/long_commands_test.go) repeats the 400-module case on Zig 0.17.1 and 0.16.0. The second clean build is now one `hit`.

**Zig does not read back every argument it writes.** The writer puts a backslash before each `"` and `\`. The compiler's reader (`lib/std/process/Args.zig`) also treats `'` as a quote inside double quotes, and keeps both backslashes unless a `"` follows. **Tested** on 0.17.1 and 0.16.0 by compiling with an argument file containing `--name`:

| Value Zig has to write | Written to the file | Value the compiler used |
| --- | --- | --- |
| `a"b` | `"a\"b"` | `a"b` |
| `a\` | `"a\\"` | `a\` |
| `a\b` | `"a\\b"` | `a\\b` |
| `a'b`, last in the file | `"a'b"` | `ab`. Earlier in the file, it also merges with the arguments after it |

### Zig 0.18

**Not released as of 2027-01-02.** The latest release is [0.17.1](https://ziglang.org/download/), and 0.18 has no release date. These changes are in Zig's development code and can still change.

| Change | Effect on Gust |
| --- | --- |
| `zig translate-c`, its build step and `zig rc` [were removed](https://codeberg.org/ziglang/zig/pulls/37912). An official package replaces translation | The 0.17.1 translation cache does not apply |
| The compiler's `config` message [changed](https://codeberg.org/ziglang/zig/commit/27896a5e96ba73c15af2684643852ce1ccf9c3b9) | Update the reply format |
| The new ELF linker is [planned as the replacement](https://codeberg.org/ziglang/zig/issues/36560) for the old one | Recheck accepted flags and output parity |
| [Package instances](https://codeberg.org/ziglang/zig/pulls/37435) can repeat a package with other options | Check module names and paths in the key |
| Language syntax changes and LLVM 23 | Recheck the source scanner, the shim and toolchain fingerprints |

Later, [LLVM and Clang move out of the compiler](https://github.com/ziglang/zig/issues/16270), and [`zig gc`](https://codeberg.org/ziglang/zig/issues/30193) may delete results Gust has restored.

## Rust

- **Mechanism.** rustc reuses results inside one crate. Cargo turns this on for `dev` and `test` builds of workspace members and path dependencies ([profiles](https://doc.rust-lang.org/nightly/cargo/reference/profiles.html)). It is off for release builds and, since Cargo 1.99, when `CI` is set ([change](https://github.com/rust-lang/cargo/pull/17220)).
- **State.** A directory on disk, valid only for the same compiler build and source path ([file format](https://github.com/rust-lang/rust/blob/master/compiler/rustc_incremental/src/persist/file_format.rs)).
- **Removing `-C incremental` changes the program.** Gust did this for crates sent to workers until [the fix](../designs/incremental-builds.md#6-rust-incremental-compilation). In a real distributed build at commit `3872b4c` with one simulated worker and Rust 1.101.0, 13 of 90 files differed from plain Cargo (**tested** 2027-01-03). They were the libraries, metadata, build script, procedural macro and program from the worker, plus the test programs linked against them. The [check](../../scripts/rustcheck/incremental_test.go) fails on that commit. With the fix it passes on the simulated worker, and its first part passed on enrolled Sortie workers at commit `1c8556f`. That part compares a distributed build, a second build and a rebuild from the cache. Without the option, rustc splits a crate into [at most 16 parts instead of 256](https://github.com/rust-lang/rust/blob/1.101.0/compiler/rustc_session/src/session.rs). An earlier emulation with a compiler wrapper agreed (**tested**, Rust 1.100.1):

| How the library crate was compiled | Executable equals plain Cargo |
| --- | --- |
| Plain Cargo, repeated | Yes |
| `-C incremental` removed | **No** |
| `-C incremental` pointing at a new empty directory | Yes |
| `CARGO_INCREMENTAL=0` for the workspace | No |

- **Two plain builds with incremental compilation never give the same `.rlib`.** rustc adds [seven random characters](https://github.com/rust-lang/rust/blob/1.101.0/compiler/rustc_session/src/config.rs) to the name of each object in the archive. Everything else is equal: the objects themselves, `.rmeta`, programs and dependency files (**tested**). Comparisons must mask those characters.
- **The directory's path does not reach the output.** rustc marks the option as [untracked](https://github.com/rust-lang/rust/blob/1.101.0/compiler/rustc_session/src/options.rs), so it is not part of the crate hash.
- **When rustc reuses state.** It takes the newest [finished session](https://github.com/rust-lang/rust/blob/1.101.0/compiler/rustc_incremental/src/persist/fs.rs) in `incremental/<crate name>-<hash>/`. It ignores unfinished sessions, whose names end in `-working`, and starts empty when `dep-graph.bin` is missing or its header names another compiler version.
- **Which setting wins.** Cargo takes `CARGO_INCREMENTAL` first, where only `1` means on, then `build.incremental`, then the profile ([source](https://github.com/rust-lang/cargo/blob/HEAD/src/workspace/profiles.rs)).
- **State can move.** State from a clean build, copied to the same source path, was loaded by the next compile (**tested**). At another path rustc ignores it safely. Two large crates needed 3.6–4.7 GB ([reported](https://github.com/bazelbuild/rules_rust/pull/3925#issuecomment-6234660293)).
- **sccache 0.20** can [leave workspace crates incremental](https://github.com/mozilla/sccache/blob/main/docs/Rust.md) and cache the rest with `SCCACHE_ALLOW_INCREMENTAL=1`, [new in 0.20.0](https://github.com/mozilla/sccache/releases/tag/v0.20.0).
- **Caching a crate without its state slows the next edit.** With sccache's `cache` mode, a second checkout fell from 2,327 to 778 CPU seconds, and the first rebuild after an edit rose from about 95 to 390 ([measurements](https://github.com/mozilla/sccache/pull/3020)).
- **Upcoming.** Nightly Cargo can [share output files between workspaces](https://github.com/rust-lang/goals/issues/626), so replace files and never write through them.

## Other languages

| Language | Smallest unit rebuilt | On by default | What a cache outside the tool can add |
| --- | --- | --- | --- |
| C and C++ | Source file, through Make, Ninja or MSBuild | Yes | Objects. Precompiled headers and [GCC module files](https://gcc.gnu.org/onlinedocs/gcc/C_002b_002b-Compiled-Module-Interface.html) stay on the client |
| Go | Package, in `GOCACHE` | Yes | Only what Go's cache misses |
| Swift | [File within a module](https://github.com/swiftlang/swift/blob/main/docs/DependencyAnalysis.md) | Not in whole-module builds | Nothing in front of the driver. SwiftPM has [its own opt-in cache](https://github.com/swiftlang/swift-evolution/blob/main/proposals/0547-swiftpm-compilation-caching.md) |
| Java with Gradle | Class | Yes | Nothing. Gradle's cache [restores the incremental state too](https://docs.gradle.org/current/userguide/java_plugin.html#sec:incremental_compile) |
| Kotlin with Gradle | [File](https://kotlinlang.org/docs/gradle-compilation-and-caches.html) | Yes | Nothing. It works with Gradle's cache |
| Scala with sbt | [File, by changed names](https://www.scala-sbt.org/1.x/docs/Understanding-Recompilation.html) | Yes | Nothing |
| Java with Maven | [Module](https://maven.apache.org/plugins/maven-compiler-plugin/compile-mojo.html) | Yes | Nothing |
| C# and .NET | [Project](https://learn.microsoft.com/en-us/visualstudio/msbuild/incremental-builds) | Yes | Native GCC calls only |
| C3 | None found | Not applicable | Whole outputs |
| Hare | [Module](https://man.archlinux.org/man/hare-cache.1.en) | Yes | Only what Hare's cache misses |

With no enrolled workers, `gust make` recompiled only a touched file, and a second `gust go build` compiled no package (**tested**).

## Not verified

- How much slower than plain Cargo the first edit after a distributed Rust build is. The edited crate compiles in full because the client has no state yet.
- Gust with a real sccache 0.20 or later. The tests use a stand-in.
- Memory used by kept Zig compilers on large projects.
- Kotlin's first compile after a cache restore, its Maven default, F# and MSVC module files.
- The author's [article on Zig's incremental compilation](https://mlugg.co.uk/posts/incremental-compilation-internals/) refused automated access and is not quoted.
