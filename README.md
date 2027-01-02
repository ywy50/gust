<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/logo-dark.svg">
    <img src="docs/assets/logo-light.svg" alt="gust" width="300">
  </picture>
</p>

<p align="center">
  <em>Give Us Spare Threads. Prefix <code>zig build</code> with <code>gust</code> to restore verified outputs
  in milliseconds and <a href="#how-distributed-compilation-works">distribute new compilations</a> to idle CPUs on your other machines.</em>
</p>

<p align="center">
  <a href="https://github.com/ywy50/gust/actions/workflows/release.yml"><img alt="CI" src="https://github.com/ywy50/gust/actions/workflows/release.yml/badge.svg?branch=main"></a>
  <a href="https://github.com/ywy50/gust/releases/latest"><img alt="latest release" src="https://img.shields.io/github/v/release/ywy50/gust?color=0d9488"></a>
  <img alt="Zig 0.16 and 0.17" src="https://img.shields.io/badge/zig-0.16%20%7C%200.17-f7a41d?logo=zig&logoColor=white">
  <img alt="platform: Linux, macOS" src="https://img.shields.io/badge/platform-linux%20%7C%20macOS-lightgrey">
</p>

## Quick start

Install the latest release with checksum verification, then print its version.

```sh
curl -fsSL https://raw.githubusercontent.com/ywy50/gust/main/scripts/release-install.sh | bash
export PATH="$HOME/.local/bin:$PATH"
gust version
```

Prefix your normal Zig build.

```sh
gust zig build
```

Clear Zig's project cache and output folder, then rebuild with `--trace`. This keeps Gust's local cache. A `hit` means Gust restored that result on your machine.

```sh
rm -rf .zig-cache zig-out
gust --trace zig build
```

## When it helps

