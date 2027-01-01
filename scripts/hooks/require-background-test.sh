#!/usr/bin/env bash
# Feed the hook the same JSON Claude Code sends and check each decision.
set -euo pipefail
hook=$(cd "$(dirname "$0")" && pwd -P)/require-background.sh
settings=$(dirname "$hook")/../../.claude/settings.json
failed=0
expect() {
    local want=$1 call=$2 got=0
    printf '%s' "$call" | "$hook" >/dev/null 2>&1 || got=$?
    if [[ $got != "$want" ]]; then
        printf 'expected %s, got %s for %s\n' "$want" "$got" "$call" >&2
        failed=1
    fi
}
foreground() { expect "$1" "{\"tool_name\":\"Bash\",\"tool_input\":{\"command\":\"$2\"${3-}}}"; }

for command in 'make check' 'make containercheck' 'make ccodecheck' 'make cosmocheck' 'scripts/container-check.sh' 'cd x && make smoke' 'GUST_ZIG=zig16 make -j2 smoke' 'make build\nmake fleetcheck' \
    'scripts/headless.sh go test -race ./internal/zig' 'go test ./...' 'timeout 90 make check 2>&1 | tail' \
    'scripts/headless.sh env A=b go test -run X -bench Y ./internal/zig' '( scripts/traditional-smoke.sh )' \
    'make coverage BASE=v0.10.0' 'scripts/headless.sh go run ./scripts/changecheck .scratch/coverage.out' \
    'scripts/headless.sh env GUST_TEST_SWIFT=/usr/bin/swift go test ./internal/app -run TestInstalledSwiftPM' \
    'make projectcheck' 'scripts/headless.sh go run ./scripts/projectcheck --size 256' \
    'make rustcheck' 'scripts/headless.sh go test ./scripts/rustcheck -args -rust-gust=bin/gust' \
    'make jvmcheck' 'scripts/headless.sh go test -v ./scripts/jvmcheck' 'scripts/headless.sh go test -count=1 -v ./scripts/gocheck' \
    'make portagecheck' 'scripts/headless.sh bash scripts/portage/check.sh bin/gust' \
    'make zigsurvey' 'make zigsurvey-public-coverage' 'scripts/headless.sh go run ./scripts/zigsurvey --public' \
    'make buildtoolcheck' 'make bitbakecheck' \
    'make nixcheck' 'scripts/headless.sh bash scripts/nix-check.sh bin/gust' \
    'make turbocheck' 'scripts/headless.sh bash scripts/cppcheck/turbo.sh' \
    'scripts/headless.sh go run ./scripts/fleetcheck --live' 'uv run --offline scripts/compare-builds.py a b' \
    'scripts/headless.sh env GUST_TEST_ZIG=zig go test -v ./scripts/fleetcheck -run TestWorkerAffinity' \
    'scripts/headless.sh bash scripts/kernelwire/live.sh --live bin/gust linux.tar' \
    'scripts/headless.sh bash scripts/cppcheck/live.sh --live bin/gust' \
    'scripts/headless.sh bash scripts/rustlink/check.sh bin/gust 7' \
    'make filccheck' 'scripts/headless.sh bash scripts/cppcheck/filc.sh bin/gust' \
    'scripts/headless.sh bash scripts/cppcheck/filc-live.sh --live bin/gust archive' \
    'scripts/headless.sh bash scripts/cppcheck/clang.sh --offline bin/gust' \
    'make kernelwire' 'scripts/headless.sh bash scripts/kernelwire/check.sh linux.tar' \
    'make harecheck' 'scripts/headless.sh bash scripts/harecheck/check.sh bin/gust' \
    'scripts/headless.sh bash scripts/harecheck/coverage.sh bin/gust .scratch/coverage.out' \
    'make c3check' 'scripts/headless.sh bash scripts/c3check.sh bin/gust' \
    'make nativeclientscheck' 'scripts/headless.sh bash scripts/nativeclients/check.sh --pinned' \
    'bash scripts/nativeclients/fixture.sh' \
    'scripts/headless.sh uv run --offline --no-project scripts/rebrew-bench.py' \
    'scripts/headless.sh uv run --offline --no-project scripts/rebrew-cli-check.py' \
    'make rebrew-stock-check' 'scripts/headless.sh uv run --offline --no-project scripts/rebrew-stock-check.py' \
    'scripts/headless.sh uv run --offline --no-project scripts/rebrew-action-check.py' \
    'scripts/headless.sh uv run --offline --no-project scripts/rebrew-worker-smoke.py' \
    'scripts/rebrew-verify-pair.sh' \
    'scripts/rebrew-image-pack.sh' \
    'scripts/rebrew-worker-setup.sh' \
    'scripts/rebrew-worker-stage.sh'; do
    foreground 2 "$command"
    foreground 0 "$command" ',"run_in_background":true'
done
for command in 'git status' 'make plan' 'make build' 'make install' 'go vet ./...' 'go test ./docs' 'git log -3' \
    'git commit -m \"Run make check in the background\"' 'grep -n \"make check\" AGENTS.md' 'cat scripts/zig-smoke.sh'; do
    foreground 0 "$command"
done
foreground 2 'sleep 40' ',"timeout":60000'
foreground 0 'sleep 1' ',"timeout":20000'
foreground 0 'sleep 40' ',"timeout":60000,"run_in_background": true'
# The words inside a command cannot switch the rule off.
foreground 2 'echo \"run_in_background\":true; make check'

grep -q 'scripts/hooks/require-background.sh' "$settings" || { echo 'the hook is not installed in .claude/settings.json' >&2; failed=1; }
grep -q '"BASH_DEFAULT_TIMEOUT_MS": "30000"' "$settings" || { echo 'the foreground time limit is missing' >&2; failed=1; }
[[ $failed == 0 ]] && echo 'Background rule checks passed'
exit "$failed"
