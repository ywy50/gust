#!/usr/bin/env bash
set -euo pipefail

if [[ $# != 3 || $(uname -sm) != "Linux x86_64" ]]; then
    echo "Usage on Linux x86-64: scripts/headless.sh bash scripts/cppcheck/filc.sh bin/gust FILC_ARCHIVE ZLIB_ARCHIVE" >&2
    exit 2
fi
gust=$(realpath -e "$1")
example=$(realpath -e "$(dirname "$0")/../../examples/c")
filc=$(realpath -e "$2")
zlib=$(realpath -e "$3")
for tool in sha256sum patchelf jq bwrap nm /usr/bin/time; do
    command -v "$tool" >/dev/null || { echo "Missing $tool" >&2; exit 2; }
done
root=$(mktemp -d "${TMPDIR:-/tmp}/gust-filc.XXXXXXXX")
trap 'rm -rf "$root"' EXIT
install -m700 "$(dirname "$0")/standin.sh" "$root/sortie"
cd "$root"
printf '%s  %s\n' \
    aab538401f78a47ab261ee79afed8c6b99e1d4848e263ae159a75b03c1288da1 "$filc" \
    02dd159783677a749c04adbdd02b55b8a2bcc7e054f51b76b549199a916ad584 "$zlib" |
    sha256sum --quiet -c -
tar xf "$filc"
tar xf "$zlib"
toolchain=$root/filc-0.687-linux-x86_64
(cd "$toolchain" && ./setup.sh) >setup.log 2>&1 || { cat setup.log >&2; exit 1; }
mkdir worker client
export PATH="$toolchain/build/bin:/usr/bin:/bin" HOME="$root/client" LC_ALL=C SOURCE_DATE_EPOCH=1600000000
unset MAKEFLAGS GNUMAKEFLAGS MAKELEVEL MFLAGS GUST_PROVIDER GUST_VIA GUST_WORKER_BIN GUST_TRACE
unset GUST_DISTCC CCACHE_PREFIX CCACHE_PREFIX_CPP DISTCC_HOSTS CFLAGS CXXFLAGS CPPFLAGS LDFLAGS
export GUST_CONFIG="$root/config" GUST_ROUTE=remote GUST_WORKERS=gust-gcc-fixture GUST_KEEPALIVE=off
export GUST_WORKER_SLOTS=1 GUST_CACHE_DIR="$root/fixture"
export GUST_SORTIE="$root/sortie" FIXTURE_ROOT="$root"

cat >unit.c <<'EOF'
#include <stdfil.h>
#include "scale.h"
#ifndef __FILC__
#error expected Fil-C
#endif
int scale(int *value) { int unused; return *value * SCALE; }
EOF
printf '#include <cstdio>\nint f() { return std::puts("ok"); }\n' >unit.cpp
echo '#define SCALE 3' >scale.h
compile() {
    local expected=$1 driver=$2 source=$3
    shift 3
    local args=(-g -Wall -MD -c "$source" -o unit.o)
    "$driver" "${args[@]}" 2>plain.err
    sha256sum unit.o unit.d >expected
    rm unit.o unit.d
    "$gust" --trace=json "$@" "$driver" "${args[@]}" 2>trace || { cat trace >&2; exit 1; }
    sha256sum --quiet -c expected
    grep -v '^{"event":' trace >gust.err || true
    diff -u plain.err gust.err
    jq -Res --arg event "$expected" '
        [split("\n")[] | fromjson? | select(.command=="filc" and .event!="unavailable")] |
        length == 1 and .[0].event == $event and
        (if $event=="remote" then .[0].worker=="gust-gcc-fixture" and (.[0].cached|not)
         elif $event=="hit" then .[0].cached else true end)' trace >/dev/null ||
        { cat trace >&2; exit 1; }
}
GUST_WORKERS=off compile local filcc unit.c
compile hit filcc unit.c --local
echo '#define SCALE 4' >scale.h
compile remote filcc unit.c
compile hit filcc unit.c
compile remote fil++ unit.cpp
compile remote clang unit.c
compile remote clang++ unit.cpp
printf '\n' >>"$toolchain/pizfix/stdfil-include/stdfil.h"
compile remote filcc unit.c
printf '\0' >>"$toolchain/pizfix/lib/filc_crt.o"
compile remote filcc unit.c
truncate -s -1 "$toolchain/pizfix/lib/filc_crt.o"
echo '#define SCALE 5' >scale.h
touch down
compile local filcc unit.c
rm down
compile hit filcc unit.c
for failure in missing syntax; do
    if [[ $failure == missing ]]; then
        rm scale.h
    else
        echo 'invalid C;' >scale.h
    fi
    plain=0
    filcc -c unit.c 2>plain.err || plain=$?
    [[ $plain != 0 ]]
    for _ in 1 2; do
        actual=0
        "$gust" --trace=json filcc -c unit.c 2>trace || actual=$?
        [[ $actual == "$plain" ]]
        grep -v '^{"event":' trace >gust.err
        diff -u plain.err gust.err
        jq -Res '[split("\n")[] | fromjson? | select(.command=="filc") | .event] == ["local"]' trace >/dev/null
    done
done
echo 'PASS  Driver aliases, C/C++ bytes, depfiles, diagnostics, local replay, edits and worker loss'

# Keep the public build's toolchain and worker cache cold.
rm -rf worker
mkdir worker
export GUST_CACHE_DIR="$root/zlib-cache"
cd zlib-1.4
CC=filcc ./configure --static >configure.log
printf '%-9s %8s %8s %8s %10s %8s %8s\n' ROUTE WALL_S USER_S SYS_S RSS_KIB IN_BLK OUT_BLK
build() {
    local label=$1
    shift
    make clean >/dev/null
    /usr/bin/time -f "$label %e %U %S %M %I %O" -o "$label.time" "$@" make -j2 >"$label.out" 2>"$label.trace" ||
        { tail -20 "$label.trace" >&2; exit 1; }
    awk '{printf "%-9s %8s %8s %8s %10s %8s %8s\n",$1,$2,$3,$4,$5,$6,$7}' "$label.time"
    make test >"$label.tests"
    grep -q 'zlib test OK' "$label.tests"
    grep -q 'zlib 64-bit test OK' "$label.tests"
    sha256sum -- *.o libz.a example example64 minigzip minigzip64 >"$label.sha"
    [[ $(wc -l <"$label.sha") == 24 ]]
    nm -g --defined-only --format=posix -- *.o | awk '{print $1, $2}' >"$label.symbols"
    if [[ $label != plain ]]; then
        diff -u plain.tests "$label.tests"
        diff -u plain.symbols "$label.symbols"
    fi
}
routes() {
    local label=$1 remote=$2 hits=$3
    jq -Rrc 'fromjson? | select(.command=="filc")' "$label.trace" >events
    jq -es --argjson remote "$remote" --argjson hits "$hits" '
        length==23 and ([.[]|select(.event=="local" and .name==null)] | length)==4 and
        ([.[]|select(.event=="hit" and .cached)] | length)==$hits and
        ([.[]|select(.event=="remote" and .worker=="gust-gcc-fixture" and
            .input_bytes>0 and .output_bytes>0 and (.cached|not))] | length)==$remote' events >/dev/null ||
        { cat events >&2; exit 1; }
    jq -r 'select(.name!=null) | .name' events | sort | diff -u sources -
    jq -rs --arg label "$label" '[$label, (map(.tool_wire_sent_bytes // 0)|add),
        (map(.wire_sent_bytes // 0)|add), (map(.wire_received_bytes // 0)|add)]|@tsv' events >>wire
}
build plain
awk '/^filcc / && / -c / {print $NF}' plain.out | sed 's|.*/||' | sort >sources
[[ $(wc -l <sources) == 19 ]]
build repeat
build worker "$gust" --trace=json
routes worker 19 0
build replay "$gust" --trace=json
routes replay 0 19
diff -u worker.sha replay.sha
for label in repeat worker; do
    awk -v label="$label" 'NR==FNR {a[$2]=$1;next} a[$2]==$1 {n++}
        END {printf "%s matched %d/24 plain hashes\n",label,n}' plain.sha "$label.sha"
done
printf 'ROUTE\tTOOL_SENT\tACTION_SENT\tACTION_RECEIVED\n'
cat wire
echo 'PASS  zlib exported symbols, upstream tests, 19 remote objects, four local links and byte-exact replay'

# Keep the project guide independent of the zlib and driver caches.
cd "$root"
mkdir -p compass/src first second
cp "$example/Makefile" compass/
cp "$example"/src/{north.c,compass.c,compass.h} compass/src/
unset GUST_SORTIE
export GUST_WORKERS=first,second GUST_CACHE_DIR="$root/guide-cache"
export GUST_PROVIDER="env -i HOME=$root/{name} PATH=/usr/bin:/bin LC_ALL=C sh -c {script}"
for driver in filcc fil++; do
    args=(-C compass -B -j2 "CC=$driver" "BUILD=build/$driver" "build/$driver/north")
    if [[ $driver == fil++ ]]; then
        args+=('CFLAGS=-x c++ -std=c++17 -O2')
    fi
    make "${args[@]}" >/dev/null
    test "$(compass/build/"$driver"/north)" = north
    "$gust" --trace=json make "${args[@]}" >/dev/null 2>guide.trace ||
        { cat guide.trace >&2; exit 1; }
    test "$(compass/build/"$driver"/north)" = north
    jq -Res '[split("\n")[] | fromjson? | select(.command=="filc")] |
        length == 3 and any(.[]; .event=="local" and .name==null) and
        ([.[] | select(.event=="remote" and .cached==false)] |
            (map(.name) | sort) == ["compass.c", "north.c"] and
            (map(.worker) | sort) == ["first", "second"])' guide.trace >/dev/null ||
        { cat guide.trace >&2; exit 1; }
done
echo 'PASS  Both Fil-C guide builds used two workers, linked locally and printed north'
