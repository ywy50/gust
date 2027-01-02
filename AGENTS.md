# Working on Gust

Gust means **Give Us Spare Threads**. Zig is the first priority: prefix an ordinary build with `gust` to reuse verified outputs and distribute eligible work without modifying the project.

## Start here every session

1. Read [the brief](docs/brief.md) (owner requirements and standing instructions; **never make the owner repeat one**) and update numbered requirement states in [PRD 0001](docs/prds/0001-gust.md) alongside the work.
2. Run `make plan`. Rerun it **during the session after every checkpoint** and after any context change.
3. Take the next open task in dependency order, Zig first. Complete its code, tests, docs, and roadmap entry together.
4. Commit and push, [finish the slice](#finish-each-slice-of-work), then return to step 2. After each merge, remove its local worktree before starting another slice.

**Document the whole experiment.** Before benchmarking, commit a falsifiable hypothesis, its alternative, the controlled change, fixed inputs, comparison metric and denominator, planned repetitions, ordering, uncertainty analysis and the evidence that would contradict the prediction. Specify environment, versions, actual program behavior, input generator, units, cache state, prior implementation and acceptance checks. Record deviations and failed attempts. Label exploration and retrospective analysis explicitly. Never present a criterion developed after a run as a prior prediction. Follow the [report template](docs/templates/report.md). The [worker cache comparison](docs/reports/worker-cache-discovery.md) has an explicit 100-pair commitment. Keep it visible in `make plan` until the full evidence and public report are verified.

**Keep the baseline before proceeding.** Treat plain Zig and each requested Git revision as measured runs even when they also supply reference files. Record elapsed time, CPU time, peak resident memory, I/O and exit status immediately after each command, before validation or the next command. Preserve the record if validation or a later run fails. Mark verification separately. Never publish a speed comparison without every required baseline and its checked output. Test the missing-record and failed-validation paths.

**Measurement starts with the first pilot.** For sustained compilation, capture simultaneous compiler CPU use on the client and each of the four workers, per-machine placement, hits, misses and output verification for every attempt. Calculate the initial demand from measured rates and record how to increase it before starting. Never gate instrumentation on a successful build, a worker contribution or a minimum share. A miss calls for more evidence and a change in demand. Neither an arbitrary size limit nor a failed threshold completes the pilot. The qualification checks control only the start of the 100 matched pairs. Preserve and publish negative and incomplete observations. Fix missing telemetry before relying on a run.

**Prove the intended path before measuring it.** Every distribution experiment must declare its routing mode, observable workload and success criteria in advance. Require a machine-checked pilot on each revision before the full run. For automatic distributed compilation, verify ordinary defaults and count successful uncached remote compiler actions by distinct enrolled worker. Reservations, lookups, cache hits, forced routes and simulated workers cannot establish this. Check the measured cohort again in the runner and publication CI. Retain local-only trials and failed pilots. Never select trials by hit rate or speed. Label any sample that misses the criteria as inconclusive and keep the task open.

**Do not stop while authorized tasks remain open.** Releases, passing checks, and context changes are checkpoints. Mark tasks complete only with linked evidence.

**Write new instructions down before acting on them:** requirements in the brief, rules here, tasks in the plan, and designs in [docs/designs](docs/INDEX.md#designs). Write and push a design before features that change behavior or span packages. For documentation requests, do them first, edit with a visible edit tool (never a script), confirm the push, and reply with the commit link.

**Never use agent memory for this project.** Work spans machines; commit everything worth keeping to the brief, this file, the plan, [research](docs/INDEX.md#research), or reports. [.claude/settings.json](.claude/settings.json) disables Claude Code memory; other agents follow the same rule.

**Research before designing.** Read current primary sources, record them with links and dates under `docs/research/`, mark anything unverified, and test claims on this codebase where possible.

Read [the plan and acceptance checks](docs/roadmaps/plan.md), [decision 0002](docs/decisions/0002-implementation.md), the working tree, recent commits, and [CHANGELOG.md](CHANGELOG.md) before making changes; preserve unrelated work. Use [development.md](docs/cookbook/development.md) (code map, Make targets, required checks), [Quick start](README.md#quick-start), and [docs/INDEX.md](docs/INDEX.md) to locate contracts and verification procedures.

- Keep **one small universal Zig shim and one Go coordinator** in one release binary. Go owns policy, scheduling, hashing, caches, transfers, and Sortie workers; the shim forwards compiler calls or runs the selected tool. Preserve actual compiler and project settings, and benchmark changes against the existing route.
- Apply [headless operation](docs/cookbook/headless.md), [reusable tooling](#reusable-tools-first), [deterministic checks](#deterministic-automation-is-the-default), and [reproducible builds](#reproducible-builds-are-non-negotiable) from the first command, including investigations, benchmarks, and delegated tasks.
- Use at most two subagents unless granted more, and only allocated `gust-` sessions. Respect current time, fleet, and delegation limits; time-limited permissions end with their task. Never treat historical allocations, benchmark sizes, or examples as new authorization.
- Protect personal data, credentials, and private project data. Use only authorized destinations and repository contexts; keep local identities, secrets, gateway names, and session state out of committed fixtures and logs.
- Keep [the roadmap](docs/roadmaps/plan.md) accurate: separate implemented behavior, verified results, and future work; record unfinished changes and specific blockers so fresh sessions resume without chat history.

## Standalone pull requests

Every PR must be independently reviewable, testable and mergeable into the latest default branch. Each feature gets its own branch, worktree, tests and documentation. Never combine unrelated branches into an integration PR or use one PR to merge other open PRs.

The only exception is a deliberately planned stack. Identify the dependency, base branch and merge order in each stacked PR. Parallel work, a busy CI queue and overlapping changes do not create a stack.

Resolve conflicts on the affected feature branch against the latest default branch. Recheck the diff and run the affected checks there. Review and merge each verified PR separately as soon as it is ready. A blocked PR must not hold up an independent one. Confirm GitHub reports the PR merged and verify its contents on the target branch before reporting success. Clean up its worktree and both local and remote feature branches immediately.

## Finish each slice of work

These requirements apply to every implementation, investigation, benchmark, review and release, including failed attempts. Each agent cleans up its own work. The coordinating agent verifies cleanup across all delegated tasks and authorized hosts.

| Trigger | Required action |
| --- | --- |
| Before reporting a result or deleting its only copy | **Commit and push the evidence to Git.** Confirm the remote commit and link it or its tracked files from the plan. |
| At the end of each slice, even while its PR is open | Collect all results, stop task-owned processes and remove temporary files, logs, downloads, source archives, build outputs, private caches and remote staging directories created for that slice. |
| Immediately after each merge | Remove the merged worktree and its local and remote feature branches. This also applies when someone else merges the PR. |
| Before calling the slice complete | Verify no task-owned processes, disposable files, private caches or merged worktrees remain. Check `git worktree list` and `git worktree prune --dry-run`. |

**What belongs in Git.** Commit reproducible tests or commands and the relevant inputs, versions, baseline, results, limitations and failures in tests, reports or research pages. A PR comment, local log or expiring CI artifact alone is insufficient. Never commit raw logs, cache directories, binaries, personal details, private paths, credentials or session data as evidence. Keep credentials on the client. Once the sanitized evidence is pushed, delete the disposable copies. Do not keep a local evidence archive.

**Publish reproducible comparisons.** Include exact revisions, machine roles, compiler and worker settings, commands, sanitized per-run data, formulas, correctness checks, failures, exclusions and regressions. Keep automatic routing, controlled tests and simulations separate. Commit the data behind every chart. Mark incomplete samples visibly. Update the report and index with each verified increment and check the rendered GitHub Pages URL before announcing publication. Never count a reservation as a hit or a simulated worker as a live machine.

**Safe removal.** From another checkout, confirm the PR merged and its commits are accounted for. Inspect tracked, untracked and ignored files, worktree locks and active users. Use `git worktree remove` without force. Never remove the primary checkout, unrelated files, uncommitted changes, unmerged work or shared caches belonging to other work.

**Branch cleanup.** Fetch the destination, verify that the entire branch tip is reachable from the merged target, and compare the current remote tip with the reviewed commit. Check all worktrees and open PR heads and bases before deletion. Remove only finished task branches in this repository. Preserve the default branch, tags, contributor forks, active work and any branch that has advanced. Verify the local and remote lists afterward. For an intentional stack, wait for dependent PRs to move off a branch before deleting it.

**Blocked cleanup.** Retain only what is still in use or cannot safely be removed. Identify the specific dependency or blocker, the responsible agent and the next cleanup trigger. The coordinator must retry as soon as the blocker clears and report anything still outstanding. A possible future use is insufficient reason to keep files.

## Background work

**Nothing may hold the foreground for more than 5 seconds.** This applies to every command, script and subagent, including ones that do not exist yet. Start it, continue working or reply, and collect results when done; never block in the foreground while the owner waits.

- Claude Code enforces this by time, never by a list of commands. [.claude/settings.json](.claude/settings.json) moves anything still running after 5 seconds to the background, where it continues. [A hook](scripts/hooks/require-background.sh) refuses a higher foreground limit and foreground subagents (`make check` tests it). Set `run_in_background` from the start when you expect a wait.
- Paseo or other agents: use their background task or terminal feature under the same 5 s limit.
- Give each background command its own timeout and log, keep [resource limits](docs/cookbook/headless.md#resource-limits), and run independent checks in parallel only if the machine has headroom.
- Before finishing a task, collect all results and verify no leftover processes remain. Starting a background task is not a passing check.

## Build and verify

- **Run all checks headlessly** (including subagent and release checks) via [scripts/headless.sh](scripts/headless.sh), which enforces [memory and process limits](docs/cookbook/headless.md#resource-limits). Never bypass limits for anything spawning processes; check for leftovers after failures. Keep Windows and other foreign targets compile-only; never open Wine or desktop windows. If a compositor is essential, use [Gamescope's headless backend](docs/cookbook/headless.md); if that fails, report the limitation without a visible retry.
- Prefer Go and Zig standard libraries. Keep the Go fallback interoperable. Put tool-specific code under `internal/`.
- Verification targets:
  - `make check`: formatting, vet, and race tests.
  - `make smoke` (Zig 0.17.1) and [compatibility checks](docs/cookbook/verification.md) for affected versions on compiler changes.
  - `make enginecheck` (Linux x86-64) for benchmark engines or shim protocol changes.
  - `make shimcheck` after building the native payload.
  - `make traditional-smoke` (Make, Ninja, CMake, Cargo) and [wrapper verification](docs/cookbook/traditional.md#verify-the-integration) for installed tools.
  - [Fleet checks](docs/cookbook/fleet.md) for worker changes.
  - `make distcccheck` plus the opt-in live check within the assigned fleet for [distcc Sortie transport](docs/cookbook/distcc.md) changes; keep it on one-shot standard streams and never open a `distccd` listener.
  - `make reprocheck` (and `--self` for build/release changes) for [reproducible-builds.org](https://reproducible-builds.org/) compatibility.
- Assert traces as well as outputs (a successful build can hide a local retry). Never use timing thresholds as correctness gates. Strip local paths and machine-specific personal data before archiving measurements (this repository is public).
- Keep generated data, personal paths, credentials, and VM session state out of the repo. Use `.scratch/` for experiments. Run Python via `uv`.

## Compiler and worker boundaries

- Preserve compiler arguments, exit codes, stdout, and stderr. Keep the local build runner in charge of dependent steps. Cache only successful compilation; never replay program or test results.
- Treat source discovery, compiler identity, target selection, and output validation as one cache contract. Bump the key format when interpretation changes and add an invalidation test for each new input type.
- Use only explicitly allocated `gust-*` Sortie sessions; never touch another project's machine. Provision serially within the allocation. Keep durable results on the host; never assume VM survival.
- Never send the checkout wholesale, launcher environment, or credentials to a worker. Remote output is executable code; enroll trusted workers only.

## Change discipline

**Publish the full experiment.** For every verified batch check Results, Bigger builds, Rebuilds and Costs and limits together. Update affected summaries, denominators, per-worker detail, protocol links and caveats from the committed data. Check deployed pages and direct links. Keep whole-build reuse, worker completion hits, successful directory reads, recovery of previously supplied programs and independently verified availability distinct. Report missing evidence as unknown. Never infer an eligible result from an aggregate count.

**Keep GitHub Pages current as part of every feature.** When a feature, default, flag, build graph, worker, cache, trace or fallback changes, update the affected overview, detailed explanation, interactive controls, example command and diagram in the same PR. Start each view with the answer and explain the mechanism below it. **No dropdowns and no walls of text on any tab, experiments included.** Follow the [layout rules](docs/cookbook/documentation.md#keep-github-pages-current). Look at a screenshot of every changed tab before publishing. Exercise all affected paths against the actual implementation or fixture. Extend the Pages coverage rules for new behavior. Run the report tests and the Pages freshness check before merge. Verify the deployed view after publication. Never rewrite historical observations to match a new release.

- **One home per fact.** Follow [docs/INDEX.md](docs/INDEX.md); update the relevant guide, contract, roadmap, and changelog with every user-visible change, and [skills/gust/SKILL.md](skills/gust/SKILL.md) when commands or traces change. `make check` fails on undocumented commands, settings, trace events, Make targets, or packages. Separate intended behavior, decisions, running code, and measurement reports; index new pages when useful.
- Put a quick start right after a README title, place explanations before executable-only fenced blocks, and keep CLI references aligned with examples.
- Make every table row understandable on its own. Name the applicable tools and conditions in each row. Avoid “Same”, ditto marks and “as above”. Put separate commands on separate lines.
- Put units beside measurements, including both times in a comparison. Label each condition in the row. Use short column headings and a nearby key with the exact release or development revision and a concrete example of the behavior change. Never rely on “old” and “new” to identify versions.
- In progress updates, name the actual publication state. Distinguish a local edit, a pushed branch, an open PR and a merged change. Claim a change is visible on `main` only after checking its contents there. Link to the exact section or commit, and distinguish local checks from hosted checks.
- **Condense documentation and comments.** Evaluate every added or modified Markdown file and code comment against these rules before completing a task (scoped to affected content and relevant dependencies, not repository-wide scans):
  - Maximize information density: cut filler, redundancy, and verbose phrasing; consolidate overlapping statements without altering meaning, scope, applicability, or precedence.
  - Preserve all constraints, invariants, requirements, prohibitions, exceptions, normative distinctions (`MUST`/`SHOULD`/`MAY`), meaningful qualifiers, ordering, dependencies, commands, paths, references, statuses, and decisions.
  - Preserve functional code, machine-readable directives (`//go:`, build tags, front matter, shebangs), annotations, and tooling-sensitive comments unchanged.
  - Leave content unchanged when already concise or when semantic equivalence is uncertain; prioritize accuracy, completeness, and clarity over arbitrary brevity.
- **Commit and push very frequently.** Give each finished document, fix, or tested step its own path-scoped commit and immediate push; docs never wait for code, and do not start a second unit while a finished one is uncommitted. Without push access, push to a fork and open a PR. On rejected push, fetch, read new commits, rebase, and push again—never force. Cut verified releases regularly via [RELEASES.md](RELEASES.md) with matching notes and checksums; never move a released tag or add attribution trailers. Align structure with Gauntlet, Batoneer, Turbopaseo, and Coppiz (with Raftz and Shoreless as secondary doc references).
- **Comment on every PR you fix or change.** Before or right after merging, document each correction, port, or omission on the PR: state the problem, symptom, fixing commit, and test, without personal names, hosts, or local paths.
- Publishing is a checkpoint in ongoing work: recheck [open acceptance checks](docs/roadmaps/plan.md#release-readiness) after each release and continue authorized tasks. Keep install, upgrade, diagnostics, and agent workflows healthy alongside compiler changes. Report real blockers and continue independent items.

## Reusable tools first

Prefer reusable, general-purpose tooling across **every task and subtask** (investigations, VM setup, benchmarks, smoke tests, migrations, packaging, release checks).

- Extend existing commands, libraries, fixtures, or scripts first to keep behavior in one place.
- Turn recurring steps into maintained commands, scripts, or tests in the same change: parameterize paths, commands, worker lists, and versions with sensible defaults and no workstation/account/checkout/fleet assumptions.
- Include repeatable examples, clear failure diagnostics, and verification; test the reusable entry point rather than maintaining hand-run procedures.
- Carry reuse and headless requirements into delegated work and completion checks. Explore in scratch probes, then promote useful findings into maintained tools or tests before closing.

## Deterministic automation is the default

**Implement every deterministically expressible task or check in code and run it every time**—for agents, humans, delegated work, and CI. Never rely on improvisation or eyeballing output a program can assert.

1. Define explicit inputs and observable pass/fail conditions with stable ordering, isolated fixtures, fixed or reported seeds, exact tool versions where compatibility matters, and bounded waits.
2. Encode the procedure once in production code, a reusable tool, or a test; wire it into Make targets and CI and fail nonzero on invariant violations.
3. Verify the result itself: for distributed builds, prove which workers compiled which actions, compare output behavior or file contents, and detect unintended local fallback. Keep timing measurements separate from correctness gates.
4. Document reproduction steps and remaining judgment calls. Where live infrastructure is required, pair a deterministic local protocol test with an opt-in live check.

## Reproducible builds are non-negotiable

[reproducible-builds.org](https://reproducible-builds.org/) compatibility is **non-negotiable** for Gust and the builds it accelerates.

- **Self-reproducible releases:** Native shims and all four release binaries MUST build bit-for-bit identically across checkout paths, `TZ`, `LC_ALL`, `umask`, usernames, and cache directories. Verify with `scripts/headless.sh go run ./scripts/reprocheck --self --all-targets` before changing build or release packaging. Never emit timestamps, build-host paths, unsorted maps, or nondeterministic metadata in release outputs or manifests.
- **Honor specifications:** Parse and validate `SOURCE_DATE_EPOCH` and `BUILD_PATH_PREFIX_MAP` via `internal/repro`. Forward validated `SOURCE_DATE_EPOCH` to compilers (and include it in portable cache keys and worker requests without leaking worker-host env); defer malformed values to the compiler to preserve exact diagnostics and exit codes. Preserve `SOURCE_DATE_EPOCH`, `BUILD_PATH_PREFIX_MAP`, `TZ`, `LC_ALL`, `ZERO_AR_DATE`, `PYTHONHASHSEED`, and `-f*-prefix-map` / `--remap-path-prefix` flags unchanged for traditional tools.
- **Byte-for-byte cache and worker parity:** Cache hits and worker outputs MUST match local builds byte-for-byte for every reproducible compiler mode. Never leak local paths (such as `BUILD_PATH_PREFIX_MAP` source prefixes) or launcher env vars to workers. Sort manifests and inputs deterministically.
- **Prove with `diffoscope`:** Wire checks into `make reprocheck` and CI; compare SHA-256 hashes (never timing thresholds) and diagnose mismatches with `diffoscope`. Document upstream compiler limits (e.g., unstripped Zig debug info or multi-threaded `-Odebug` ID ordering) in [reproducible-builds.md](docs/cookbook/reproducible-builds.md).
