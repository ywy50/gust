#!/usr/bin/env bash
# Exercise the installer with a stand-in binary and private directories.
set -euo pipefail
root=$(cd "$(dirname "$0")/.." && pwd -P)
work=$(mktemp -d "${TMPDIR:-/tmp}/gust-install-test.XXXXXXXX")
trap 'rm -rf "$work"' EXIT
fail() { echo "install test: $1" >&2; exit 1; }
export HOME="$work/home" GUST_BIN="$work/build"
stub() { printf '#!/bin/sh\necho "%s"\n' "$1" > "$GUST_BIN"; chmod 755 "$GUST_BIN"; }
run() { "$root/scripts/install.sh" "$@" >/dev/null 2>&1; }
stub first
export BINDIR="$work/bin dir"
run binary || fail 'fresh installation'
[[ $("$BINDIR/gust") == first ]] || fail 'installed content'
stub second
run binary || fail 'replacement'
[[ $("$BINDIR/gust") == second ]] || fail 'replaced content'
printf '#!/bin/sh\nexit 1\n' > "$GUST_BIN"
if run binary; then fail 'accepted a broken build'; fi
[[ $("$BINDIR/gust") == second ]] || fail 'lost the working installation'
[[ $(find "$BINDIR" -type f | wc -l) -eq 1 ]] || fail 'left a temporary file'
stub third
ln -s "$BINDIR/gust" "$work/link"
mkdir "$work/linked" && mv "$work/link" "$work/linked/gust"
if BINDIR="$work/linked" run binary; then fail 'replaced a symlink'; fi
mkdir -p "$work/taken/gust"
if BINDIR="$work/taken" run binary; then fail 'replaced a directory'; fi
run skill || fail 'skill link'
[[ -f $HOME/.agents/skills/gust/SKILL.md ]] || fail 'skill content'
run skill || fail 'repeated skill link'
if SKILLDIR="$work/taken" run skill; then fail 'replaced an existing skill'; fi
echo 'Installer checks passed'
