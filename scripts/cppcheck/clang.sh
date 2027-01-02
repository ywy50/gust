#!/usr/bin/env bash
set -euo pipefail

if [[ $# -lt 2 || $# -gt 3 || ( $1 != --offline && $1 != --live ) || ( $1 == --live && $# != 2 ) ]]; then
    echo 'Usage: scripts/headless.sh bash scripts/cppcheck/clang.sh --offline|--live bin/gust [previous-gust]' >&2
    exit 2
fi
mode=$1
gust=$(realpath "$2")
previous=
if [[ $# == 3 ]]; then previous=$(realpath "$3"); fi
unset GUST_WORKERS GUST_PROVIDER GUST_VIA GUST_SORTIE GUST_WORKER_BIN MAKEFLAGS MFLAGS GNUMAKEFLAGS MAKELEVEL
if [[ $mode == --offline ]]; then
    root=$(mktemp -d "${TMPDIR:-/tmp}/gust-clang.XXXXXXXX")
    export GUST_CONFIG="$root/workers.json" FIXTURE_ROOT="$root"
    install -m700 "$(dirname "$0")/standin.sh" "$root/sortie"
    jq -n --arg path "$root/sortie" '{workers:["gust-gcc-fixture"], sortie:$path}' >"$GUST_CONFIG"
else
    root=$(mktemp -d /tmp/gust-clang.XXXXXXXX)
    GUST_CONFIG=$(realpath "${GUST_CONFIG:-${XDG_CONFIG_HOME:-$HOME/.config}/gust/workers.json}")
    export GUST_CONFIG
fi
trap 'rm -rf "$root"' EXIT
workers=$(jq -ce '.workers | select(length > 0 and length <= 4 and (unique | length) == length and all(.[]; test("^gust-[a-zA-Z0-9_.-]+$")))' "$GUST_CONFIG")
cd "$root"
export GUST_CACHE_DIR="$root/cache" GUST_ROUTE=remote GUST_KEEPALIVE=off
export GUST_LOCAL_JOBS=1 GUST_WORKER_SLOTS=1 CCACHE_DISABLE=1 LC_ALL=C
mkdir -p src sdk/usr/include
for i in {1..8}; do
    printf '#include "scale.h"\n#include <stdint.h>\nuint32_t c%d(void) { return SCALE+%d; }\n' "$i" "$i" >"src/c$i.c"
    printf '#include "scale.h"\n#include <map>\n#include <string>\nint cpp%d(std::map<std::string,int> v) { return SCALE+v.at("key"); }\n' "$i" >"src/cpp$i.cc"
done
printf '#include "scale.h"\n.text\n.globl unit\nunit: mov $SCALE, %%eax\nret\n' >src/unit.S
for ext in c cc; do
    printf '#include "scale.h"\n#include <target.h>\nint cross(void) { return SCALE+TARGET; }\n' >"src/arm$ext.$ext"
done
printf '#define TARGET 55\n' >sdk/usr/include/target.h
cat >Makefile <<'EOF'
all: $(patsubst src/%.c,out/%.o,$(wildcard src/*.c)) $(patsubst src/%.cc,out/%.o,$(wildcard src/*.cc)) out/unit.o
out/armc.o out/armcc.o: target := --target=aarch64-linux-gnu --sysroot=sdk
out/%.o: src/%.c
	@clang $(target) -g -O2 -MD -c $< -o $@
out/%.o: src/%.cc
	@clang++ $(target) -g -O2 -MMD -c $< -o $@
out/unit.o: src/unit.S
	@clang -Wp,-MMD,out/unit.d -c $< -o $@
realmode.o: realmode.S
	@clang --target=x86_64-linux-gnu --target=x86_64-linux-gnu -m16 -g -Os -march=i386 -mregparm=3 -mstack-alignment=4 -c $< -o $@
EOF
find src -type f -printf '%f\n' | sort >sources
reset_outputs() {
    rm -rf out
    mkdir out
}
timed() {
    local phase=$1
    shift
    /usr/bin/time -f "$phase wall=%e user=%U system=%S rss_kib=%M" -o timing timeout 240 "$@"
    cat timing
}
compare() {
    local phase=$1 route=$2 program=$3
    reset_outputs
    timed "$phase" "$program" --trace=json make -j4 2>"$phase.log" || { tail "$phase.log" >&2; return 1; }
    sha256sum out/* | diff -u expected -
    jq -Rc 'fromjson? | select(.command == "clang" or .command == "gcc")' "$phase.log" >events
    if [[ $route == local ]]; then
        # Previous Gust did not name an input after rejecting --target.
        [[ $(wc -l <events) == $(wc -l <sources) ]]
    else
        jq -r .name events | sort | diff -u sources -
    fi
    jq -es --arg route "$route" --argjson workers "$workers" '
        all(.[]; .event == $route and ($route == "local" or .command == "clang")) and
        ($route != "remote" or ((map(.worker) | unique) == ($workers | sort) and
          all(.[]; .cached == false and .input_bytes > 0 and .output_bytes > 0)))' events >/dev/null ||
        { cat events >&2; return 1; }
    jq -rs '[length, (group_by(.worker) | map(length) | join(",")),
        (map((.wire_sent_bytes // 0)+(.wire_received_bytes // 0)) | add),
        (map(.tool_wire_sent_bytes // 0) | add)] | @tsv' events
}
for step in initial edited; do
    value=3
    if [[ $step == edited ]]; then value=4; fi
    printf '#define SCALE %d\n' "$value" >src/scale.h
    reset_outputs
    timed "plain-$step" make -j4
    [[ $(find out -type f | wc -l) == $(($(wc -l <sources) * 2)) ]]
    for object in out/arm*.o; do
        header=$(readelf -h "$object")
        grep -q 'Machine:.*AArch64' <<<"$header"
    done
    sha256sum out/* >expected
    if [[ $step == edited ]]; then
        ! cmp -s original expected || exit 1
    fi
    if [[ -n $previous ]]; then
        GUST_CACHE_DIR="$root/baseline" compare "baseline-$step" local "$previous"
    fi
    compare "$step" remote "$gust"
    if [[ $step == initial ]]; then
        cp expected original
        if [[ -n $previous ]]; then
            GUST_CACHE_DIR="$root/baseline" compare baseline-replay local "$previous"
        fi
        compare replay hit "$gust"
    fi
done
if [[ $mode == --offline ]]; then
    cat >CMakeLists.txt <<'EOF'
cmake_minimum_required(VERSION 3.20)
project(fixture C CXX)
add_library(fixture STATIC src/c1.c src/cpp1.cc)
target_compile_options(fixture PRIVATE -g -gsplit-dwarf -fPIC)
EOF
    configure=(-S . -B build -G Ninja -DCMAKE_BUILD_TYPE=Release -DCMAKE_C_COMPILER=/usr/bin/clang -DCMAKE_CXX_COMPILER=/usr/bin/clang++)
    cmake "${configure[@]}" >configure.log
    cmake --build build --parallel 2 >plain.log
    sha256sum build/CMakeFiles/fixture.dir/src/*.{o,dwo} build/libfixture.a >cmake.sha
    [[ $(wc -l <cmake.sha) == 5 ]]
    rm -rf build
    "$gust" cmake "${configure[@]}" >configure.log
    verify_build() {
        local route=$1
        shift
        timeout 120 "$gust" --trace=json "$@" >build.log 2>&1 || { tail build.log >&2; return 1; }
        sha256sum --check --quiet cmake.sha
        jq -R 'fromjson? | select(.command == "clang")' build.log |
            jq -es --arg route "$route" '((map(.name) | sort) == ["c1.c","cpp1.cc"]) and
                all(.[]; .event == $route and ($route != "remote" or (.worker == "gust-gcc-fixture" and .cached == false)))' >/dev/null ||
            { tail build.log >&2; return 1; }
        echo "PASS $route $1"
    }
    verify_build remote cmake --build build --parallel 2
    ninja -C build -t clean >clean.log
    verify_build hit ninja -C build -j2
    printf '.text\n.globl start\nstart: mov $42, %%ax\nret\n' >realmode.S
    make realmode.o
    mv realmode.o plain.o
    timeout 60 "$gust" --trace=json make realmode.o 2>realmode.log
    cmp plain.o realmode.o
    header=$(readelf -h realmode.o)
    grep -q 'Machine:.*Intel 80386' <<<"$header"
    jq -R 'fromjson? | select(.command == "clang")' realmode.log |
        jq -es 'length == 1 and .[0].event == "remote" and .[0].name == "realmode.S" and .[0].cached == false' >/dev/null ||
        { cat realmode.log >&2; exit 1; }
    echo 'PASS real-mode assembly'
    diagnose() {
        local phase=$1 route=$2 status=$3 plain=0 actual=0
        shift 3
        local -a compiler=(clang -Wall -fcolor-diagnostics "$@" -c diagnostic.c -o diagnostic.o)
        rm -f diagnostic.o
        "${compiler[@]}" 2>plain.log || plain=$?
        [[ $plain == "$status" ]]
        if [[ $plain == 0 ]]; then mv diagnostic.o plain.o; fi
        timeout 60 "$gust" --trace=json "${compiler[@]}" 2>gust.log || actual=$?
        [[ $plain == "$actual" ]]
        sed '/^{"event":/d' gust.log | diff -u plain.log -
        if [[ $plain == 0 ]]; then cmp plain.o diagnostic.o; fi
        jq -R 'fromjson? | select(.command == "clang" and .name == "diagnostic.c")' gust.log |
            jq -es --arg route "$route" 'length == 1 and .[0].event == $route' >/dev/null ||
            { cat gust.log >&2; return 1; }
        echo "PASS $phase"
    }
    printf 'int f(void) { int unused; return 1; }\n' >diagnostic.c
    diagnose warning remote 0
    diagnose replay hit 0
    diagnose cpu local 0 -march=native
    printf 'int f(void) { return broken; }\n' >diagnostic.c
    diagnose error local 1
    printf '#include "missing.h"\n' >diagnostic.c
    diagnose missing local 1
    touch down
    printf 'int f(void) { return 3; }\n' >diagnostic.c
    diagnose outage local 0
fi
