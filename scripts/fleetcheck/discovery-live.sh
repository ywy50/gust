#!/usr/bin/env bash
set -euo pipefail
if [[ $# != 4 || $1 != --live || ! $4 =~ ^[0-9]{6,9}$ ]]; then
    echo "Usage: scripts/headless.sh bash scripts/fleetcheck/discovery-live.sh --live GUST CONFIG SEED" >&2
    exit 2
fi
gust=$(realpath -e "$2")
config=$(realpath -e "$3")
seed=$4
repo=$(cd "$(dirname "$0")/../.." && pwd)
jq -e '(.provider // "sortie")=="sortie" and (.workers|length)==2 and (.workers|unique|length)==2 and all(.workers[]; test("^gust-[a-zA-Z0-9_.-]+$"))' "$config" >/dev/null
root=$(mktemp -d "${TMPDIR:-/tmp}/gust-discovery.XXXXXXXX")
trap 'rm -rf "$root"' EXIT
unset GUST_VIA GUST_WORKERS GUST_PROVIDER GUST_SORTIE GUST_WORKER_BIN GUST_TRACE
export GUST_CONFIG="$root/config" GUST_ROUTE=remote GUST_KEEPALIVE=off GUST_WORKER_SLOTS=1
test "$(zig version)" = 0.17.1
mkdir "$root/fixture"
cp "$repo"/examples/zig-objects/*.zig "$root/fixture/"
sed -i '/app.addObjectFile/i\        if (comptime std.mem.eql(u8, name, "add")) b.step("one", "Build addition").dependOn(\&obj.step);' "$root/fixture/build.zig"
prepare() {
    local tag=$1
    cp -R "$root/fixture" "$root/$tag"
    for op in add mul; do
        printf '\nexport fn %s_probe() u32 { return %s; }\n' "$op" "$seed" >>"$root/$tag/$op.zig"
    done
    (cd "$root/$tag" && zig build -j2 -Doptimize=small && test "$(zig-out/bin/calc 2>&1)" = 42)
}
measure() {
    local label=$1 scope=$2 source=$3 cache=$4
    shift 4
    jq --arg mode "$scope" 'if $mode=="B" then .workers=.workers[1:2] elif $mode=="A" then .workers=.workers[0:1] else . end' "$config" >"$GUST_CONFIG"
    mkdir "$root/run-$label"
    cp "$root/$source/"*.zig "$root/run-$label/"
    (
        cd "$root/run-$label"
        export GUST_CACHE_DIR="$root/cache-$cache"
        /usr/bin/time -o metrics -f '[%e,%U,%S,%M,%I,%O]' "$gust" --trace=json zig build -j2 -Doptimize=small "$@" 2>trace ||
            { tail -20 trace >&2; exit 1; }
        if [[ $# == 0 ]]; then
            cmp "$root/$source/zig-out/bin/calc" zig-out/bin/calc
            test "$(zig-out/bin/calc 2>&1)" = "$expected"
        fi
        jq -ces --arg label "$label" --argjson jobs "$((2-$#))" --slurpfile meta metrics --slurpfile cfg "$config" '
            [.[]|select(.command=="build-obj" and (.event=="remote" or .event=="hit" or .event=="local"))] as $r |
            if ($r | length)!=$jobs or any(.[];.event=="retry" or .event=="pass") then error("unexpected placement") else
            {phase:$label,metrics:$meta[0],objects:[$r[]|{name,event,cached,sent_bytes,received_bytes,wire_sent_bytes,wire_received_bytes,duration_ms,
              worker:(if .worker==$cfg[0].workers[0] then "A" elif .worker==$cfg[0].workers[1] then "B" elif .event=="hit" then "client" else error("unknown worker") end)}],
              link:[.[]|select(.name=="calc")|.event]} end' trace
    )
}
expected=42
prepare first
measure cold B first seed
measure warm AB first seed
measure only-B AB first fresh
seed=$((10#$seed+1))
prepare overlap
measure seed-B B overlap holder
measure seed-A A overlap spare one
measure scarce AB overlap both
sed -i 's/return a + b;/return a + b + 1;/' "$root/overlap/add.zig"
(cd "$root/overlap" && zig build -j2 -Doptimize=small && test "$(zig-out/bin/calc 2>&1)" = 49)
expected=49
measure edited AB overlap both
