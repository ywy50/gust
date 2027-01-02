---
kind: index
topic: gust
audience: users, operators, contributors
---

# Gust documentation

| Task | Page |
| --- | --- |
| Run a complete example | [Quick start](../README.md#quick-start) |
| Adapt a project for distributed compilation | [Project guides by language](guides/README.md) · [How to use Gust](https://ywy50.github.io/gust/?tab=languages) |
| See two workers build one executable | [Distributed compilation diagram](../README.md#how-distributed-compilation-works) |
| Change where Zig compiles each object and watch an edit take effect | [How Gust works](https://ywy50.github.io/gust/?tab=architecture) |
| Structure Zig code for parallel compilation | [Build one Zig executable on two workers](guides/zig.md) |
| Follow one compiler call to a worker and back | [Transfers, verification and recovery](architecture/build.md#one-compilation-across-the-network) |
| See how Gust looks for a finished copy of one file | [Caching](https://ywy50.github.io/gust/?tab=routing) |
| Watch a whole build spread over the client and its workers | [Scheduling](https://ywy50.github.io/gust/?tab=scheduling) · [Settings](contracts/configuration.md) |
| Check which languages and compilers Gust can cache or distribute | [Supported programming languages](contracts/languages.md) |
| Build one Go executable on multiple workers | [Go packages](guides/go.md) |
| Build one Hare executable on multiple workers | [Hare modules](guides/hare.md) |
| Link two separately compiled C3 objects into one executable | [C3 objects](guides/c3.md) |
| Find out what was asked for and how to work | [The brief](brief.md) |
| Use Gust from an agent | [Agent skill](../skills/gust/SKILL.md) |
| Fix a problem | [Troubleshooting](cookbook/troubleshooting.md) |
| Update or roll back | [Update guide](cookbook/update.md) |
| Settings and file paths | [Configuration](contracts/configuration.md) |
| Trust boundaries and data sent | [Trust and privacy](architecture/trust.md) |
| Vocabulary | [Glossary](glossary.md) |
| Code map, Make targets, and checks | [Development guide](cookbook/development.md) |
| Measure performance or resource changes | [Performance cookbook](cookbook/performance.md) |
| Support a new Zig version | [Zig version cookbook](cookbook/zig-version.md) |
| Add or change documentation | [Documentation cookbook](cookbook/documentation.md) |
| Learn from an earlier failure | [Runaway test, 2026-12-31](incidents/2026-12-31-runaway-test.md) |
| Wrap Make, CMake, Ninja, Cargo, Rebrew and compiler drivers | [Traditional compiler tools](cookbook/traditional.md) |
| Build one C or C++ executable on two workers | [Separate objects with GCC, Clang and Fil-C](guides/c-cpp.md) |
| Build one Rust executable on two workers | [Independent library crates with Cargo](guides/rust.md) |
| Choose a command or interpret a trace | [CLI contract](contracts/cli.md) |
| Follow a build from the client to an installed file | [Build architecture](architecture/build.md) |
| Understand why work is split by compiler invocation | [Decision 0001](decisions/0001-compiler-boundary.md) |
| See the releases ahead and what each needs | [Milestones](roadmaps/plan.md#milestones) · [Roadmap](https://ywy50.github.io/gust/?tab=roadmap) |
| Understand why sessions stay open | [Decision 0003](decisions/0003-kept-sessions.md) |
| Understand the use of Go's SIMD package | [Decision 0004](decisions/0004-simd-scanner.md) · [Measurements](reports/scanner.md) |
| Understand the language split | [Decision 0002](decisions/0002-implementation.md) |
| Keep tests off the desktop, including cross-compiles | [Headless checks and Gamescope](cookbook/headless.md) |
| Verify reproducible builds (`SOURCE_DATE_EPOCH`, `BUILD_PATH_PREFIX_MAP`, `diffoscope`) | [Reproducible builds](cookbook/reproducible-builds.md) |
| Set up trusted Sortie workers | [Sortie setup](cookbook/sortie.md) |
| SSH, container, or pod workers | [Other providers](cookbook/providers.md) |
| C/C++ cache misses over Sortie | [distcc over Sortie](cookbook/distcc.md) |
| Verify worker distribution and recovery | [Fleet verification](cookbook/fleet.md) |
| Worker cache cleanup and space accounting | [Cache measurements](reports/worker-cache.md) |
| Removing a Linux user installation | [Isolated uninstall verification](reports/uninstall.md) |
| Gentoo package contents and compiler cache hits | [Portage comparison](reports/portage.md) |
| Force a sandboxed Nix source build | [Declared Zig wrapper and object comparison](reports/nix.md) |
| Test changes and cache hits | [Verification](cookbook/verification.md) |
| Zig shim vs Go binary | [Shim measurements](reports/shim.md) |
| Eight-way Go/Zig engine comparison | [Engine measurements](reports/engines.md) |
| Warm Make and Cargo dispatch | [Delegation measurements](reports/delegation.md) |
| Native Bazel and Buck2 actions | [Client verification](reports/native-clients.md) |
| Native and managed MSBuild output parity | [MSBuild measurements](reports/msbuild.md) |
| C/C++ preprocessing limits | [Preprocessing counterexamples](reports/cpp-preprocessing.md) |
| Fil-C compiler placement, replay and runtime isolation | [Fil-C measurements](reports/filc.md) |
| Native Rust worker inputs/outputs | [Rust input checks](reports/rust-inputs.md) |
| Go archive and binary parity on Sortie | [Go package measurements](reports/go-builds.md) |
| Hare cache, worker and edit checks | [Hare measurements](reports/hare.md) |
| Rust linker selection, symbol versions and edited builds | [Native Rust links](reports/rust-links.md) |
| In-place output retention savings | [Output measurements](reports/outputs.md) |
| Cold compiler output capture | [Capture measurements](reports/capture.md) |
| Cold builds with empty and populated compiler caches | [Combined measurements](reports/cold-builds.md) · [First Maker compilation](reports/cold-builds.md#first-maker-compilation) |
| Startup memoization savings | [Startup measurements](reports/startup.md) |
| Native CPU query overhead | [Native CPU detection](reports/native.md) |
| Native ELF linker speed and compatibility | [GCC and Clang comparisons](reports/linkers.md) |
| Session reuse savings | [Session measurements](reports/sessions.md) |
| Cold worker connections and patch base copies | [Worker setup measurements](reports/worker-setup.md) |
| Before and after worker cache discovery | [Automatic under load](https://ywy50.github.io/gust/?route=natural) · [Small automatic build](https://ywy50.github.io/gust/?route=fleet) · [Forced remote](https://ywy50.github.io/gust/?route=remote) · [X570 simulation](https://ywy50.github.io/gust/?route=control) · [Report and protocol](reports/worker-cache-discovery.md) |
| How to verify automatic distribution | [100 paired results](reports/worker-cache-discovery.md#automatic-distribution-under-load) · [Selection checks](https://ywy50.github.io/gust/?route=natural#pilots) · [Measured work per VM](https://ywy50.github.io/gust/?route=natural#proof) · [Participation during measurement](reports/worker-cache-discovery.md#participation-during-measurement) |
| Can four VMs keep compiling alongside a busy client? | [Bigger builds](https://ywy50.github.io/gust/?tab=sustained) · [Pilot protocol](designs/sustained-compilation.md) · [Costs and limits](https://ywy50.github.io/gust/?tab=caveats) |
| What the location index costs | [Compare routes](https://ywy50.github.io/gust/#routes) · [Object placement](https://ywy50.github.io/gust/#placement) · [Scale](https://ywy50.github.io/gust/#scale) · [Directory measurements](reports/routing.md#reading-actual-directory-records) |
| How often a worker job waits for the network | [Round trips per worker job](reports/worker-round-trips.md) |
| Shared relay vs per-stream SSH | [Relay measurements](reports/relay.md) |
| Cached builds vs plain Zig | [Warm build measurements](reports/warm-builds.md) |
| Generated Zig builds and uncached actions | [Project coverage](reports/project-coverage.md) |
| Public Zig build steps ranked by time | [Zig survey](reports/zig-survey.md) |
| Which checks passed and which findings block a release? | [Roadmap readiness review](reports/readiness.md) |
| Caching C code in Zig projects | [C code measurements](reports/zig-c-code.md) |
| Local vs remote routing | [Zig](reports/routing.md) · [Cargo](reports/rust-routing.md) · [C/C++](reports/cpp-workers.md) · [repeated Cargo](reports/rust-rebuilds.md) |
| Toolchain verification costs | [Toolchain measurements](reports/toolchain.md) |
| Hashing and gzip for transfers | [Transfer measurements](reports/codecs.md) |
| Protocol v9 wire byte reduction | [Wire measurements](reports/wire.md) |
| Plan, targets, and history | [Roadmap](roadmaps/plan.md) · [Target projects](roadmaps/target-projects.md) · [Changelog](../CHANGELOG.md) · on GitHub Pages: [roadmap](https://ywy50.github.io/gust/?tab=roadmap), [target projects](https://ywy50.github.io/gust/?tab=targets), [changelog](https://ywy50.github.io/gust/?tab=changelog) |
| Go toolchain adoption | [Go 1.27 adoption](roadmaps/go.md) |
| Rehearse or install releases | [Release guide](../RELEASES.md) |
| Contribute or report security issues | [Contributing](../CONTRIBUTING.md) · [Security policy](../SECURITY.md) |
| Agent and contributor rules | [AGENTS.md](../AGENTS.md) |

## Requirements and decisions

| Document | Answers |
| --- | --- |
| [The brief](brief.md) | Owner requirements and working rules |
| [PRD 0001 · Gust](prds/0001-gust.md) | Users, requirements, and completion state |
| [0001 · Distribute whole compiler invocations](decisions/0001-compiler-boundary.md) | Why a single compilation is never split |
| [0002 · Zig for the shim, Go for the service](decisions/0002-implementation.md) | Why two languages |
| [0003 · Keep Sortie sessions open](decisions/0003-kept-sessions.md) | Why a background keeper exists |
| [0004 · Use Go's SIMD package](decisions/0004-simd-scanner.md) | Why depend on `GOEXPERIMENT=simd` |
| [0005 · Run a relay on the gateway](decisions/0005-relay.md) | Why Gust runs on the SSH gateway |

Decisions are ADRs (`docs/decisions/`). Open questions live at the end of the [design](#designs) they affect.

## Designs

Ordered by priority (**Zig first**). `status` is `planned`, `in progress`, or `implemented`.

| Design | Status |
| --- | --- |
| [Compile Zig on Gust workers](designs/zig-workers.md) | In progress |
| [Selective rebuilds and incremental compilation](designs/incremental-builds.md) | In progress |
| [Fast Zig edits without watch mode](designs/zig-fast-edits.md) | In progress |
| [Find an existing worker result](designs/result-index.md) | Implemented |
| [Cache Zig programs that use C](designs/zig-c-code.md) | In progress |
| [One connection for any number of machines](designs/large-fleets.md) | In progress |
| [Build on anything that can run a command](designs/providers.md) | In progress |
| [Run several jobs per worker](designs/worker-slots.md) | Implemented |
| [How many jobs Zig may start](designs/job-budget.md) | In progress |
| [Compile where it finishes first](designs/scheduling.md) | Implemented |
| [Sustained compilation](designs/sustained-compilation.md) | In progress |
| [How to compare scheduling policies](designs/scheduling-experiments.md) | Planned |
| [Prove Gust on real Zig projects](designs/project-coverage.md) | Implemented |
| [Make the hot path do less](designs/hot-path.md) | In progress |
| [Check which changes the tests exercised](designs/change-coverage.md) | Implemented |
| [A command line that explains itself](designs/cli.md) | In progress |
| [Reuse Sortie sessions](designs/sessions.md) | Implemented |
| [Inspect or prune one enrolled worker](designs/worker-cache.md) | Implemented |
| [Install and update without a checkout](designs/install.md) | In progress |
| [Link C, C++ and Rust faster](designs/linking.md) | In progress |
| [Compile C and C++ on Gust workers](designs/cpp-workers.md) | In progress |
| [Prefix more build commands with Gust](designs/build-tools.md) | In progress |
| [Cache Cosmopolitan builds transparently](designs/cosmopolitan.md) | Implemented |
| [Compile Fil-C objects with the selected driver](designs/filc.md) | Implemented |
| [Let Portage cache sandboxed builds](designs/portage.md) | Implemented |
| [Declare Gust as a Nix build input](designs/nix.md) | Implemented |
| [Compile Rust crates on Gust workers](designs/rust-workers.md) | In progress |
| [Distribute Go packages](designs/go-builds.md) | Implemented |
| [Cache C3 programs and distribute selected objects](designs/c3.md) | In progress |
| [Opt into faster native Rust links](designs/rust-linking.md) | In progress |
| [Preserve JVM build tool decisions](designs/jvm-builds.md) | Implemented |
| [Rebrew command and compiler boundary](designs/rebrew.md) | Implemented |
| [Hare compiler stages](designs/hare.md) | Implemented |
| [Swift Package Manager and Xcode](designs/swift.md) | Implemented |
| [Native C and C++ from MSBuild](designs/msbuild.md) | Implemented |

## Research

Primary-source notes with dates and takeaways for Gust.

| Note | Question |
| --- | --- |
| [Go 1.27](research/go-1.27.md) | Which language, runtime and library changes should Gust use? |
| [Go builds](research/go-builds.md) | Which compiler files and processes can move to a worker? |
| [Uninstall](research/uninstall.md) | How can Gust verify which file is running? |
| [Reaching machines](research/reaching-machines.md) | How do distcc, icecream, sccache and Remote Execution connect to their machines? |
| [Worker cache maintenance](research/worker-cache.md) | Where should cache cleanup and its safeguards run? |
| [Finding cached results](research/result-index.md) | Why must Gust find the exact output and still verify it on the worker? |
| [Nix build inputs](research/nix.md) | How can a derivation include Gust without changing launcher policy? |
| [Zig and scheduling](research/zig-and-scheduling.md) | How does Zig schedule work, and how do other tools choose between local and remote? |
| [Selective rebuilds and incremental compilation](research/incremental-builds.md) | Which languages recompile only changed files, which only changed code inside them, and what can Gust add? |
| [C code in Zig projects](research/zig-c-inputs.md) | Which files does Zig read when a project contains C code? |
| [C, C++ and linkers](research/cpp-and-linkers.md) | How do other tools find inputs and ship compilers, and which linkers are ready? |
| [Build tool compiler selection](research/build-tools.md) | Where can Gust safely intercept Autotools, Meson, SCons and BitBake? |
| [Clang driver discovery](research/clang-workers.md) | What controls the target and header search in an isolated filesystem? |
| [Cosmopolitan toolchain](research/cosmopolitan.md) | How does `cosmocc` compile fat APE objects, and why does `ccache` break it? |
| [Fil-C](research/filc.md) | How can Gust distinguish Fil-C and ordinary Clang? |
| [Gentoo Portage](research/portage.md) | Which compiler routes preserve the ebuild sandbox? |
| [Rust](research/rust.md) | What does a safe cache key for a Rust crate need? |
| [C3](research/c3.md) | Which outputs and host inputs does a C3 action have? |
| [JVM builds](research/jvm-builds.md) | Which shared outputs do Gradle, Maven and sbt already restore? |
| [Rebrew CLI and sandbox research](research/rebrew.md) | Where does Rebrew resolve and isolate compiler actions? |
| [Hare](research/hare.md) | How do tool timestamps, imports and source paths affect a module build? |
| [Swift Package Manager and Clang](research/swift.md) | Which compiler does SwiftPM select and what does it generate? |
| [MSBuild](research/msbuild.md) | Which MSBuild tasks expose a native compiler? |
| [Command line standards](research/cli-standards.md) | Which rules from cli-anything, the CLI Spec and Gauntlet fit Gust? |

## Reports

- [Do fewer, heavier programs use more workers?](reports/large-programs.md) · [16 programs with 258 fields](https://ywy50.github.io/gust/?tab=sustained&trial=3) · [16 programs with four records each](https://ywy50.github.io/gust/?tab=sustained&trial=6) · [309 versus 8,192 at similar CPU cost](https://ywy50.github.io/gust/?tab=sustained&trial=7#similar-work)
- [What Zig compiled](reports/zig-workloads.md) · [Source bytes and lines per program and project](reports/zig-workloads.md#source-size) · [What each comparison tests](reports/zig-workloads.md#what-the-comparisons-test)
- [Why workers supplied under 1% of 8,192 programs](reports/worker-share.md) · [Simulated builds](reports/worker-share/simulated.csv) · [Protocol](designs/scheduling-experiments.md#why-workers-supply-under-1)

- [8,192 Zig programs with 66-field JSON parsers](reports/json-66.md) · [Five-machine measurements](https://ywy50.github.io/gust/?tab=sustained&trial=8) · [Rebuilding the same 8,192 programs](https://ywy50.github.io/gust/?tab=rebuilds&trial=8)
- [Rebuilding the same code](reports/large-programs.md#rebuilding-the-309-programs) · [Which worker returned each program?](https://ywy50.github.io/gust/?tab=rebuilds&trial=7) · [Reproduce the comparison](reports/worker-cache-discovery.md#rebuild-the-same-inputs)
- [Checking the files on each worker before rebuilding](reports/worker-copy-check.md) · [Available programs reused](https://ywy50.github.io/gust/?tab=cache#availability) · [Per-program CSV and timings](https://ywy50.github.io/gust/?tab=rebuilds#verified-copies) · [Definitions and controls](designs/sustained-compilation.md#measure-copies-independently-before-a-rebuild)

- [What happened when four workers joined a timed 8,192-program build?](reports/live-load.md)

- [How much work did larger Zig programs add?](reports/compilation-cost.md)

- [Bigger builds with measured plain Zig and local baselines](https://ywy50.github.io/gust/?tab=sustained#measured-load) · [Per-second observations](reports/cache-discovery/observed-1-baseline.jsonl)

- [How much of a 4,096-program build reached four live workers?](reports/sustained-compilation.md)

- [C3 program cache and live object parity](reports/c3.md)
- [Guild verify preflight and Rebrew CLI parity](reports/rebrew.md) · [Stock unshare loopback](reports/rebrew.md#stock-unshare-loopback)
- [Gradle, Maven and sbt cache restores](reports/jvm-builds.md)
- [Swift Package Manager and Clang comparison](reports/swift.md)

## Templates

| Page | Template |
| --- | --- |
| Product requirements | [templates/prd.md](templates/prd.md) |
| Design | [templates/design.md](templates/design.md) |
| Decision | [templates/decision.md](templates/decision.md) |
| Cookbook | [templates/cookbook.md](templates/cookbook.md) |
| Project guide | [templates/guide.md](templates/guide.md) |
| Report | [templates/report.md](templates/report.md) |
| Incident | [templates/incident.md](templates/incident.md) |
| Research | [templates/research.md](templates/research.md) |

## Where a new fact belongs

- **Cookbook**: repeatable procedure + verification.
- **Contract**: externally visible behavior.
- **Architecture**: running code mapped to files.
- **Research**: dated external sources and links.
- **Design**: feature plan, alternatives, and checks.
- **Decision**: architectural choice and consequences (preserve accepted ADRs; supersede via a linked record).
- **Report**: dated measurements and reproduction steps.
- **Roadmap**: planned work separate from shipped behavior.

Every page under `docs/` requires `kind`, `topic`, and `audience` front matter. Link to the canonical page rather than duplicating facts.
