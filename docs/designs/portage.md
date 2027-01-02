---
kind: design
topic: Portage compiler caching
audience: contributors
status: implemented
---

# Let Portage cache sandboxed builds

## Goal

Run an ordinary `emerge` command with its profile, sandbox, package settings and install behavior intact. Offer a one-build request for Portage's native ccache integration.

## Current behavior

[`gust emerge`](../cookbook/traditional.md#gentoo-portage) delegates to installed Portage. Portage [rebuilds the ebuild search path and preloads its sandbox](../research/portage.md). Temporary host compiler aliases are unreliable. Direct worker admission already rejects the preload. `GUST_PORTAGE=ccache` requests Portage's native compiler aliases for one build.

## Design

Resolve `emerge` outside Gust shims and delegate exactly once. Do not wrap the whole process in compiler aliases, inspect private make.conf data or change ebuilds. Ordinary invocations retain Portage's feature selection. Only an explicit request may append the `ccache` feature to the child environment. Portage selects compiler aliases, grants sandbox access and decides which packages may cache.

## Settings

Use `GUST_PORTAGE=ccache` for a single invocation. Consume it before starting Portage. Preserve the [explicit settings](../cookbook/traditional.md#gentoo-portage) and existing wrapper features. This opt-in has environment precedence over profile defaults. A trace reports the request or delegation reason, never an assumed hit.

## Failure handling

If ccache is absent, delegate unchanged. Keep Portage's diagnostics and exit code. Never drop a sandbox feature or strip a preload to qualify a worker.

## Implementation steps

1. Add the command, settings, trace contract and command-level tests.
2. Compare plain and prefixed packages in a checksum-pinned, isolated Gentoo stage with the same local repository and profile.

## Checks

Run only as an unprivileged build user in a network-isolated Bubblewrap root. Force source builds, skip installation, verify sandbox state, compilation, flags, USE, cache statistics, edited inputs, diagnostic status and the extracted image. No host configuration changes.

## Measurement

Record tool versions, source compile counts, elapsed time, CPU and peak memory for plain, cold and warm builds. Never gate on timing.

## Out of scope

No automatic package installation, host merge, direct worker compilation or general validation of third-party ebuilds.
