#!/usr/bin/env bash
set -euo pipefail

gust=$(realpath "${1:-bin/gust}")
objects=$(realpath "$(dirname "$0")/../examples/c3/objects")
mode=${3:---offline}
root=$(mktemp -d "${TMPDIR:-/tmp}/gust-c3check.XXXXXXXX")
trap 'rm -rf "$root"' EXIT
export GUST_KEEPALIVE=off SOURCE_DATE_EPOCH=1700000000
unset GUST_WORKERS GUST_VIA GUST_SORTIE GUST_PROVIDER GUST_WORKER_BIN GUST_ROUTE GUST_TRACE C3C_LIB BUILD_PATH_PREFIX_MAP
if [[ -n ${2:-} ]]; then
    project=$(realpath "$2")
else
    project=$root
    curl -qfsSL --retry 2 --max-time 120 --proto '=https' -o "$root/c3.tgz" https://github.com/c3lang/c3c/releases/download/v0.8.7/c3-linux.tar.gz
    echo "97b06a58b980da272911ced271660174b61a712644fdf725f83e5d1d74c22a5b  $root/c3.tgz" | sha256sum -c --quiet
    tar -C "$root" -xf "$root/c3.tgz"
    export PATH="$root/c3:$PATH"
    for src in hello_world.c3 project.json; do
        curl -qfsSL --retry 2 --max-time 30 --proto '=https' -o "$project/$src" "https://raw.githubusercontent.com/c3lang/c3c/v0.8.7/resources/examples/nolibc/$src"
    done
fi
echo "7b99bf66a509e437750d225b5ff1fef3dabae0c212ceb1ee2f90abfe6cf449d3  $(command -v c3c)" | sha256sum -c --quiet
if [[ "$mode" == --live ]]; then
    config=$(realpath "${GUST_CONFIG:?select an enrolled worker file}")
    jq -e '(.provider // "sortie") == "sortie" and (.workers|length)>0 and all(.workers[]; test("^gust-[a-zA-Z0-9_.-]+$"))' "$config" >/dev/null
    mapfile -t workers < <(jq -r '.workers[]' "$config")
elif [[ "$mode" == --local ]]; then
    workers=()
elif [[ "$mode" == --offline ]]; then
    workers=(gust-test)
    export C3_WORK="$root"
    cat > "$root/sortie" <<'SCRIPT'
#!/bin/sh
set -eu
test "$#" = 4
test "$1" = exec
test "$3" = --
case "$2" in gust-test|gust-app|gust-sum) ;; *) exit 2 ;; esac
exec env -i PATH=/usr/bin:/bin HOME="$C3_WORK/$2" sh -c "$4"
SCRIPT
    chmod +x "$root/sortie"
    export GUST_SORTIE="$root/sortie"
else
    echo 'expected --offline, --local or --live' >&2
    exit 2
fi
export GUST_CONFIG="$root/config"
mkdir "$root/project"
cd "$root/project"
cp "$project/hello_world.c3" "$project/project.json" .
sha256sum -c <<'EOF'
420bd40a333805aaabc7e8329ca109a264779f994555df01efa5014fbd45df7d  hello_world.c3
e3159bea119683d25dba9715acecd4969fce9edd4f2e09b16e234168851e7f15  project.json
EOF
export GUST_CACHE_DIR="$root/local"
measure() {
    local label=$1
    shift
    local TIMEFORMAT="$label %3R %3U %3S"
    { time /usr/bin/time -a -o "$root/memory" -f '%M %I %O' "$@" 2>&3; } 3>&2 2>> "$root/metrics"
}
verify() {
    local route=$1 target=$2
    shift 2
    rm -f "$target"
    measure "$route" "$gust" --trace=json c3c "$@" > "$root/out" 2> "$root/trace"
    cat "$root/trace"
    jq -se --arg event "$route" --arg target "$target" 'length==1 and .[0].event==$event and .[0].command=="c3c" and .[0].name==$target' "$root/trace" >/dev/null
    cmp "$root/plain" "$root/out"
    cmp "$root/reference" "$target"
}
for round in 1 2 3 4 5; do
    export GUST_CACHE_DIR="$root/local-$round"
    rm -f hello_world
    measure plain c3c build > "$root/plain"
    cp hello_world "$root/reference"
    verify local hello_world build
    verify hit hello_world build
    sed -i 's/Hello, C3 World!/Hello, C3 again!/' hello_world.c3
    measure plain-edit c3c build > "$root/plain"
    if cmp -s hello_world "$root/reference"; then echo 'edit had no effect' >&2; exit 1; fi
    cp hello_world "$root/reference"
    verify local hello_world build
    cp "$project/hello_world.c3" .
done
args=(compile-only hello_world.c3 --emit-only hello_world --use-stdlib=no -g0 --threads 1 --x86cpu=baseline --linux-libc=gnu)
obj=obj/linux-x64/hello_world.o
measure plain-object c3c "${args[@]}" > "$root/plain"
cp "$obj" "$root/reference"
verify local "$obj" "${args[@]}"
verify hit "$obj" "${args[@]}"
export GUST_ROUTE=remote
for worker in "${workers[@]}"; do
    if [[ "$mode" == --live ]]; then
        jq --arg name "$worker" '.workers=[$name]' "$config" > "$GUST_CONFIG"
    else
        export GUST_WORKERS="$worker"
    fi
    export GUST_CACHE_DIR="$root/$worker"
    verify remote "$obj" "${args[@]}"
    jq -e --arg name "$worker" '.worker==$name' "$root/trace" >/dev/null
    verify hit "$obj" "${args[@]}"
    export GUST_CACHE_DIR="$root/$worker-other"
    verify remote "$obj" "${args[@]}"
    jq -e --arg name "$worker" '.worker==$name and .cached and .sent_bytes==0 and .tool_sent_bytes==0' "$root/trace" >/dev/null
done
echo 'phase wall_s user_s system_s rss_KiB in_blocks out_blocks'
paste "$root/metrics" "$root/memory"

if [[ $mode == --offline ]]; then
    mkdir "$root/objects"
    cp "$objects"/{Makefile,app.c3,sum.c3} "$root/objects/"
    cd "$root/objects"
    unset MAKEFLAGS MFLAGS GUST_WORKERS
    ln -s "$gust" "$root/gust"
    export PATH="$root:$PATH" GUST_CACHE_DIR="$root/object-cache"
    make -j2
    ./calc
    for file in app.o sum.o calc; do mv "$file" "$file.plain"; done
    make -j2 --output-sync=target \
        APP_C3C='gust --workers=gust-app --trace=json c3c' \
        SUM_C3C='gust --workers=gust-sum --trace=json c3c' 2>trace ||
        { cat trace >&2; exit 1; }
    cat trace
    jq -es 'length == 2 and all(.[]; .event == "remote" and .command == "c3c" and .cached == false)
        and (map([.name, .worker]) | sort) == [["app.o", "gust-app"], ["sum.o", "gust-sum"]]' trace >/dev/null
    for file in app.o sum.o calc; do cmp "$file.plain" "$file"; done
    ./calc
    echo 'Two worker objects and one locally linked C3 program matched plain compilation'
fi
