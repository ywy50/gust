---
kind: contract
topic: supported programming languages
audience: users, operators
---

# Supported programming languages

To check whether one executable can use several machines or adapt an existing project, start with the [project guides](../guides/README.md).

Prefix your usual build command with `gust`. Your build tool still controls the build graph. Gust can reuse successful compiler outputs and send eligible compilations to [trusted workers](../cookbook/sortie.md). The compiler and flags determine which actions qualify.

| Language and toolchain | Start with | Reuse and distribution |
| --- | --- | --- |
| Zig | `gust zig build` | Gust caches eligible program, library and test compilations. Direct workers use a matching Linux x86-64 Zig distribution. The build runner, test execution and [Zig 0.17.1 header translation](../designs/zig-c-code.md#translate-c-headers) stay on the client. See [Zig worker setup](../cookbook/sortie.md). |
| C and C++ with GCC | `gust make`, `gust ninja`, `gust cmake` or `gust makepkg` | Gust caches eligible compilations and can run them on enrolled workers. The direct route needs Linux x86-64 on both sides and Bubblewrap on the workers. Linking and precompiled header creation and consumption stay on the client. See [GCC workers and supported flags](../cookbook/traditional.md#workers-for-c-and-c). |
| Preprocessed assembly in CMake | Configure a new tree with `gust cmake -S . -B build -G Ninja` and direct workers enrolled. Build with `gust cmake --build build` | [Native Linux ASM objects](../reports/cpp-workers.md#cmake-assembly) can use the C compiler route with CMake 3.19+ and Ninja or Unix Makefiles. Explicit launchers, custom rules, presets, toolchain files, cross builds and other assembler dialects keep their original route. |
| AArch64 and little-endian MIPS Linux C and C++ | `gust make ARCH=arm64 CROSS_COMPILE=aarch64-linux-gnu-` or `gust make CC=mipsel-linux-gnu-gcc CXX=mipsel-linux-gnu-g++` | The GCC worker route recognizes bare `gcc` and `g++` drivers with either prefix. Cross links and native CPU selections stay local. See [cross verification](../cookbook/traditional.md#workers-for-c-and-c). |
| C and C++ with Clang | The same build commands, or `gust clang` and `gust clang++` | Linux x86-64 builds can cache or distribute native and AArch64 Linux GNU compiles on [Clang workers](../cookbook/traditional.md#clang-workers). Direct compiler commands normally use [installed wrappers](../cookbook/traditional.md#c-and-c-backend-selection), including [configured distcc](../cookbook/distcc.md). Enrolled workers can also handle direct compiles with `GUST_ROUTE=remote`. |
| Native GCC in MSBuild | `gust dotnet build`, `gust dotnet msbuild` or `gust msbuild` | With enrolled workers, eligible GCC calls from [Unix build tasks](../cookbook/traditional.md#msbuild) can compile remotely. Managed compilation and MSVC stay with the project. |
| C and C++ with Cosmopolitan | `gust cosmocc`, `gust cosmoc++`, or a wrapped Make, Ninja or CMake build | Gust's local cache stores and restores both architecture slices of a fat object together. See [Cosmopolitan](../cookbook/traditional.md#cosmopolitan-cosmocc). |
| Go 1.27 | `gust go build -trimpath ./...` | On Linux amd64, workers with Bubblewrap can compile and assemble [eligible packages](../cookbook/traditional.md#go-packages). Go retains its own cache, cgo and linker. |
| Hare | `gust hare build` | [Hare 0.26.3](../cookbook/traditional.md#hare) on Linux x86-64 can cache and distribute module and QBE compilation. The assembler, linker and test runner stay local. |
| C3 | `gust c3c build` | [Static Linux x86-64 C3 0.8.7](../cookbook/traditional.md#c3) can reuse freestanding executables and named objects. Portable objects can compile on trusted Bubblewrap workers. |
| C and C++ with legacy MSVC | `gust rebrew verify` or `gust cmake --build build` | Installed Rebrew runs locally by default. The [experimental worker route](../cookbook/traditional.md#rebrew) accepts a pinned stock 6.195.0 client or cooperative producer and requires compatible workers with matching images. |
| Rust | `gust cargo build` | Gust caches eligible Cargo actions and can send supported native Linux x86-64 Rust compilations and links to enrolled workers with Bubblewrap. Build scripts execute on the client. [Procedural macro consumers](../cookbook/traditional.md#procedural-macro-inputs) stay local by default. Direct `gust rustc` can use installed sccache. [Opt-in native linker selection](../cookbook/traditional.md#local-rust-linker-selection) runs on the client. |
| C and C++ with Fil-C | `gust filcc`, `gust fil++` or a wrapped build | Local caching and Linux x86-64 workers for the [Fil-C 0.687 musl distribution](../cookbook/traditional.md#fil-c). The package's Clang aliases use the same Fil-C checks. Links stay local. |
| JVM projects | `gust gradle build`, `gust mvn package` or `gust sbt compile` | [Delegated](../cookbook/traditional.md#jvm-builds). The build tool manages compilation and its own caches. Gust performs no JVM caching or distribution. |
| Swift and Clang through SwiftPM or Xcode | `gust swift build` or `gust xcodebuild` | [Local delegation](../cookbook/traditional.md#swift-package-manager-and-xcode). The build tool owns generated files and caches. Xcode requires macOS. |

GCC, Clang, Fil-C and Cargo can send overflow to workers when the build has more jobs than local slots. Gust adjusts eligible top-level Make and CMake builds automatically. For Cargo, set the job count explicitly if needed. Use [`--trace`](cli.md) before the tool name to see cache hits and placement.

Builds in any language through [Bazel and Buck2](../cookbook/traditional.md#bazel-and-buck2) use the native client's own execution service. These invocations do not qualify for Gust worker placement.

## What an edit recompiles

"Incremental build" can mean two different things. These docs use a separate term for each.

| Term | Who does it | What it skips | With workers |
| --- | --- | --- | --- |
| **Selective rebuild** | Your build tool, such as Cargo, Make or `zig build` | Every file, package or crate you did not change. Each changed one compiles **in full** | **Works.** A worker can compile the changed ones |
| **Incremental compilation** | The compiler itself, such as `rustc` | Unchanged code **inside** a file, crate or program, using state from its last run | **Works for Rust with `GUST_ROUTE=remote`.** In every other case the state is on the client only, and a worker compiles the whole file, crate or program |

| Language | Selective rebuild with workers | Incremental compilation |
| --- | --- | --- |
| Zig | Yes, for each program, library or object | On the client only, with `-fincremental`. The state is in the memory of the running compiler, and [Zig cannot load it anywhere else](../research/incremental-builds.md#where-the-state-lives) |
| Rust | Yes, for each crate | On the client, with the state in Cargo's `target/debug/incremental` directory. With `GUST_ROUTE=remote` also [on the worker that compiled the crate before](../cookbook/traditional.md#incremental-compilation) |
| C and C++ | Yes, for each source file | GCC and Clang have none |
| Go | Yes, for each package | The Go compiler has none |
| Hare | Yes, for each module | None found |
| C3 | Yes, for each object you build separately. A program compiles in full | None found |
| Swift, Java, Kotlin, Scala and managed C# | No. Gust does not send their compiles to workers | On the client only, controlled by the language's own tools |

Workers help most when many files, packages or crates compile, for example in a first build or after an edit to shared code. After a small edit, a compiler that still has its state is the one that saves work. By default that is the client's. [Incremental compilation on workers](../designs/incremental-builds.md#8-incremental-compilation-on-workers) works for Rust with `GUST_ROUTE=remote` and is planned for Zig and the default route. Gust will then choose the machine that is expected to finish first, and you can still pick one yourself.

### Zig shared libraries

Linux clients can cache `build-exe` with an explicit project `.so` and `-rpath`, or a dotted numeric version such as `.so.1.98.0`. Gust preserves the loader path exactly. The [consumer link](../designs/project-coverage.md#cache-linux-shared-library-consumers) stays on the client. Zig handles external or symlinked inputs, text scripts and ambiguous runtime paths such as unquoted whitespace in the linker log. Direct `zig run` with these shared library arguments stays with Zig so `$ORIGIN` resolves from its original executable directory.

## Planned coverage

The [roadmap](../roadmaps/plan.md) tracks wider Clang, C/C++ cross-compiler, Go and C3 support, plus Rebrew's legacy MSVC toolchains. See the [target project list](../roadmaps/target-projects.md) for whole-build verification goals.
