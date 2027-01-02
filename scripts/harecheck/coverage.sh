#!/usr/bin/env bash
set -euo pipefail
if [[ $# -ne 2 || ! -x $1 || ! -r $2 ]]; then
    echo 'Usage: scripts/headless.sh bash scripts/harecheck/coverage.sh bin/gust .scratch/coverage.out' >&2
    echo 'First run make build and make coverage in this checkout.' >&2
    exit 2
fi
tmp=$(mktemp -d "${TMPDIR:-/tmp}/gust-hare-coverage.XXXXXXXX")
trap 'rm -rf "$tmp"' EXIT
mkdir "$tmp/counters"
go=${GO:-go}
packages=./internal/app,./internal/harecompile,./internal/worker,./internal/fleet
GUST_WORKER_BIN=$(realpath "$1") "$go" test -timeout 2m -covermode=atomic -coverpkg="$packages" \
    -coverprofile="$tmp/tests.out" -run '^TestHare' ./internal/app ./internal/worker
"$go" build -trimpath -cover -covermode=atomic -coverpkg="./cmd/gust,$packages" -o "$tmp/gust" ./cmd/gust
GOCOVERDIR="$tmp/counters" bash scripts/harecheck/check.sh "$tmp/gust"
"$go" tool covdata textfmt -i="$tmp/counters" -o="$tmp/driver.out"
for file in "$2" "$tmp/tests.out" "$tmp/driver.out"; do
    [[ $(head -n1 "$file") == 'mode: atomic' ]] || { echo "Missing atomic profile $file" >&2; exit 1; }
done
{
    cat "$2"
    tail -n +2 "$tmp/tests.out"
    tail -n +2 "$tmp/driver.out"
} >.scratch/hare-coverage.out
"$go" run ./scripts/changecheck --base "${BASE:-origin/main}" --require-full .scratch/hare-coverage.out
