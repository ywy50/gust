---
kind: template
topic: project guides
audience: contributors, agents
---

# Project guide template

Use a project guide when a maintainer needs to adapt their code or build graph. Use a [cookbook](cookbook.md) for a repeatable operation such as enrolling workers. Keep supported versions and platforms in the [language contract](../contracts/languages.md).

Give each guide a stable path under `docs/guides/` so another repository can link to it directly. Set `kind` to `guide`, give the page a specific `topic` and name its `audience`. Link it from the project guides and [documentation index](../INDEX.md). Follow the [Zig example](../guides/zig.md).

[How to use Gust](https://ywy50.github.io/gust/?tab=languages) on GitHub Pages shows every guide. It uses the first paragraph as the answer, the first table as a picture of who does what and each second-level heading as a closed section. Keep the text before the first heading under 400 words. Use headings, paragraphs, tables, flat lists and fenced code.

Title the guide with the outcome. Open with the smallest unit of parallel work, what a single build produces and when no project edits are needed. Keep these four headings in order so readers can link to them.

Before the first heading, follow one program through the build. Name each input, the machine that processes it, its intermediate output and where that output goes next. Explain unfamiliar file extensions at first use. Identify which machine links the program and what the reader should see when it runs.

## In your project

Show how to inspect an existing build. Explain the smallest useful change to its source or build files, how independent steps join and how to preserve ordinary builds without Gust. Link directly to the relevant files.

## Try the example

Link [the matching Gust build and worker setup](../guides/README.md#set-up-the-examples) from every language page. List prerequisites, supported tools, working directory and a small runnable example. Distinguish commands for the reader's project from commands that require a Gust checkout. Explain any forced worker settings. Stop on build failure before running an executable from a previous build.

## Verify the build

Give commands to compare with the original build, verify behavior and distinguish multiple actual workers from cache hits, retries and local fallback. Link the maintained test or evidence and distinguish stand-ins from live hosts.

## Limits

Name the operations that stay local, likely reasons for seeing no distribution and when the change could slow the build. Link the relevant troubleshooting steps.
