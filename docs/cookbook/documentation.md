---
kind: cookbook
topic: documentation
audience: contributors, agents
---

# Write and maintain documentation

Docs ship with the change so any fresh session can resume from them alone.

## Choose the page

| Fact | Home |
| --- | --- |
| Owner requirement or standing instruction | [brief.md](../brief.md) |
| Repo working rule | [AGENTS.md](../../AGENTS.md) |
| Product requirements and status | [PRD 0001](../prds/0001-gust.md) ([template](../templates/prd.md)) |
| Task order and status | [plan.md](../roadmaps/plan.md) |
| Feature design | `docs/designs/` ([template](../templates/design.md)) |
| Architectural choice | `docs/decisions/` ([template](../templates/decision.md)) |
| Repeatable procedure | `docs/cookbook/` ([template](../templates/cookbook.md)) |
| Adapting another project's code and build for distribution | [Project guide](../templates/guide.md) |
| User-facing behavior | [cli.md](../contracts/cli.md) or [configuration.md](../contracts/configuration.md) |
| Running code map | [architecture/build.md](../architecture/build.md) |
| Measurement | `docs/reports/` ([template](../templates/report.md)) |
| External primary sources | `docs/research/` ([template](../templates/research.md)) |
| Postmortem | `docs/incidents/` ([template](../templates/incident.md)) |
| Term definition | [glossary.md](../glossary.md) |
| User-visible change | [CHANGELOG.md](../../CHANGELOG.md) |

Keep one home per fact and link from other pages.

## Write the page

1. Start from the template with required `kind`, `topic`, and `audience` front matter.
2. Lead with the answer or goal; add background after.
3. Place explanations before command blocks. Use Mermaid for process, topology, and sequence diagrams, with an accessible title and a description where the surrounding text does not explain the flow.
4. Separate shipped behavior from plans.
5. Cite primary sources with dates; mark unverified claims.
6. Omit personal names, accounts, hostnames, and local paths (public repo).

## Keep the plan true

