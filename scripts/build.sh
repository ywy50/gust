#!/usr/bin/env bash
set -euo pipefail
export LC_ALL=C TZ=UTC GOENV=off GOWORK=off GOFIPS140=off GOFLAGS=
toolchain=$(awk '$1 == "go" { print $2; exit }' "$(dirname "$0")/../go.mod")
test -n "$toolchain"
export GOTOOLCHAIN="go$toolchain"
if [[ $# != 1 ]]; then
    echo 'Usage: scripts/build.sh OUTPUT' >&2
    exit 2
fi
go=${GO:-go}
zig=${ZIG:-zig}
system=${GOOS:-$("$go" env GOOS)}
cpu=${GOARCH:-$("$go" env GOARCH)}
mode=${GUST_BUILD_SHIM:-auto}
revision=${REVISION:-$(git rev-parse --short=12 HEAD 2>/dev/null || echo unknown)}
version=${VERSION:-dev}
flags="-s -w -X main.version=$version -X main.revision=$revision"
tags=()
case "$mode" in
    auto|on|off) ;;
    *) echo 'GUST_BUILD_SHIM must be auto, on or off' >&2; exit 2 ;;
esac
if [[ $mode != off && $("$zig" version 2>/dev/null || true) == 0.17.1 ]]; then
    case "$system/$cpu" in
        linux/amd64) triple=x86_64-linux-musl ;;
        linux/arm64) triple=aarch64-linux-musl ;;
        darwin/amd64) triple=x86_64-macos ;;
        darwin/arm64) triple=aarch64-macos ;;
        *) echo "Unsupported platform $system/$cpu" >&2; exit 2 ;;
    esac
    dir=internal/shim/generated
    mkdir -p "$dir"
    args=(build-exe internal/shim/shim.zig -Osafe -fsingle-threaded -fstrip -fPIE
        -target "$triple" -mcpu baseline -femit-bin="$dir/${system}_${cpu}")
    # Keep release builds, overrides and cross builds on the direct path.
    if [[ $version != dev || $go != go || $zig != zig || $system/$cpu != linux/amd64 ||
          -n ${GOFLAGS:-} || -n ${ZIG_LIBC+x} || -n ${ZIG_LOCAL_CACHE_DIR+x} || $(uname -sm) != 'Linux x86_64' ]] ||
        ! CGO_ENABLED=0 GOEXPERIMENT=simd "$go" run -trimpath ./scripts/shimcache "${args[@]}" 2>/dev/null; then
        "$zig" "${args[@]}"
    fi
    tags=(-tags=gustshim)
elif [[ $mode == on ]]; then
    echo 'Zig 0.17.1 is required to embed the native shim' >&2
    exit 1
fi
# Only the x86-64 source scanner uses Go's SIMD package. Set the variable for
# every target so that a developer's own experiments never reach a build.
experiment=
if [[ $cpu == amd64 ]]; then experiment=simd; fi
CGO_ENABLED=0 GOEXPERIMENT="$experiment" GOAMD64=v1 GOARM64=v8.0 GOOS="$system" GOARCH="$cpu" "$go" build -trimpath \
    "${tags[@]}" -ldflags "$flags" -o "$1" ./cmd/gust
