---
kind: brief
topic: the owner's requirements and standing instructions
audience: contributors, agents
---

# The brief

Owner requirements and standing instructions. Read before [the work queue](roadmaps/plan.md) and update in the same change when an instruction changes. **Nobody should have to give the same instruction twice.**

## What Gust is

Gust (**Give Us Spare Threads**) brings ccache/distcc-style transparent caching, distribution, and cross-compilation to Zig across Sortie machines while keeping traditional toolchains supported.

| Requirement | Home |
| --- | --- |
| Check the full roadmap against the merged code and test evidence. Distinguish verified behavior from release readiness. | [Readiness review](roadmaps/plan.md#readiness-review) |
| Transparent distributed compilation and caching for Zig. **Zig comes first**, before C, C++ and Rust, in the code, the plan and the documentation. | [Zig workers](designs/zig-workers.md) · [Architecture](architecture/build.md) |
| Improve reuse of worker results across builds, even with an empty client cache and a different order of workers or jobs. Keep local hits offline, local slots first in automatic mode, and avoid fleet-wide probes. | [Worker routing](roadmaps/plan.md#2-sortie-distribution) |
| Get all ten flagship projects building through normal commands prefixed with Gust. Automatically split eligible compiler jobs across trusted worker cores without project edits, external compiler wrappers, or per-project remote settings. | [Flagship targets](roadmaps/target-projects.md#flagship-targets-10) |
| Use only explicitly allocated `gust-` sessions for flagship checks. Provision serially within the current allocation and verify placement on enrolled workers. | [Sortie enrollment](cookbook/sortie.md#enroll-sessions-once) |
| Prefix the usual command with `gust zig`, `gust make` or `gust cargo`. Gust does whatever it takes. | [Command line](contracts/cli.md) |
| Keep the CLI Spec and Command Line Interface Guidelines visible as Gust's CLI design references. | [Command line](contracts/cli.md) |
| Cross-compilation works the same way | [Fleet checks](cookbook/fleet.md) |
| Use distcc, ccache and sccache transparently for traditional projects | [Compiler wrappers](cookbook/traditional.md) |
| Run the installed Rebrew CLI with its own CMake graph, runner and isolation. Compare compile-only objects against plain Rebrew using local Guild and HolidayDecomp inputs and publish sanitized measurements. | [Rebrew boundary](designs/rebrew.md) |
| Distribute eligible stock Rebrew compiler work from both `gust cmake` and `gust rebrew verify`. The toolchains are configured on Gust workers. The Rebrew project keeps its normal local configuration. | [Rebrew boundary](designs/rebrew.md) |
| Benchmark the pinned Guild Rebrew `verify` workflow across all available configured targets against `gust rebrew verify`. Keep the checkout and metadata isolated, use `--no-promote`, and verify the root and nested command surface through help. Launcher objects are ancillary evidence. | [Rebrew boundary](designs/rebrew.md) |
| Publish which programming languages Gust supports and where their compiler actions can run | [Supported programming languages](contracts/languages.md) |
| Work with [Sortie](https://github.com/maci0/sortie) machines, end to end, including setting up and reusing the connection | [Sortie guide](cookbook/sortie.md) · [connection work](roadmaps/plan.md#2-sortie-distribution) |
| No limit on the number of machines. The same design has to serve four, 100,000 and even a billion, in an elegant way. Never cap connections or logins. | [Large fleets](designs/large-fleets.md) |
| Distributed compilation for the long term, not specialized on Sortie. Sortie is one provider, and the default. | [Providers](designs/providers.md) |
| One universal Zig shim for every compiler. Go for the coordinator, cache and workers. | [Decision 0002](decisions/0002-implementation.md) |
| Few dependencies. One executable to install. | [Decision 0002](decisions/0002-implementation.md) |
| Faster C and C++ linking | [Linking work](roadmaps/plan.md#4-make-cmake-ninja-c-and-c) |
| Accelerate stock Guild Rebrew builds and full verification on Sortie through `gust cmake` and `gust rebrew verify`. Keep the normal Rebrew project and runner configuration. | [Rebrew compiler boundary](designs/rebrew.md#sortie-worker-route) |
| Install and everyday conveniences on a par with [Gauntlet](https://github.com/maci0/gauntlet), with `update` and `upgrade` spellings as in [Microagent](https://github.com/maci0/microagent) | [Release readiness](roadmaps/plan.md#release-readiness) |
| A beautiful README. Pleasant for people, and equally usable by agents. It opens with what Gust is for: the problem, what changes for the reader, and a picture of it. Lists of features come later. Model it on the READMEs of Gauntlet, Batoneer, NiimBench, Coppiz and Sortie. | [README](../README.md) · [Agent skill](../skills/gust/SKILL.md) |
| Keep the original cache diagram in the README's How it works section. Add the parallel build diagram there. Show each worker's source, the object file it produces, where that file goes and how the executable is linked. Explain the limit of a single compiler invocation. Keep protocol details in the handbook. | [Distributed compilation](../README.md#how-distributed-compilation-works) · [Documentation guide](cookbook/documentation.md) |
| Show how to organize Zig code and `build.zig` for parallel compilation of one executable. Include a runnable example and a way to verify placement on two workers. | [Zig object example](../examples/zig-objects/build.zig) |
| Provide a stable guide per language that another project can link to directly. Show which code and build changes enable parallel compilation of one program, what each machine receives and produces, where each output goes and how to verify placement and behavior. Publish the guides before updating agent instructions. | [Project guides](guides/README.md) |
| The Sortie integration is explained well enough to use without asking | [Sortie guide](cookbook/sortie.md) |

## Performance

For building Gust, pushing changes and running CI, target **100,000× faster** with **99% less resource use**. Preserve behavior, artifact verification and every test. Separate local build time, Git transport, hosted jobs and runner queue time when reporting results.

Reduce total wire bytes by 99% on a large compilation such as Linux. Count both directions, identify the baseline and cache state, and verify the resulting objects and worker route.

Reduce full sender and receiver processing time by 99% on real Zig outputs and submit the changes for review. Include reconstruction, verification and publication. Report framing and wire bytes separately.

The owner's targets are **10,000× faster** and **99% fewer resources**, with no loss of intended behavior. That includes SIMD and other hot-path work. Pursue them in every part of the build that Gust controls.

State these two limits plainly in reports:
- A new compilation still runs the real compiler (Gust parallelizes independent compilations or skips repeated ones; it cannot make one compiler process 10,000× faster).
- A cache hit still checks inputs and restores verified outputs.

Publish measured ratios with workload and baseline (tracked in [resource evidence](roadmaps/plan.md#3-performance-and-resource-use)).

For each optimization, deliver a review-ready pull request. Cover every changed behavior with automated tests and documentation, including failures and fallback. Measure coverage, compare performance and resource use with the previous behavior, and report any shortfall against both targets. Preserve functionality and verification throughout.

After independent review, merge and release of the 0.10.0 follow-ups, prioritize cold Zig builds. Measure a fresh Gust store separately from a clean project that retains cached results. Record which compiler and worker caches were already populated.

Advance the five immediate priorities and the 0.11–0.15 milestones [in parallel](roadmaps/plan.md#next-steps). Review and merge tested pull requests frequently. Keep unsupported cases and outstanding acceptance checks visible.

## Go

Build with the newest stable Go 1.27 release; track release notes and patches in [Go adoption](roadmaps/go.md) and the plan.

## How to work

1. **Keep going.** Releases, green tests, and finished features are checkpoints; continue open tasks until done or stopped.
2. **Write it down first.** Record new instructions here, in [AGENTS.md](../AGENTS.md), or in [plan.md](roadmaps/plan.md) before acting. Plan releases as [milestones](roadmaps/plan.md#milestones) and write a [design](INDEX.md#designs) before larger features.
3. **Keep docs current.** Update guides, contracts, roadmap, and changelog with every change; fill gaps when noticed.
4. **Commit and push very frequently.** Push each finished doc, fix, or tested step individually (contributors without push access open PRs; no committed tool may require a push). Cut verified releases regularly.
5. **Prefer reusable tools.** Parameterized general scripts over one-off commands ([policy](../AGENTS.md#reusable-tools-first)).
6. **Automate anything deterministic.** Encode repeatable procedures/checks in code ([policy](../AGENTS.md#deterministic-automation-is-the-default)).
7. **Run headlessly.** No desktop windows or Wine; use Gamescope headless if a compositor is required ([headless.md](cookbook/headless.md)).
8. **Never overload the owner's machine.** Enforce wrapper [resource limits](cookbook/headless.md#resource-limits) (prevents OOM kills like the runaway test incident).
9. **Weigh options honestly.** Compare alternatives from scratch, never favoring existing code.
10. **Answer directly.** Lead with the result, keep progress concise, and link the commit.
11. **Make doc edits visible.** Edit docs with an edit tool, never a script; report "done" only after pushing to GitHub, naming the files.
12. **Plan first, work autonomously.** Keep docs complete enough to continue without check-ins; ask only for owner decisions while continuing independent tasks.
13. **Never use agent memory.** Persist everything in committed docs ([.claude/settings.json](../.claude/settings.json) disables Claude Code memory).
14. **Research primary sources.** Record source, date, and takeaways in [research](INDEX.md#research) before designing; never design from recollection.
15. **Adopt useful new toolchain features** (e.g., Go 1.27 SIMD) after benchmarking on Gust workloads.
16. **Run slow work (>30 s) in the background.** Enforced by [hook](../scripts/hooks/require-background.sh) ([rule](../AGENTS.md#background-work)).
17. **Finish every slice cleanly.** [Commit and push sanitized evidence](../AGENTS.md#finish-each-slice-of-work), remove temporary files and task-owned caches on every host at the end of each slice, and remove local linked worktrees immediately after merge. The coordinator verifies delegated cleanup.

## Machines and helpers

- Prefix every Sortie VM with `gust-`. Four test sessions are allocated; use freely, never touch other prefixes.
- At most **two subagents** (earlier larger allowances expired).
- Send only the Gust repository identity to the VM provider when launching sessions.

## Reference projects

| Project | Borrow |
| --- | --- |
| [Gauntlet](https://github.com/maci0/gauntlet) | Install, update, `doctor`, Make targets, release checks |
| Batoneer (private) | Agent skill, safe install, doc index |
| [Turbopaseo](https://github.com/maci0/turbopaseo) | Separate guides, measurements, and research |
| [Coppiz](https://github.com/ywy50/coppiz) | ADRs, glossary, brief, roadmap |
| [cli-anything](https://github.com/maci0/cli-anything) | Human/agent CLI rules ([summary](research/cli-standards.md)) |
