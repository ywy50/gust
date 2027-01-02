#!/usr/bin/env bash
set -euo pipefail

if [[ $# != 2 || ( $1 != --live && $1 != --live-cross && $1 != --offline-cross ) ]] &&
   [[ $# != 3 || ( $1 != --live-cross && $1 != --offline-cross ) || ( $3 != mipsel-linux-gnu && $3 != aarch64-linux-gnu ) ]]; then
    echo 'Usage: scripts/headless.sh bash scripts/cppcheck/live.sh [--live|--live-cross] bin/gust' >&2
    echo '       scripts/headless.sh bash scripts/cppcheck/live.sh [--offline-cross|--live-cross] bin/gust [mipsel-linux-gnu|aarch64-linux-gnu]' >&2
    exit 2
fi
gust=$(realpath "$2")
unset GUST_WORKERS GUST_PROVIDER GUST_VIA GUST_SORTIE MAKEFLAGS MFLAGS GNUMAKEFLAGS MAKELEVEL
root=$(realpath "$(mktemp -d "${TMPDIR:-/tmp}/gust-cppcheck.XXXXXXXX")")
trap 'rm -rf "$root"' EXIT
if [[ $1 == --offline-cross ]]; then
    install -m700 "$(dirname "$0")/standin.sh" "$root/sortie"
    export FIXTURE_ROOT="$root" GUST_SORTIE="$root/sortie" GUST_CONFIG="$root/workers.json" GUST_WORKERS=gust-gcc-fixture
    workers='["gust-gcc-fixture"]'
else
    GUST_CONFIG=$(realpath "${GUST_CONFIG:-${XDG_CONFIG_HOME:-$HOME/.config}/gust/workers.json}")
    export GUST_CONFIG
    workers=$(jq -ce '.workers | select(length > 0 and length <= 4 and (unique | length) == length and all(.[]; test("^gust-[a-zA-Z0-9_.-]+$")))' "$GUST_CONFIG")
fi
cd "$root"
export GUST_CACHE_DIR="$root/cache" GUST_ROUTE=remote GUST_KEEPALIVE=off
export GUST_LOCAL_JOBS=1 GUST_WORKER_SLOTS=1 CCACHE_DISABLE=1 LC_ALL=C
mkdir src
unset CROSS_COMPILE
if [[ $1 != --live ]]; then
    export CROSS_COMPILE="${3:-aarch64-linux-gnu}-"
fi
for i in {1..12}; do
    printf '#include "scale.h"\n#include <stdint.h>\nuint32_t c%d(uint32_t n) { return SCALE*n+%d; }\n' "$i" "$i" >"src/c$i.c"
    if [[ $1 == --live ]]; then
        printf '#include "scale.h"\n#include <vector>\nint cpp%d(std::vector<int> v) { return SCALE*v.at(0)+%d; }\n' "$i" "$i" >"src/cpp$i.cc"
    elif [[ $# == 3 ]]; then
        printf '#include "scale.h"\ntemplate<int K> int scale(int n) { return K*n; }\nint cpp%d(int n) { return scale<SCALE>(n)+%d; }\n' "$i" "$i" >"src/cpp$i.cc"
    fi
done
cat >Makefile <<'EOF'
all: $(patsubst src/%.c,out/%.o,$(wildcard src/*.c)) $(patsubst src/%.cc,out/%.o,$(wildcard src/*.cc))
ifeq ($(CROSS_COMPILE),aarch64-linux-gnu-)
ARM_ASFLAGS := -Wa,-march=armv8.5-a
endif
ifeq ($(CROSS_COMPILE),mipsel-linux-gnu-)
ARCHFLAGS := -ffreestanding
endif
out/%.o: src/%.c
	@$(CROSS_COMPILE)gcc $(ARM_ASFLAGS) $(ARCHFLAGS) -g -O2 -MMD -c $< -o $@
out/%.o: src/%.cc
	@$(CROSS_COMPILE)g++ $(ARCHFLAGS) -g -O2 -MMD -c $< -o $@
EOF
find src -type f -printf '%f\n' | sort >sources
plain() {
    printf '#define SCALE %s\n' "$1" >src/scale.h
    rm -rf out
    mkdir out
    make -j4
    [[ $(find out -type f | wc -l) == $(($(wc -l <sources) * 2)) ]]
    if [[ -n ${CROSS_COMPILE:-} ]]; then
        local header object
        for object in out/*.o; do
            header=$(readelf -h "$object")
            grep -q 'Data:.*little endian' <<<"$header"
            grep -q 'Type:.*REL ' <<<"$header"
            if [[ $CROSS_COMPILE == mipsel-linux-gnu- ]]; then
                grep -q 'Machine:.*MIPS' <<<"$header"
                grep -q 'Class:.*ELF32' <<<"$header"
            else
                grep -q 'Machine:.*AArch64' <<<"$header"
                grep -q 'Class:.*ELF64' <<<"$header"
            fi
        done
    fi
    sha256sum out/* >expected
}
check() {
    local phase=$1 event=$2
    shift 2
    rm -rf out
    mkdir out
    timeout 180 "$gust" --trace=json "$@" 2>"$phase.log" || { tail "$phase.log" >&2; return 1; }
    sha256sum out/* | diff -u expected -
    jq -Rc 'fromjson? | select(.command == "gcc")' "$phase.log" >events
    jq -r .name events | sort | diff -u sources -
    jq -es --arg event "$event" --argjson workers "$workers" '
        all(.[]; .event == $event) and
        ($event != "remote" or ((map(.worker) | unique) == ($workers | sort) and
          all(.[]; .input_bytes > 0 and .output_bytes > 0)))' events >/dev/null ||
        { cat events >&2; return 1; }
    echo "$phase"
    jq -rs 'group_by(.worker)[] | [(.[0].worker // "client"), length, (map(.wire_sent_bytes // 0) | add), (map(.wire_received_bytes // 0) | add)] | @tsv' events
}
plain 3
check initial remote make
check replay hit make
cp expected original
plain 4
if cmp -s original expected; then exit 1; fi
check edited remote bash -c 'make -j4'
