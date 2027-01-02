---
kind: design
topic: installation and updates
audience: contributors
status: in progress
---

# Install and update without a checkout

## Goal

One-command install, update, rollback, and uninstall without an account, compiler, or checkout.

## Current behavior

| Route | Requirements | State |
| --- | --- | --- |
| [release-install.sh](../../scripts/release-install.sh) | Bash, `curl` | Implemented |
| `gust update` | `curl` | Implemented |
| `make install` | Checkout, Go | Implemented |
| `--from` local install | Release files | Implemented |
| `gust uninstall` | Linux, ordinary user, default binary location | [Preview and confirmed removal](../contracts/cli.md#uninstall) |

Versions ≤0.5.0 lack `gust update` and upgrade once via the installer.

## Design

- **Installer:** Detects Linux/macOS + arch; resolves latest tag via GitHub `releases/latest` redirect (no API/rate limit) unless tag specified; downloads binary + `checksums.txt` over HTTPS into a private sibling dir; requires a unique valid SHA-256 match; atomically renames (refusing symlinks/dirs); reports install path and `PATH` status. Wrapped in a single function invoked on the last line to prevent partial piped execution.
- **Updater:** Fetches one public GitHub API doc via `curl`, downloads assets by numeric ID, verifies sizes, SHA-256, and embedded Go build info (version, commit, platform) without executing the candidate ([update.md](../cookbook/update.md#verification-and-recovery)).
- **Command names:** Keep `gust update` as the canonical spelling, as in Gauntlet. Accept `gust upgrade` with the same options, help, schema and updater, matching Microagent. Verify both names on an isolated binary.
- **Privacy & fallback:** Sends only `gust`/`curl` identity (ignores personal `.curlrc`, honors proxies); falls back to authenticated `gh` CLI if `curl` is missing or refused (covers private forks and anonymous rate limits).
- **Uninstall** previews the running user binary by default or with `--dry-run`. Only `--yes` removes it. Reject the two flags together. Preserve all directories, configuration, caches, skill links, sessions and worker files. No network or worker access.

### User installation verification

The [installer and OS checks](../research/uninstall.md) limit automatic removal to Linux. Require a non-root user with matching real and effective identities, a direct invocation of `$HOME/.local/bin/gust`, safe user-owned directories and a single-link, unprivileged, user-owned executable. Reject symlinks, alternate paths and any mismatch with the live executable. Direct copies at that exact location cannot be distinguished from installer output without receipts. Package-manager users must use their package manager.

Reuse the update lock and anchor operations to the opened installation directory. On confirmation, move the selected entry into a new private directory and verify its identity again before unlinking. On a mismatch restore without overwriting a new entry or report the retained recovery path. Never recursively remove a directory.

## Settings

`BINDIR` (default `~/.local/bin`); positional tag argument installs a specific release.

## Failure handling

Offline/unknown tag, corrupt download, full disk/permissions, lock contention, concurrent replacement, or HTTP downgrade leaves the existing binary intact and cleans up private temp dirs.

## Implementation steps

1. Unauthenticated installer. **Done**
2. Unauthenticated updater with `gh` fallback. **Done**
3. Automate clean-`$HOME` [README walkthrough](../cookbook/verification.md#follow-the-readme-as-a-new-user) in every release. **Done for Linux x86-64.** The job after publishing first runs with the next release.
4. Verify the public updater against [published release assets](../cookbook/update.md#verification-and-recovery). **Done**
5. Implement `gust uninstall`. **Done for the default Linux user path.** [Identity and recovery tests](../../internal/upgrade/uninstall_test.go).
6. Consider Homebrew/AUR/Nix packages after CLI stabilizes.

## Checks

Offline `curl`/`gh` stand-ins test latest/pinned tags, piped script, fallback, bad/missing/duplicate checksums, oversized/refused responses, missing tools, destination symlinks/dirs/perms/leftovers, and absence of leaked tokens/settings. Releases repeat empty-`$HOME` installs with published files.

Test uninstall in a private home with disposable copies. Check preview, confirmation, JSON, links, path substitutions, lock contention, cancellation, fresh replacement and preservation of adjacent files.

## Measurement

None (correctness only).

## Out of scope

Auto background updates, build-time update checks, Windows.

## Open questions

- Add independent release signatures? (GitHub artifact attestations require hosted builds, currently unavailable here.)
