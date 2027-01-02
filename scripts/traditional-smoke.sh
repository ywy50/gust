#!/usr/bin/env bash
set -euo pipefail

repo=$(cd "$(dirname "$0")/.." && pwd)
if [[ ${1:-} != --headless-child ]]; then
    exec env -i PATH="$PATH" HOME="$HOME" TMPDIR="${TMPDIR:-/tmp}" LC_ALL=C \
        LD_LIBRARY_PATH="${LD_LIBRARY_PATH:-}" RUSTUP_HOME="${RUSTUP_HOME:-$HOME/.rustup}" \
        "$repo/scripts/headless.sh" bash "$0" --headless-child "$@"
fi
shift

usage(){
    cat <<'HELP'
USAGE
  scripts/traditional-smoke.sh [options] [gust-binary]

OPTIONS
  --installed      Use installed ccache, distcc and sccache
  --require-shim   Require compiler calls through the Zig shims

EXAMPLES
  scripts/traditional-smoke.sh                  Record wrapper calls
  scripts/traditional-smoke.sh --require-shim   Check the release path
HELP
}

installed=0
require_shim=0
while (( $# )); do
    case $1 in
        --installed) installed=1 ;;
        --require-shim) require_shim=1 ;;
        -h|--help) usage; exit 0 ;;
        -*) usage >&2; exit 2 ;;
        *) break ;;
    esac
    shift
