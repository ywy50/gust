#!/usr/bin/env bash
set -euo pipefail
live=0
if [[ ${1:-} == --live ]]; then
    live=1
    shift
    export GUST_CONFIG
    GUST_CONFIG=$(realpath "${GUST_CONFIG:?Set GUST_CONFIG to the assigned workers file}")
    workers=$(jq -ce '.workers | sort | select(length > 0 and length <= 4 and (unique | length) == length and all(.[]; test("^gust-[a-zA-Z0-9_.-]+$")))' "$GUST_CONFIG")
fi
if [[ $# -lt 1 || $# -gt 2 ]]; then
    echo 'Usage: scripts/headless.sh bash scripts/harecheck/check.sh [--live] bin/gust [project-directory]' >&2
    exit 2
fi
gust=$(realpath "$1")
root=$(mktemp -d "${TMPDIR:-/tmp}/gust-harecheck.XXXXXXXX")
trap 'rm -rf "$root"' EXIT
if [[ $# == 2 ]]; then
    project=$(realpath "$2")
else
    project=$root/project
    mkdir -p "$project/foo/inner" "$project/leaf"
    echo 'export def answer: int = 41;' >"$project/leaf/answer.ha"
    echo 'use leaf; export def answer: int = leaf::answer;' >"$project/foo/inner/answer.ha"
    echo 'use foo::inner; export let n: int = inner::answer;' >"$project/main.ha"
    echo 'export fn main() void = { assert(n == inner::answer); };' >>"$project/main.ha"
fi
cd "$project"
[[ $(hare version) == 'hare 0.26.3' && $(harec -v) == 'harec 0.26.3' ]] ||
    { echo 'Expected Hare and harec 0.26.3' >&2; exit 1; }
command -v qbe jq bwrap >/dev/null
export LC_ALL=C SOURCE_DATE_EPOCH=${SOURCE_DATE_EPOCH:-1600000000}
export HARECACHE="$root/hare" GUST_CACHE_DIR="$root/client"
export GUST_ROUTE=remote GUST_KEEPALIVE=off GUST_WORKER_SLOTS=1
unset GUST_WORKERS GUST_PROVIDER GUST_SORTIE GUST_VIA GUST_WORKER_BIN
if (( !live )); then
    export GUST_CONFIG="$root/config" GUST_WORKERS=gust-fixture GUST_WORKER_SLOTS=2
    export GUST_PROVIDER="env -i PATH=/usr/bin:/bin HOME=$root/{name} GOMAXPROCS=2 sh -c {script}"
fi
jobs=2
if (( live )); then jobs=$(jq length <<<"$workers"); fi
args=(hare build -j"$jobs" -R -o "$root/program")
run_build() {
    local phase=$1
    shift
    rm -f "$root/program"
    if [[ $phase != noop ]]; then rm -rf "$HARECACHE"; fi
    /usr/bin/time -f "$phase wall_s=%e user_s=%U sys_s=%S rss_kib=%M in=%I out=%O" -o "$root/time" \
        timeout 120 "$@" "${args[@]}" >"$root/out" 2>"$root/trace" ||
        { cat "$root/trace" >&2; return 1; }
    cat "$root/time"
    [[ ! -s $root/out && -x $root/program ]]
    (
        cd "$HARECACHE"
        find . -type f \( -name '*.ssa' -o -name '*.td' -o -name '*.s' -o -name '*.o' -o -name '*.bin' \) -print0 |
            sort -z | xargs -0 sha256sum
    ) >"$root/hash"
    if [[ $phase == plain* ]]; then
        [[ ! -s $root/trace ]]
        cp "$root/program" "$root/expected"
        cp "$root/hash" "$root/baseline"
    else
        cmp "$root/expected" "$root/program"
        diff -u "$root/baseline" "$root/hash"
    fi
}
events() {
    local n=${2:-$actions}
    jq -es "length == $n and ($1)" "$root/trace" >/dev/null ||
        { echo "Trace mismatch, expected $n events" >&2; cat "$root/trace" >&2; return 1; }
}
run_build plain
modules=$(grep -c '\.ssa$' "$root/baseline")
actions=$((2 * modules))
run_build remote "$gust" --trace=json
events 'length > 0 and all(.[]; .event == "remote") and
    ([.[] | select(.command == "harec")] | length)*2 == length and ([.[] | select(.command == "qbe")] | length)*2 == length'
jq -rs '"actions=\(length) action_wire_bytes=\(map(.wire_sent_bytes + .wire_received_bytes) | add) tool_wire_sent_bytes=\(map(.tool_wire_sent_bytes) | add)"' "$root/trace"
if (( live )); then
    jq -rs 'group_by(.worker)[] | [.[0].worker,length,([.[]|select(.cached|not)]|length)] | @tsv' "$root/trace"
    jq -es --argjson expected "$workers" '([.[]|select(.cached|not)|.worker]|unique) == $expected' "$root/trace" >/dev/null
else
    events 'all(.[]; .worker == "gust-fixture" and (.cached | not))'
    blobs="$root/gust-fixture/.cache/gust/worker/blobs"
    [[ -d $blobs ]]
    if grep -rFql -- "$project" "$blobs"; then
        echo "Unexpected checkout prefix in a worker blob" >&2
        exit 1
    fi
fi
run_build noop "$gust" --trace=json
events 'true' 0
run_build replay "$gust" --trace=json
events 'all(.[]; .event == "hit")'
if (( live )); then exit 0; fi
GUST_CACHE_DIR="$root/local" run_build local "$gust" --local --trace=json
events 'all(.[]; .event == "local" and .reason == "client selected")'
GUST_CACHE_DIR="$root/local" run_build local_replay "$gust" --local --trace=json
events 'all(.[]; .event == "hit")'
if [[ $# == 2 ]]; then exit 0; fi
"$root/program"
GUST_CACHE_DIR="$root/retry" GUST_PROVIDER='false {name} {script}' run_build unavailable "$gust" --trace=json
events 'all(.[]; .event == "local") and any(.[]; .reason | startswith("worker "))'
HAREC=$(command -v harec) run_build explicit "$gust" --trace=json
events '.[0].event == "pass"' 1
run_build bypass "$gust" --no-cache --trace=json
events '.[0].event == "pass"' 1
cp "$root/program" "$root/original"
echo 'export def answer: int = 42;' >leaf/answer.ha
run_build plain_edit
if cmp -s "$root/original" "$root/expected"; then echo "Edit did not change binary" >&2; exit 1; fi
run_build edited "$gust" --trace=json
events 'all(.[]; .event == "hit" or .event == "remote") and
    ([.[] | select(.command == "harec" and .event == "remote" and (.cached | not)) | .name // "main"] | sort) == ["foo::inner","leaf","main"] and
    any(.[]; .command == "qbe" and .event == "remote")'
"$root/program"
echo 'export fn broken() int = missing;' >main.ha
set +e
timeout 60 "${args[@]}" >"$root/plain.out" 2>"$root/plain.err"
plain=$?
timeout 60 "$gust" "${args[@]}" >"$root/gust.out" 2>"$root/gust.err"
wrapped=$?
set -e
[[ $plain -ne 0 && $plain -ne 124 && $plain == "$wrapped" ]]
grep -q 'missing' "$root/plain.err"
cmp "$root/plain.out" "$root/gust.out"
cmp "$root/plain.err" "$root/gust.err"
echo 'Hare driver, artifacts, worker placement, replay, invalidation and diagnostics verified'
