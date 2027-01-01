#!/bin/sh
# Claude Code PreToolUse hook blocking slow foreground Bash commands (>30 s).
# Reads JSON on stdin; quotes inside commands are escaped, so unescaped keys are top-level fields.
set -eu
limit=30000
call=$(cat)

if printf '%s' "$call" | grep -Eq '"run_in_background"[[:space:]]*:[[:space:]]*true'; then
    exit 0
fi

refuse() {
    echo "$1 Run it again with run_in_background set to true, then continue with other work. See AGENTS.md, Background work." >&2
    exit 2
}

timeout=$(printf '%s' "$call" | grep -Eo '"timeout"[[:space:]]*:[[:space:]]*[0-9]+' | grep -Eo '[0-9]+$' | head -n 1 || true)
if [ -n "$timeout" ] && [ "$timeout" -gt "$limit" ]; then
    refuse "A foreground command may take at most 30 seconds."
fi

# Known slow commands, wherever a shell command can begin. Text inside a
# commit message or document does not match.
start='("command"[[:space:]]*:[[:space:]]*"|\\n|[;&|(])[[:space:]]*'
prefix='((time|env|exec|timeout [0-9]+[smh]?|[A-Za-z_]+=[^[:space:]"]*|(\./)?scripts/headless\.sh)[[:space:]]+)*'
slow='(make[[:space:]]+([^;&|"]*[[:space:]])?(test|check|coverage|smoke|fleetcheck|containercheck|ccodecheck|cosmocheck|distcccheck|traditional-smoke|shimcheck|shimbench|engines|enginecheck|enginebench|input-check|projectcheck|rebrew-stock-check)'
slow="$slow"'|(\./)?scripts/([a-z]+-smoke|release-check|release-stage|container-check|rebrew-verify-pair|rebrew-image-pack|rebrew-worker-setup|rebrew-worker-stage)\.sh'
slow="$slow"'|make[[:space:]]+([^;&|"]*[[:space:]])?kernelwire|((bash|sh)[[:space:]]+)?(\./)?scripts/(kernelwire/(check|live)|cppcheck/(live|clang))\.sh'
slow="$slow"'|go[[:space:]]+run[[:space:]]+\./scripts/[a-z]+'
slow="$slow"'|((bash|sh)[[:space:]]+)?(\./)?scripts/rustlink/check\.sh'
slow="$slow"'|make[[:space:]]+([^;&|"]*[[:space:]])?jvmcheck|go[[:space:]]+test[[:space:]][^;&|"]*\./scripts/(gocheck|jvmcheck|fleetcheck)'
slow="$slow"'|make[[:space:]]+([^;&|"]*[[:space:]])?zigsurvey(-public-coverage)?'
slow="$slow"'|make[[:space:]]+([^;&|"]*[[:space:]])?harecheck|((bash|sh)[[:space:]]+)?(\./)?scripts/harecheck/(check|coverage)\.sh'
slow="$slow"'|make[[:space:]]+([^;&|"]*[[:space:]])?c3check|((bash|sh)[[:space:]]+)?(\./)?scripts/c3check\.sh'
slow="$slow"'|make[[:space:]]+([^;&|"]*[[:space:]])?(buildtoolcheck|bitbakecheck)'
slow="$slow"'|make[[:space:]]+([^;&|"]*[[:space:]])?rustcheck|go[[:space:]]+test[[:space:]][^;&|"]*-rust-gust(=[^;&|"]*)?'
slow="$slow"'|make[[:space:]]+([^;&|"]*[[:space:]])?filccheck|((bash|sh)[[:space:]]+)?(\./)?scripts/cppcheck/filc(-live)?\.sh'
slow="$slow"'|make[[:space:]]+([^;&|"]*[[:space:]])?nativeclientscheck|((bash|sh)[[:space:]]+)?(\./)?scripts/nativeclients/(check|fixture)\.sh'
slow="$slow"'|make[[:space:]]+([^;&|"]*[[:space:]])?portagecheck|((bash|sh)[[:space:]]+)?(\./)?scripts/portage/check\.sh'
slow="$slow"'|make[[:space:]]+([^;&|"]*[[:space:]])?nixcheck|((bash|sh)[[:space:]]+)?(\./)?scripts/nix-check\.sh'
slow="$slow"'|make[[:space:]]+([^;&|"]*[[:space:]])?turbocheck|((bash|sh)[[:space:]]+)?(\./)?scripts/cppcheck/turbo\.sh'
slow="$slow"'|go[[:space:]]+test[[:space:]][^;&|"]*(\./\.\.\.|-bench|-fuzz|-race)'
slow="$slow"'|go[[:space:]]+test[[:space:]][^;&|"]*TestInstalledSwiftPM[^;&|"]*'
slow="$slow"'|(uv[[:space:]]+run[^;&|"]*|\./)scripts/(compare-builds|rebrew-bench|rebrew-cli-check|rebrew-stock-check|rebrew-action-check|rebrew-worker-smoke)\.py)'
if printf '%s' "$call" | grep -Eq "$start$prefix$slow([[:space:]\"\\\\;&|)]|\$)"; then
    refuse "This check or benchmark can be slow."
fi
