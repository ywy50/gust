#!/usr/bin/env bash
# go test hides skipped tests unless it is verbose. Print the full log and the skip count.
set -euo pipefail
go=${GO:-go}
mkdir -p .scratch
log=.scratch/go-test-report.$$.log
trap 'rm -f "$log"' EXIT
status=0
"$go" test -v "$@" | tee "$log" || status=$?
skips=$(grep -c '^--- SKIP:' "$log" || true)
printf 'skipped tests: %s\n' "$skips"
exit "$status"
