---
kind: cookbook
topic: releases
audience: users, maintainers
---

# Gust releases

## Install a verified binary

Downloads the latest native release, verifies its SHA-256, and replaces `$HOME/.local/bin/gust` (requires Bash and `curl`, no GitHub login; falls back to an authenticated `gh` CLI if `curl` is absent or refused):

```sh
curl -fsSL https://raw.githubusercontent.com/ywy50/gust/main/scripts/release-install.sh | bash
export PATH="$HOME/.local/bin:$PATH"
gust --version
```

Test a specific release alongside an existing install by setting `BINDIR` and passing a tag:

```sh
trial=$(mktemp -d "${TMPDIR:-/tmp}/gust-trial.XXXXXXXX")
BINDIR="$trial" scripts/release-install.sh v0.1.0
"$trial/gust" --version
```

Refuses missing, duplicate, or mismatched checksums, destination symlinks, or a directory named `gust`. Checksums detect corruption; binary and checksum share the GitHub release trust boundary. See [development.md](docs/cookbook/development.md) for source builds.

Install offline from a local `dist` directory (requires explicit tag; verifies matching binary and never falls back to downloading):

```sh
scripts/headless.sh scripts/release-install.sh --from dist "v$(cat VERSION)"
```

## Release files

Each release ships four binaries, `checksums.txt` (covering all four binaries and the manifest), and `build-info.json` (recording Go target, compiler, and full Git revision). Linux binaries are statically linked. All four binaries and embedded shims build bit-for-bit identically across checkout paths, `TZ`, `LC_ALL`, and `umask`; verify with `scripts/headless.sh go run ./scripts/reprocheck --self --all-targets` ([Reproducible builds](docs/cookbook/reproducible-builds.md#reproducing-gust-releases)).

[scripts/build.sh](scripts/build.sh) embeds one native Zig compiler shim per executable (requires Zig 0.17.1 and `-tags=gustshim`, checked in every target's build record). Users still install one executable and choose their project's Zig toolchain.

| Host | Processor | Suffix |
| --- | --- | --- |
| Linux | x86-64 | `linux_amd64` |
| Linux | Arm64 | `linux_arm64` |
| macOS 13+ | Intel | `darwin_amd64` |
| macOS 13+ | Apple silicon | `darwin_arm64` |

## Check the toolchain

Compare the pinned Go version against Go's official stable feed before packaging; on mismatch, review [go.md](docs/roadmaps/go.md), update `go.mod` and release tooling together, and rerun tests:

```sh
make go-latest
```

Offline tests detect drift across `go.mod`, CI, and release tooling. Release builds reset workspace, Go flags, experiments, and CPU defaults, requiring `amd64/v1` or `arm64/v8.0`. Only `GOEXPERIMENT=simd` is permitted (x86-64 only; see [decision 0004](docs/decisions/0004-simd-scanner.md)). Verification checks minimum macOS version in both Mach-O binaries.

## Rehearse locally

Requires Linux x86-64 with Go (selects pinned 1.27.5), Git, Make, Bash, `file`, `gzip`, `sha256sum`, Zig 0.17.1, C/C++ compilers, CMake 3.17+, Ninja, Cargo, and `rustc`. [scripts/release/main.go](scripts/release/main.go) runs fmt, vet, race, and Zig checks, builds all targets, checks build records and tests the native shim's socket protocol and compiler aliases.

The packaged Linux x86-64 binary runs [zig-smoke.sh](scripts/zig-smoke.sh), [traditional-smoke.sh](scripts/traditional-smoke.sh), [offline fleet checks](docs/cookbook/fleet.md#check-offline-first), C source checks and the [generated Zig graph](docs/cookbook/verification.md#generated-zig-projects). Other binaries are inspected as files. The separate `release-check.sh` repeats the graph for each requested compiler, using enrolled Sortie workers only with `--live`.

Use a fresh directory; rehearsals include local edits, record working tree state in the manifest, and leave Git refs and releases untouched:

```sh
stage=$(mktemp -d)
scripts/headless.sh go run ./scripts/release rehearse "$stage/assets"
(cd "$stage/assets" && sha256sum -c checksums.txt)
```

See [verification.md](docs/cookbook/verification.md) for Zig checks. Run release safeguard tests alone (uses a local `gh` double):

```sh
scripts/headless.sh go test -race ./scripts/release
```

## Publish a version

Update [VERSION](VERSION) (`MAJOR.MINOR.PATCH`) and [CHANGELOG.md](CHANGELOG.md) together: keep `## Unreleased` empty, add `## MAJOR.MINOR.PATCH - YYYY-MM-DD` immediately below with at least one bullet, commit, and push to `main` before tagging.

After rehearsing, tag and push from the clean commit on `origin/main` (Git rejects existing tags):

```sh
(
  set -eu
  git fetch --tags origin
  test -z "$(git status --porcelain)"
  git merge-base --is-ancestor HEAD origin/main
  tag="v$(cat VERSION)"
  git tag "$tag" HEAD
  git push origin "refs/tags/$tag"
)
```

[.github/workflows/release.yml](.github/workflows/release.yml) tests `main` pushes and rehearses PRs. On tags it verifies source and changelog, rejects stale versions, builds with the pinned toolchain, and smoke-checks all four hosts; only the final job has write access, reconstructing manifests, verifying the remote tag object, and publishing with the dated changelog entry.

Confirm uploaded assets and URL:

```sh
gh release view "v$(cat VERSION)" --json tagName,url,assets
```

Transient runner failures can retry on the same tag; source fixes require a new version. Published tags and assets are immutable.

## Publish a verified tag locally

If Actions cannot run, an authenticated `gh` maintainer can publish an existing tag via [scripts/release/main.go](scripts/release/main.go) and [scripts/localpublish/main.go](scripts/localpublish/main.go) (uses numeric `GITHUB_REPOSITORY_ID` on both GitHub API hosts, refuses redirects; pass no account names or tokens on the CLI).

Build the publisher once (works from clean checkouts of older tags too):

```sh
stage=$(mktemp -d)
scripts/headless.sh go build -o "$stage/localpublish" ./scripts/localpublish
```

On Linux x86-64 from the clean tagged checkout, [scripts/release-stage.sh](scripts/release-stage.sh) builds in a detached worktree, removes it, and keeps assets and notes (reuse an existing verified package directory if available). `--dry-run` verifies remote tag and `origin/main` OIDs without writing:

```sh
tag="v$(cat VERSION)"
scripts/headless.sh scripts/release-stage.sh "$tag" "$stage/package"
scripts/headless.sh "$stage/localpublish" --dry-run "$GITHUB_REPOSITORY_ID" "$tag" "$stage/package/assets"
```

### Verify a package against real tools

From the clean tagged checkout, [scripts/release-check.sh](scripts/release-check.sh) revalidates tag, manifests, checksums, and reported version before running the packaged binary (default fleet is local):

```sh
scripts/release-check.sh "$stage/package/assets" --zig zig --zig zig16 --installed --distcc
```

Add `--live` for [enrolled workers](docs/cookbook/fleet.md); combining `--live --distcc` also transfers the [temporary server fixture](docs/cookbook/distcc.md#verify-on-enrolled-workers) (requires Zig 0.17.1 on `PATH`; optional `--libpopt` selects a compatible local library):

```sh
scripts/release-check.sh "$stage/package/assets" --live --zig zig --zig zig16 --installed --distcc
```

### Publish and recheck

Publish after checking the preview: fills a matching draft with missing files only, verifies each asset's name, state, size, and GitHub SHA-256, then rechecks remote refs before publishing. Rerun after interrupted uploads; conflicting drafts abort; published releases are read-only:

```sh
scripts/headless.sh "$stage/localpublish" --publish "$GITHUB_REPOSITORY_ID" "$tag" "$stage/package/assets"
```

Read-only verification against a complete published release and changelog:

```sh
scripts/headless.sh "$stage/localpublish" --verify "$GITHUB_REPOSITORY_ID" "$tag" "$stage/package/assets"
```

Offline protocol tests (publication, retries, changed refs, malformed assets; no GitHub traffic):

```sh
scripts/headless.sh go test -race ./scripts/localpublish
```
