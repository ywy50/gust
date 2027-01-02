# Contributing to Gust

## Quick start

```sh
git clone https://github.com/ywy50/gust
cd gust
make build
GUST_TEST_ZIG=zig make check
make plan
```

Requires Go 1.27.5, Git, Make, Bash, Zig 0.17.1, and Node.js. CI runs `GUST_TEST_ZIG=zig make check`; without that variable the Zig compiler tests skip. Pull requests also run `make coverage` and `make pagescheck`.

## Before you start

1. Read [PRD 0001](docs/prds/0001-gust.md) (requirements) and [the brief](docs/brief.md) (working rules).
2. Pick an open task from [milestones](docs/roadmaps/plan.md#milestones).
3. Read its [design](docs/INDEX.md#designs); write or update one before a larger change.

## Make the change

See [development.md](docs/cookbook/development.md) for the code map and required checks. Run tests via the [headless wrapper](docs/cookbook/headless.md) (enforces memory/process limits).

Update tests, docs, roadmap, and changelog together. `make check` rejects undocumented commands, settings, trace events, Make targets, and packages.

## Send it

Keep one topic per commit, omit tool attribution, and state which checks ran and on which platform. Report security issues per [SECURITY.md](SECURITY.md). Agents follow [AGENTS.md](AGENTS.md).