- Open tasks require a milestone; completed tasks require an evidence link.
- Keep design `status` synchronized with [docs/INDEX.md](../INDEX.md#designs).
- Fix wrong docs immediately, even mid-task.

## Check it

Offline handbook and code-coverage checks (index entries, local links, front matter, README command blocks, milestones, and undocumented commands/settings/trace events/Make targets/packages):

```sh
scripts/headless.sh go test ./docs
```

Online external link check:

```sh
make links
```

Also read modified pages for clarity and condensation.

### Preview README diagrams

On Linux, use an installed Mermaid CLI (`mmdc`), its headless Chromium and Bubblewrap. This renders the README in both themes without network access or write access to the checkout outside `.scratch`.

```sh
(
    set -e
    mkdir -p .scratch
    for theme in default dark; do
        scripts/headless.sh bwrap --unshare-net --ro-bind / / \
            --bind "$PWD/.scratch" "$PWD/.scratch" --dev /dev --proc /proc --tmpfs /tmp \
            -- mmdc -t "$theme" -b transparent -i README.md -o ".scratch/$theme.svg"
    done
)
```

Expect two numbered SVGs per theme. Check that each has a title and description. Preserve the [original cache diagram](../../README.md#how-it-works). Show the [distributed build](../../README.md#how-distributed-compilation-works) in the same section with each worker above its output object. Follow both files back to the machine that links them. Inspect the diagram at 328 px and 830 px in both themes for clipping or overlap. Put protocol detail in the [full exchange](../architecture/build.md#one-compilation-across-the-network). Remove the generated previews after review.

## Keep GitHub Pages current

Give each compared version a short, consistent label. Put a visible key beside the results with the release number or exact development commit and a two-worker example. Keep explanations out of column headings. A reader looking at a single row should see both the condition and unit for each quantity. Write “seconds” beside elapsed build times and distinguish them from CPU time and counts of accepted programs.

Explain the workload before its figures. State what one program does and which operation the clock measures. Define every unit where it first appears. Distinguish the number of independent jobs, source bytes and lines per file, the total measured source and the measured CPU cost. Give the compiler's optimization goal separately. Avoid size classes such as “large” or “extra large” without a published numerical definition. Keep headings and labels meaningful even when readers open a direct link.

Put each tab in one labelled group. **Guides** comes first and explains current behavior, in this order: how Gust works, how to use it, caching, scheduling. **Experiments** contains the results, individual studies and their limitations. **Project** looks ahead with the roadmap and target projects and back with the changelog. Separate the groups with a vertical rule on wide screens and a horizontal rule when stacked. Tab names must never wrap. Check the header at 1,420, 1,200, 1,000 and 390 px after adding one. Preserve reading order for the keyboard and screen readers. **How Gust works** is the main page. The logo and the address without a tab open it. Links from before the guides existed, with a route or section but no tab, still open Results. Keep existing report links working.

Update the explanation in the PR that changes the behavior. Put the answer at the top, let readers change the example and put the edge cases below it. A new flag needs a visible choice when it changes the illustrated decision. Name flags that do the same thing in the text. Show how the command, path, output and trace change together.

Keep every tab, including the experiments, to one plain answer, one table that compares everything measured and closed sections for the rest. Add new results as rows. Name them in words and put exact parameters below the name. Use the `pills` helper, labeled radio buttons or a table with a button per row for choices. The tests reject dropdowns and any tab that shows too much text before a section is opened.

Name a tab after what a newcomer gets from it. Somebody who has never seen Gust must know why to click it.

Chat apps show a title, description and [picture](../assets/preview.png) for a shared link. They read them from the start of the page, so keep the `og:` tags above the styles. After changing the [drawing](../assets/preview.svg), render the picture again at the repository root.

```sh
scripts/headless.sh google-chrome-stable --headless=new --hide-scrollbars --window-size=1200,630 --screenshot="$PWD/docs/assets/preview.png" "file://$PWD/docs/assets/preview.svg"
```

**How to use Gust** is built from the [project guides](../guides/README.md) at every publication. Edit the Markdown, never the HTML. To add a language, write its [guide](../templates/guide.md), list it in the guide table and name its first command in [cache-guides.mjs](../../scripts/cache-guides.mjs). The build stops on Markdown it cannot show. The [tests](../../scripts/cache-languages.test.mjs) compare the text with the source. They also check that every link on every tab, and every anchor in this repository it names, exists.

**Roadmap** is built from `VERSION`, the [milestones table](../roadmaps/plan.md#milestones) and the check marks in the plan. Write the release name and scope for somebody who has never seen Gust. A release moves to **Changelog** once `VERSION` reaches it. **Target projects** is built from [target-projects.md](../roadmaps/target-projects.md). A project counts as started once that page lists partial evidence for it. **Changelog** is built from [CHANGELOG.md](../../CHANGELOG.md). The build stops if a milestone names a task the plan does not have, if the newest changelog entry and `VERSION` differ or if one of these files has something the page cannot show.

| When changing | Check these views |
| --- | --- |
| Zig example, build graph, shim, compiler inputs or outputs | How Gust works |
| What leaves the machine, or where plain Zig differs between builds | How Gust works |
| Result lookup, worker stores, gateway, fallback or trace | Caching |
| Which Rust crates use the cache or workers | Caching |
| Placement, local and worker slots, queueing or overtaking | Scheduling |
| Worker results, cache storage, worker wire protocol or toolchain check | How Gust works and Caching |
| Worker compile slots | Caching and Scheduling |
| Route settings or shared client policy | How Gust works, Caching and Scheduling |

Run the same check as the [Pages workflow](../../.github/workflows/pages.yml) from the repository root with Go, Node.js and the target branch available. It compares work since the common ancestor with `origin/main`. Set `BASE` to another target revision when needed.

```sh
make pagescheck
```

1. Follow the check's list of affected views. Update the relevant section of the HTML template or its interaction script. If a refactor preserves the explanation, extend that view's regression tests to demonstrate the unchanged result.
2. Add new source locations to the [coverage rules](../../scripts/cache-freshness.mjs) and test the mapping. A new view needs its own rule, navigation entry, direct link and offline interaction tests.
3. Compare the diagrams with the actual calculator project and scheduler. The fleet test exercises isolated worker processes and passes the same conditions through the page. Add cases for new decisions, including failures. Check phone layout, keyboard operation and reduced motion for presentation changes.
4. Keep the recorded revisions and measurements intact. Append evidence for new runs. Always label an interactive example separately from a measured result.
5. After merge, compare the deployed HTML with the build from that revision and open each changed tab. A green build proves the program checks passed. Review the wording and layout too.

### Preview the interactive build

The [GitHub Pages walkthrough](https://ywy50.github.io/gust/?tab=architecture) follows the [calculator](../guides/zig.md). Check the six combinations of route and code against the project sources and build the offline page.

```sh
scripts/headless.sh node --test scripts/cache-*.test.mjs &&
scripts/headless.sh node scripts/cache-report.mjs .scratch/site
```

In headless Chromium, load the generated `.scratch/site/index.html?tab=architecture` with networking disabled. Check 320, 375 and 1,280 px widths. Both object paths must stay readable without horizontal scrolling, even with details open. Use Tab, arrow keys, Space and Enter to choose, play, pause, step and reset. Change who compiles and what you build during playback. The new choice must play from its first step, the changed program must print 49 and multiplication must come from the client cache. With reduced motion enabled, steps must still be readable without moving markers.

## Publish it

Commit and push docs as soon as ready. In agent sessions, edit with a visible edit tool (never a script) and report "done" only after pushing.