See [worker cache hits and misses](https://ywy50.github.io/gust/?tab=cache) across first builds, unchanged rebuilds, fresh checkouts and edits. The [measurement plan](docs/reports/worker-cache-discovery.md) explains which builds count.

Zig's project cache lives in the project folder. A new worktree, clean checkout or fresh CI job can recompile unchanged code while other machines sit idle.

<p align="center">
  <img src="docs/assets/demo.svg" width="720" alt="Building the zstd package again after deleting its cache takes 2.47 seconds with zig build and 0.13 seconds with gust zig build.">
</p>

Gust brings ccache and distcc semantics to Zig.

- **Shared verified cache.** One cache serves all projects. The [example](examples/zig) builds in a fresh folder in 61 ms instead of 765 ms.
- **[Distributed compilation](#how-distributed-compilation-works).** When local CPUs are busy, extra compilations run on enrolled machines over [Sortie](https://github.com/maci0/sortie), SSH or containers.
- **Zero project changes.** `build.zig`, flags, diagnostics and exit codes stay untouched. Unverifiable calls pass through to the original compiler.
- **Strict verification.** Reuse requires a matching compiler, flags and every dependency, including C headers and system libraries.

Gust also wires Cargo, Make, CMake and Ninja to [installed cache tools and workers](#other-build-tools).

| Scenario | Without Gust | With Gust |
| --- | --- | --- |
| Open another worktree or checkout | Can rebuild unchanged files | Reuses matching portable results from the same Gust store |
| Delete `.zig-cache` and `zig-out` | Recreates project outputs | Checks Gust's local results first. The [59 ms example](docs/reports/warm-builds.md) used no workers. |
| Start with an empty Gust store too | Cannot use Gust results | Can retrieve [verified copies on workers](docs/designs/scheduling.md#discover-verified-zig-results) or compile again |
| Fresh CI machines | Recompiles everything | Restores from [the cache folder](docs/contracts/configuration.md#files) if persisted |
| Many programs on a small host | Queues on local CPUs | Overflows to workers |
| Edit one file in a binary built by a single compiler call | Recompiles that binary | Recompiles that binary on one machine. [Separate object builds](#how-distributed-compilation-works) can run in parallel. |
| Edit a few lines in one file or crate | The compiler can redo only the changed code, if it kept its state | Your machine's compiler still can. [Workers can too for Rust](docs/contracts/languages.md#what-an-edit-recompiles) with `GUST_ROUTE=remote`. Otherwise a worker compiles the whole file, crate or program |

Measured on a 32-thread workstation with unchanged source:

| Build | Zig alone | With Gust |
| --- | ---: | ---: |
| C library [zstd](docs/reports/zig-c-code.md) (Zig package) after clean | 2,473 ms | **129 ms** |
| [Example](docs/reports/warm-builds.md) after clean | 748 ms | **59 ms** |
| [64 objects](docs/reports/warm-builds.md), already built | 96.4 ms | **26.9 ms** |

First (cold) builds still compile everything and add cache scan/store overhead ([8–28%](docs/reports/zig-c-code.md#results) on measured C packages).

## How it works

```mermaid
flowchart LR
    accTitle: One Zig build, three ways to get a compiled artifact
    accDescr: Zig sends compile requests through Gust. Verified cache hits restore locally. Misses compile locally or overflow to enrolled workers. Tests and programs run on the client.
    Build([gust zig build]) --> Cache{Gust cache}
    Cache -->|Hit| Restore[Restore artifact]
    Cache -->|Miss| Local[CPU free<br/>Compile here]
    Cache -->|Miss| Remote[CPUs busy<br/>Use a worker]
    Restore --> Output([Verified artifact<br/>back to Zig])
    Local --> Output
    Remote --> Output

    classDef control fill:#e0f2fe,stroke:#0369a1,color:#0c4a6e,stroke-width:2px;
    classDef verified fill:#ccfbf1,stroke:#0f766e,color:#134e4a,stroke-width:2px;
    classDef worker fill:#ffedd5,stroke:#b45309,color:#78350f,stroke-width:2px;
    class Build,Local control;
    class Cache,Restore,Output verified;
    class Remote worker;
```

Zig runs the build and invokes Gust's shim for programs, libraries, tests and [eligible C header translations](docs/designs/zig-c-code.md#translate-c-headers). Gust checks each request's dependencies. A verified client hit needs no network. By default, local CPUs take misses first. Zig runs tests and programs on the client.

**Which machine supplies an unchanged result?** Each worker keeps its own cache. Removing a client's cache leaves those copies intact. Gust checks the client first. On a miss it can look up which worker already holds the exact result. The worker sends back the file, and the client verifies it. Neither machine needs to compile that job again.

When the SSH gateway is disconnected, automatic scheduling can use a free client slot immediately. Once connected, Gust can check known copies before scheduling a new compile.

If no usable copy is found, Gust can compile on an available client slot or send work to a worker. A free client slot can race a pending worker request. More worker copies give a later build more opportunities for reuse. The [measurements](docs/reports/worker-cache-discovery.md) show why transfer time matters too.

<a name="how-distributed-compilation-works"></a>

**Two workers can compile parts of the same program at the same time.** Each worker returns an **object file** (`.o`) containing machine code for its part. Your machine verifies both files, then Zig links them with `main.zig` to make one executable, `calc`.

```mermaid
flowchart TD
    accTitle: One Zig build, two workers, one executable
    accDescr: Worker A compiles add.zig into the object file add.o while worker B compiles mul.zig into mul.o. Both workers return their object files to your machine. Zig links them with main.zig into one executable called calc.
    Start(["<b>Your machine</b><br/>gust zig build"])
    Add["<b>Worker A</b><br/>Compiles<br/>add.zig"]
    Mul["<b>Worker B</b><br/>Compiles<br/>mul.zig"]
    AddObj["<b>Object file</b><br/>add.o"]
    MulObj["<b>Object file</b><br/>mul.o"]
    App(["<b>Your machine</b><br/>Links both files<br/>into calc"])
    Start --> Add
    Start --> Mul
    Add --> AddObj
    Mul --> MulObj
    AddObj -->|Sends back| App
    MulObj -->|Sends back| App
    classDef client fill:#e0f2fe,stroke:#0369a1,color:#0c4a6e,stroke-width:2px,font-size:18px;
    classDef worker fill:#ffedd5,stroke:#b45309,color:#78350f,stroke-width:2px,font-size:18px;
    class Start,App client;
    class Add,Mul worker;
    classDef output fill:#ccfbf1,stroke:#0f766e,color:#134e4a,stroke-width:2px,font-size:18px;
    class AddObj,MulObj output;
```

**What can run in parallel?** Gust distributes separate compiler calls. If Zig compiles `main.zig` and all its imports in one call, that whole call runs on one machine. Adding more `@import` statements alone won't split it.

[Build this calculator on two workers](docs/guides/zig.md) · [What crosses the network](docs/architecture/build.md#one-compilation-across-the-network)

## Project guides

See how to structure one program for parallel builds and verify which machines compiled it.

[Zig](docs/guides/zig.md) · [C and C++](docs/guides/c-cpp.md) · [Fil-C](docs/guides/c-cpp.md#fil-c) · [Rust](docs/guides/rust.md) · [Go](docs/guides/go.md) · [Hare](docs/guides/hare.md) · [C3](docs/guides/c3.md) · [Compare all guides](docs/guides/README.md)

## Use your other machines

Any Linux x86-64 host reachable via a command can serve as a worker. Enroll workers once:

[Sortie](https://github.com/maci0/sortie) sessions (default), by [session name](docs/contracts/configuration.md#worker-names):

```sh
gust workers set gust-1 gust-2
```

Passwordless SSH hosts:

```sh
GUST_PROVIDER=ssh gust workers set office-1 office-2
```

Custom command (e.g., running Docker container `builder`):

```sh
GUST_PROVIDER='docker exec -i {name} sh -c {script}' gust workers set builder
```

Verify connectivity, then build normally:

```sh
gust workers check
gust zig build
```

Local CPUs run first so builds that fit locally [skip network latency](docs/reports/routing.md). Slow or failed remote jobs fall back locally; Gust never starts or stops machines.

> [!IMPORTANT]
> Workers receive source inputs and return executable code run locally. Enroll only trusted machines; see [trust and privacy](docs/architecture/trust.md).

See [Sortie setup](docs/cookbook/sortie.md) and [other providers](docs/cookbook/providers.md).

## Other build tools

Gust detects installed tools without changing your project. For C and C++, it can use a local cache, send cache misses to configured `distcc` hosts, or use the original compiler. [How Gust chooses a backend](docs/cookbook/traditional.md#c-and-c-backend-selection).

| Project | Command | How Gust handles compilation |
| --- | --- | --- |
| **Cargo** | `gust cargo build` | Uses installed `sccache` or [Gust's Rust cache and workers](docs/cookbook/traditional.md#cargo-and-rustc). |
| **Make** | `gust make -j8` | Routes compiler names on `PATH` through `ccache`, `distcc` or `sccache`. Preserves Make's job limits. |
| **CMake** | `gust cmake -S . -B build`<br>`gust cmake --build build` | Configures a [compiler launcher](docs/cookbook/traditional.md#cmake) for `ccache`, `distcc` or `sccache`. Explicit launchers take precedence. |
| **Ninja** | `gust ninja` | Routes compiler names through `ccache`, `distcc` or `sccache`. Absolute compiler paths bypass the aliases. |
| **Arch Linux packages** | `gust makepkg` | Respects `makepkg`'s [`BUILDENV` settings](docs/cookbook/traditional.md#arch-linux-packages) when selecting `ccache`, `distcc` or `sccache`. Packaging stays local. |
| **Cosmopolitan** | `gust cosmocc -c main.c` | [Gust's local cache](docs/cookbook/traditional.md#cosmopolitan-cosmocc) stores both architecture outputs together, including builds through Make, Ninja and CMake. |

Rust, C, and C++ also overflow to workers when `-j` exceeds local CPUs:

```sh
gust cargo build -j 32
gust make -j 32
```

Gust then uses its own cache: 32 Rust crates rebuilt cleanly in [0.8 s vs 32 s](docs/reports/rust-rebuilds.md), and thousands of gRPC, OpenCV, and LLVM units [compiled on workers](docs/reports/cpp-workers.md). Requires Linux x86-64 on both sides and [Bubblewrap](https://github.com/containers/bubblewrap) on workers (no remote compiler needed) for [rustc](docs/cookbook/traditional.md#cargo-and-rustc) and [GCC](docs/cookbook/traditional.md#workers-for-c-and-c). Other C compilers can use [distcc over Sortie](docs/cookbook/distcc.md).

Wrap an entire interactive session with `gust bash` or `gust zsh`.

## Everyday commands

| Command | Action |
| --- | --- |
| `gust --trace …` | Log every cache and worker decision |
| `gust --local …` | Compile locally only |
| `gust --no-cache …` | Bypass Gust and run the original tool |
| `gust doctor` | Check installation and suggest fixes |
| `gust workers list` | List enrolled workers |
| `gust cache` | Inspect, verify, prune, or clear local cache |
| `gust cache stats --worker gust-1` | [Inspect an enrolled worker and preview cleanup](docs/cookbook/sortie.md#manage-worker-storage) |
| `gust update` or `gust upgrade` | Install latest release (`--check` to inspect only) |
| `gust completion fish` | Print [shell completion](docs/contracts/cli.md#shell-completion) (Bash, Zsh, Fish) |
| `gust --help` | List all commands and settings |

## Compatibility

| Feature | Linux x86-64 | Linux ARM64 | macOS 13+ |
| --- | :---: | :---: | :---: |
| Local builds and cache | ✓ | ✓ | ✓ |
| Cache C code in Zig projects | ✓ | ✓ | |
| Dispatch Zig, Rust, C, C++ to workers | ✓ | | |
| Act as a worker | ✓ | | |

Tested on **Zig 0.17.1 and 0.16.0**. Other 0.16/0.17 releases are accepted and other versions pass through uncached. Cross-compilation works locally and on workers, including [selected stripped C objects](docs/designs/zig-workers.md#first-worker-route-for-zig-c-objects) for explicit Linux musl targets. Other Zig builds with C code compile locally and restore in the same directory because debug information can contain paths.

Full test suites run on Linux x86-64; other platforms run startup checks per release. Build from source with `make install` (Go 1.27.5).

## For agents

The [Gust skill](skills/gust/SKILL.md) teaches coding agents to run builds, parse JSON traces, and verify placement. Link it from a checkout:

```sh
make install-skill
```

`gust schema` outputs the full CLI schema as JSON.

## Update or uninstall

Check for a newer release without installing it. Run `gust update` to install it.

```sh
gust update --check
```

On Linux, uninstalling removes only `~/.local/bin/gust`. Your settings and cache stay. Close worker sessions first, then check the path that the preview prints.

```sh
gust workers disconnect
gust uninstall --dry-run
```

Remove that program.

```sh
gust uninstall --yes
```

On macOS, delete the installed file yourself.

```sh
rm ~/.local/bin/gust
```

## Learn more

| Topic | Reference |
| --- | --- |
| Check whether Gust supports my language or compiler | [Supported programming languages](docs/contracts/languages.md) |
| Fix a problem | [Troubleshooting](docs/cookbook/troubleshooting.md) |
| Look up a command or setting | [Command line](docs/contracts/cli.md) · [Configuration](docs/contracts/configuration.md) |
| See the CLI standards Gust draws on | [CLI Spec](https://clispec.dev/) · [Command Line Interface Guidelines](https://clig.dev/) |
| Update or go back to an older version | [Update guide](docs/cookbook/update.md) · [Releases](RELEASES.md) · [Changelog](CHANGELOG.md) |
| Build and verify reproducible outputs | [Reproducible builds](docs/cookbook/reproducible-builds.md) |
| See what is planned | [Roadmap](https://ywy50.github.io/gust/?tab=roadmap) · [Detailed plan](docs/roadmaps/plan.md) · [Designs](docs/INDEX.md#designs) |
| Work on Gust | [Contributing](CONTRIBUTING.md) · [AGENTS.md](AGENTS.md) · [Brief](docs/brief.md) |
| Report a security problem | [Security](SECURITY.md) |
| Browse everything | [Documentation index](docs/INDEX.md) · [Glossary](docs/glossary.md) |