done
if (( $# > 1 )); then usage >&2; exit 2; fi
gust=${1:-"$repo/bin/gust"}
gust=$(cd "$(dirname "$gust")" && pwd)/$(basename "$gust")
if [[ ! -x $gust ]]; then echo "missing executable $gust" >&2; exit 1; fi
required=(make cc c++ cmake ninja cargo rustc)
if ((installed)); then required+=(ccache distcc sccache); fi
for name in "${required[@]}"; do
    if ! command -v "$name" >/dev/null; then echo "missing test tool $name" >&2; exit 1; fi
done

stage=$(mktemp -d "${TMPDIR:-/tmp}/gust-traditional-smoke.XXXXXXXX")
cleanup(){
    if ((installed)) && [[ -S ${SCCACHE_SERVER_UDS:-} ]]; then
        sccache --stop-server >/dev/null || true
    fi
    rm -rf "$stage"
}
trap cleanup EXIT
export HOME="$stage/home" GUST="$gust" GUST_TRACE=1 GUST_WORKERS=off
export CARGO_HOME="$HOME/.cargo" CARGO_NET_OFFLINE=true CARGO_BUILD_JOBS=2 RUSTUP_AUTO_INSTALL=0
export CCACHE_DIR="$stage/ccache" CCACHE_CONFIGPATH="$stage/ccache.conf"
export DISTCC_DIR="$stage/distcc" DISTCC_HOSTS=localhost DISTCC_VERBOSE=1 DISTCC_LOG="$stage/distcc.log"
export SCCACHE_SERVER_UDS="$XDG_RUNTIME_DIR/gust-sccache.sock" SCCACHE_DIR="$stage/sccache"
export SCCACHE_IDLE_TIMEOUT=90 CMAKE_BUILD_PARALLEL_LEVEL=2
mkdir -p "$HOME" "$DISTCC_DIR" "$stage/project with spaces/src" "$stage/tools"
: > "$CCACHE_CONFIGPATH"
export PATH="$stage/tools:$PATH" RECORD="$stage/launchers.log" EXPLICIT="$stage/explicit.log"
: > "$RECORD"
: > "$EXPLICIT"
# Non-Zig builds must never invoke external zig (fail even on ignored probes).
cat > "$stage/tools/zig" <<'DENY'
#!/bin/sh
printf 'unexpected Zig invocation\n' >> "${0%/*}/zig-called"
exit 78
DENY
chmod +x "$stage/tools/zig"
if ((installed)); then
    for tool in ccache distcc sccache; do "$tool" --version | sed -n '1p'; done
else
    for name in ccache distcc sccache; do
        cat >"$stage/tools/$name" <<'TOOL'
#!/bin/sh
set -eu
name=${0##*/}
printf '%s %s\n' "$name" "${1##*/}" >> "$RECORD"
if [ "$name" = ccache ]; then
    for arg do
        if [ "$arg" = -c ]; then
            printf 'compile %s\n' "${1##*/}" >> "$RECORD"
            break
        fi
    done
fi
if [ "$name" = ccache ] && [ -n "${CCACHE_PREFIX:-}" ]; then
    exec "$CCACHE_PREFIX" "$@"
fi
exec "$@"
TOOL
        chmod +x "$stage/tools/$name"
    done
fi

cd "$stage/project with spaces"
runlog(){
    local log=$1
    shift
    "$@" >"$log" 2>&1 || { cat "$log" >&2; exit 1; }
}
verify(){
    if ! grep -Eq -- "$1" "$2"; then
        cat "$2" >&2
        printf 'missing %s in %s\n' "$1" "$2" >&2
        exit 1
    fi
}
cc_calls(){
    if ((installed)); then
        ccache --print-stats | awk '/^(direct_cache_hit|preprocessed_cache_hit|cache_miss)[[:space:]]/ {n+=$2} END {print n+0}'
    else
        # Count compiles only (Ninja links may hit aliases without cacheable input).
        awk '/^compile / {n++} END {print n+0}' "$RECORD"
    fi
}
check_calls(){
    local delta
    delta=$(($(cc_calls) - $1))
    if (( delta != $2 )); then
        cat "$3" >&2
        printf 'expected %d ccache compilations in %s, got %d\n' "$2" "$3" "$delta" >&2
        exit 1
    fi
}
check_wrapped(){
    check_calls "$1" 2 "$2"
    verify 'ccache \+ distcc' "$2"
    if ((require_shim)); then
        local calls
        calls=$(grep -Ec 'gust: .*ccache \+ distcc on misses \[Zig shim\]' "$2" || true)
        if (( calls < 2 )); then cat "$2" >&2; echo "missing C and C++ Zig shim calls in $2" >&2; exit 1; fi
    fi
}
check_native(){
    if [[ $("$1") != 42 ]]; then echo "wrong output from $1" >&2; exit 1; fi
}

# Each explicit launcher records the real compiler name then executes it.
for wrapper in "custom launcher" custom-cc custom-cxx; do
    cat > "$stage/tools/$wrapper" <<'WRAPPER'
#!/bin/sh
set -eu
case ${0##*/} in
    custom-cc) set -- "$PLAIN_CC" "$@" ;;
    custom-cxx) set -- "$PLAIN_CXX" "$@" ;;
esac
printf '%s\n' "${1##*/}" >> "$EXPLICIT"
exec "$@"
WRAPPER
    chmod +x "$stage/tools/$wrapper"
done
PLAIN_CC=$(command -v cc)
PLAIN_CXX=$(command -v c++)
export PLAIN_CC PLAIN_CXX
launcher="$stage/tools/custom launcher"

cat > Makefile <<'MAKE'
all:
	+@"$$GUST" make -B -f child.mk all
MAKE
cat > child.mk <<'MAKE'
all: c.o cxx.o
	@printf '%s\n' "$$MAKEFLAGS" > flags.log
c.o: fixture.c
	@$(CC) -c fixture.c -o c.o
cxx.o: fixture.cpp
	@$(CXX) -c fixture.cpp -o cxx.o
MAKE
printf 'int answer(void) { return 42; }\n' > fixture.c
cat > fixture.cpp <<'CPP'
#include <stdio.h>
extern "C" int answer();
int main() { printf("%d\n", answer()); }
CPP
cc -c fixture.c -o control.o
c++ -c fixture.cpp -o control-cxx.o
make --help >make-help.log 2>&1 || true
jobs=(-j2)
if grep -q -- '--jobserver-style' make-help.log; then jobs+=(--jobserver-style=pipe); fi
for run in first second; do
    before=$(cc_calls)
    runlog "$run.log" "$gust" make "${jobs[@]}"
    check_wrapped "$before" "$run.log"
    if grep -q 'jobserver unavailable' "$run.log"; then cat "$run.log" >&2; exit 1; fi
    if grep -q -- '--jobserver-style' make-help.log; then verify '--jobserver-auth=[0-9]+,[0-9]+' flags.log; fi
    cmp c.o control.o
    cmp cxx.o control-cxx.o
done
before=$(cc_calls)
runlog direct.log "$gust" cc -c fixture.c -o direct.o
check_calls "$before" 1 direct.log
if ((require_shim)); then verify 'gust: .*ccache \+ distcc on misses \[Zig shim\]' direct.log; fi
cmp direct.o control.o
if ((installed)); then
    # Absolute ccache must not hit our cc alias and re-enter auto distcc.
    export REAL_CCACHE
    REAL_CCACHE=$(command -v ccache)
    cat > absolute.mk <<'MAKE'
all:
	@"$$REAL_CCACHE" cc -c fixture.c -o explicit.o
MAKE
    before=$(cc_calls)
    runlog absolute.log "$gust" make -f absolute.mk
    check_calls "$before" 1 absolute.log
    if grep -Eq 'gust: +cc ' absolute.log; then cat absolute.log >&2; exit 1; fi
    cmp explicit.o control.o
fi
before=$(cc_calls)
runlog make-custom.log "$gust" make -B -f child.mk CC=custom-cc CXX=custom-cxx
check_calls "$before" 0 make-custom.log
test "$(wc -l < "$EXPLICIT")" -eq 2
cmp c.o control.o
cmp cxx.o control-cxx.o
echo 'Make, jobserver, explicit compilers and direct C compilation passed'

cat > CMakeLists.txt <<'CMAKE'
cmake_minimum_required(VERSION 3.17)
project(gust_fixture LANGUAGES C CXX)
add_executable(gust-native fixture.c fixture.cpp)
CMAKE
runlog configure.log "$gust" cmake -S . -B build -G Ninja
before=$(cc_calls)
runlog cmake.log "$gust" cmake --build build --verbose
check_wrapped "$before" cmake.log
check_native build/gust-native

# Persisted CMake launcher must run original compiler outside Gust without PATH shims.
before=$(cc_calls)
runlog plain-clean.log cmake --build build --target clean
test ! -e build/gust-native
runlog plain.log cmake --build build --verbose
check_calls "$before" 0 plain.log
check_native build/gust-native

runlog configure-custom.log "$gust" cmake -S . -B explicit -G Ninja \
    "-DCMAKE_C_COMPILER_LAUNCHER=$launcher" "-DCMAKE_CXX_COMPILER_LAUNCHER=$launcher"
: > "$EXPLICIT"
before=$(cc_calls)
runlog cmake-custom.log "$gust" cmake --build explicit --verbose
check_calls "$before" 0 cmake-custom.log
test "$(wc -l < "$EXPLICIT")" -eq 2
check_native explicit/gust-native
echo 'CMake configure, wrapped build, plain rebuild and explicit launchers passed'

cat > build.ninja <<'NINJA'
rule compile_c
  command = cc -c $in -o $out
rule compile_cxx
  command = c++ -c $in -o $out
rule link
  command = c++ $in -o $out
build ninja-c.o: compile_c fixture.c
build ninja-cxx.o: compile_cxx fixture.cpp
build ninja-native: link ninja-c.o ninja-cxx.o
NINJA
before=$(cc_calls)
runlog ninja.log "$gust" ninja -j2
check_native ./ninja-native
check_wrapped "$before" ninja.log
if ((require_shim)); then
    verify 'gust: +cc +ccache .*\[Zig shim\]' ninja.log
    verify 'gust: +c\+\+ +ccache .*\[Zig shim\]' ninja.log
fi
echo 'Standalone Ninja C and C++ compilation passed'

mkdir "$stage/rust example"
cp -R "$repo"/examples/rust/{Cargo.toml,Cargo.lock,src} "$stage/rust example/"
(
    cd "$stage/rust example"
    for run in first second; do
        cargo clean --offline --quiet
        export RECORD="$stage/rust-$run.record"
        # A development build would leave the workspace's crates out of sccache 0.20.
        runlog "cargo-$run.log" "$gust" cargo build -vv --release --locked --offline
        verify '(RUSTC_WRAPPER=sccache|sccache via Zig shim) (CARGO_INCREMENTAL=0|SCCACHE_ALLOW_INCREMENTAL=1)' "cargo-$run.log"
        if ((require_shim)); then
            verify 'gust: +cargo +sccache via Zig shim (CARGO_INCREMENTAL=0|SCCACHE_ALLOW_INCREMENTAL=1)' "cargo-$run.log"
            verify 'Running .*gust-rustc.* --crate-name gust_compass ' "cargo-$run.log"
        fi
        for direction in north east south west; do
            actual=$("./target/release/$direction")
            if [[ $actual != "$direction" ]]; then
                printf 'expected %s from the %s Cargo build, got %s\n' "$direction" "$run" "$actual" >&2
                exit 1
            fi
        done
        if ((installed)); then
            runlog "rust-$run.stats" sccache --show-stats
        else
            verify '^sccache rustc$' "$RECORD"
        fi
    done
    if ((installed)); then
        verify '^Cache hits +0[[:space:]]*$' rust-first.stats
        verify '^Cache misses \(Rust\) +[1-9]' rust-first.stats
        verify '^Cache hits \(Rust\) +[1-9]' rust-second.stats
        echo 'Rust example cache miss and clean rebuild cache hit verified'
    else
        echo 'Rust example builds and wrapper calls verified'
    fi
)

mkdir -p "$stage/calculator"/{add,mul}
cp -R "$repo"/examples/rust-crates/{Cargo.toml,Cargo.lock,src} "$stage/calculator/"
for library in add mul; do
    cp -R "$repo/examples/rust-crates/$library"/{Cargo.toml,src} "$stage/calculator/$library/"
done
(
    cd "$stage/calculator"
    runlog calc.log "$gust" cargo build --release --locked --offline -j2
    actual=$(./target/release/calc)
    if [[ $actual != 42 ]]; then
        printf 'expected 42 from the Rust calculator, got %s\n' "$actual" >&2
        exit 1
    fi
    echo 'One Rust binary built from two library crates verified'
)

cat >Cargo.toml <<'TOML'
[package]
name = "gust_fixture"
version = "0.1.0"
edition = "2021"
TOML
printf 'pub fn answer() -> u32 { 42 }\n' > src/lib.rs
runlog cargo-incremental.log env CARGO_INCREMENTAL=1 "$gust" cargo build -vv --offline --lib
verify 'gust: +cargo +no automatic sccache' cargo-incremental.log
verify 'Running .* -C .?incremental=' cargo-incremental.log
if grep -Eq 'Running .*[/ ](gust-rustc|sccache).? .*rustc ' cargo-incremental.log; then
    echo 'incremental Cargo build unexpectedly called a compiler wrapper' >&2
    exit 1
fi
test -s target/debug/libgust_fixture.rlib
cargo clean --offline --quiet
: > "$EXPLICIT"
runlog cargo-custom.log env RUSTC_WRAPPER="$launcher" "$gust" cargo build --offline --lib
verify 'gust: +cargo +preserved explicit Cargo settings' cargo-custom.log
verify '^rustc$' "$EXPLICIT"
test -s target/debug/libgust_fixture.rlib

# Cargo hides stderr on success; invoke launcher directly to check native shim trace.
runlog rustc.log "$gust" rustc --crate-type=lib --crate-name gust_direct src/lib.rs -o direct.rlib
if ((require_shim)); then verify 'gust: +gust-rustc +sccache \[Zig shim\]' rustc.log; fi
test -s direct.rlib
echo 'Cargo incremental build, explicit wrapper and direct rustc passed'

bash "$repo/scripts/rustlink/check.sh" "$gust"

if ((installed)); then
    ccache --print-stats > cc.stats
    awk '/^direct_cache_hit|^preprocessed_cache_hit/ {n+=$2} END {exit !(n>=2)}' cc.stats || { cat cc.stats >&2; exit 1; }
    verify 'localhost' "$DISTCC_LOG"
    echo 'C and C++ cache hits and local distcc verified'
else
    verify '^ccache cc$' "$RECORD"
    verify '^distcc cc$' "$RECORD"
    echo 'Recording wrappers verified'
fi
if [[ -e "$stage/tools/zig-called" ]]; then
    echo 'Traditional compiler delegation launched an external Zig toolchain.' >&2
    exit 1
fi
echo 'No external Zig toolchain invoked'
