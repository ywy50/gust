#!/usr/bin/env bash
# Build the example on two throwaway Docker containers, with Docker as the
# provider. The image has to exist locally. The containers get no network.
set -euo pipefail
repo=$(cd "$(dirname "$0")/.." && pwd)
gust=${1:-"$repo/bin/gust"}
image=${GUST_TEST_IMAGE:-debian:stable-slim}
zig=$(readlink -f "$(command -v "${GUST_ZIG:-zig}")")
docker image inspect "$image" >/dev/null 2>&1 || {
    echo "container-check: set GUST_TEST_IMAGE to a local Linux image with a shell" >&2
    exit 1
}
stage=$(mktemp -d "${TMPDIR:-/tmp}/gust-container.XXXXXXXX")
names=("gust-check-$$-1" "gust-check-$$-2")
cleanup() {
    docker rm -f "${names[@]}" >/dev/null 2>&1 || true
    rm -rf "$stage"
}
trap cleanup EXIT
for name in "${names[@]}"; do
    docker run -d --rm --init --name "$name" --network none --cpus 2 --memory 3g --pids-limit 400 \
        -v "$(dirname "$zig"):/opt/zig:ro" -e PATH=/opt/zig:/usr/sbin:/usr/bin:/sbin:/bin \
        "$image" sleep 600 >/dev/null
done
export GUST_PROVIDER='docker exec -i {name} sh -c {script}' GUST_WORKERS="${names[0]},${names[1]}"
export GUST_CONFIG="$stage/none" GUST_CACHE_DIR="$stage/cache" GUST_ROUTE=remote GUST_KEEPALIVE=off GUST_TRACE=1
unset GUST_VIA GUST_SORTIE
"$gust" workers check
cp -R "$repo"/examples/zig/{build.zig,src} "$stage"
cd "$stage"
"$gust" zig build 2>trace.log || { cat trace.log >&2; exit 1; }
grep '^gust: remote' trace.log
for name in "${names[@]}"; do
    grep -q "^gust: remote .* $name " trace.log || { echo "container-check: $name compiled nothing" >&2; exit 1; }
done
grep -q ' 0 local   4 remote   0 pass-through' trace.log || { cat trace.log >&2; exit 1; }
for name in north east south west; do
    test "$(./zig-out/bin/"$name" 2>&1)" = "$name"
done
echo "PASS  Four programs compiled in two containers"
