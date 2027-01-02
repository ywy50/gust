#!/usr/bin/env bash
set -euo pipefail

if [[ $# -lt 1 || $# -gt 3 || ! ${2:-0} =~ ^[0-9]+$ ]]; then
    echo 'Usage: scripts/headless.sh bash scripts/rustlink/check.sh bin/gust [edit-rounds [baseline-gust]]' >&2
    exit 2
fi
if [[ $(uname -sm) != "Linux x86_64" ]] || ! grep -qx 'host: x86_64-unknown-linux-gnu' <<<"$(rustc -vV)"; then
    echo 'SKIP Rust links require Linux x86-64 and native GNU rustc'
    exit 0
fi
gust=$(realpath "$1")
rounds=${2:-0}
baseline=
if [[ $# == 3 ]]; then baseline=$(realpath "$3"); fi
root=$(mktemp -d "${TMPDIR:-/tmp}/gust-rustlink.XXXXXXXX")
trap 'rm -rf "$root"' EXIT
cd "$root"
export RUSTUP_HOME="${RUSTUP_HOME:-$HOME/.rustup}" RUSTUP_AUTO_INSTALL=0
export HOME="$root/home" CARGO_HOME="$root/cargo" CARGO_BUILD_JOBS=2 CARGO_NET_OFFLINE=true
export GUST_WORKERS=off GUST_CACHE_DIR="$root/cache" CARGO_INCREMENTAL=1 LC_ALL=C
unset GUST_TRACE GUST_RUSTC GUST_CONFIG GUST_LINKER RUSTC RUSTC_WRAPPER RUSTC_WORKSPACE_WRAPPER
unset CARGO_BUILD_TARGET CARGO_TARGET_DIR CARGO_ENCODED_RUSTFLAGS CARGO_TARGET_X86_64_UNKNOWN_LINUX_GNU_LINKER
export RUSTFLAGS='-L native=native'
mkdir -p src native "$HOME"
cat > Cargo.toml <<'TOML'
[package]
name = "rustlink"
version = "0.1.0"
edition = "2021"
TOML
cat > src/main.rs <<'RS'
#[link(name = "fixture", kind = "static")]
extern "C" { fn gust_native(x: i32) -> i32; }
fn main() { println!("{}", unsafe { gust_native(include!("input.rs")) }); }
RS
cc -x c -c -fPIC -o native/fixture.o - <<'C'
static __thread int offset = 3;
__attribute__((constructor)) static void start(void) { offset += 7; }
int gust_native(int x) { return x + offset; }
C
ar rcs native/libfixture.a native/fixture.o
app=target/debug/rustlink
build=(cargo build --quiet --offline)
route=plain
fail(){ echo "$route: $*" >&2; cat log >&2; exit 1; }
event(){ grep -Fq "\"name\":\"$1\",\"reason\":\"$2\"" log; }
rust_driver(){ sed -nE 's/^.*"(cc|gcc|x86_64-linux-gnu-gcc)" "-m64" .*/\1/p' "$1"; }
native_gcc(){
    local info
    info=$("$1" -v 2>&1) || return 1
    [[ $info == *"gcc version "* && $info != *"clang version "* ]] &&
        grep -Eq '^Target: x86_64-.*linux-gnu$' <<<"$info" &&
        grep -Eq 'Machine:.*X86[-_]64' <<<"$(readelf -h "$(command -v "$1")" 2>/dev/null)"
}
expect_original_bundle(){
    event default 'bundled Rust LLD requires a native GCC driver' || fail 'missing original bundled driver decision'
    if event lld selected || event lld 'Rust sysroot'; then fail 'changed an unsupported bundled driver'; fi
}
expect_selected_bundle(){
    awk '/"name":"lld","reason":"Rust sysroot"/ { found=1 }
         /"name":"lld","reason":"selected"/ { if (!found) exit 1; selected=1 }
         END { if (!selected) exit 1 }' log || fail 'missing ordered Rust sysroot and selected events'
    if event default 'retry after lld failure'; then fail 'unexpected bundled retry'; fi
}
normalize(){ sed -E '/^\{.*"event":"linker"/d;s@/rustc[A-Za-z0-9]{6}/@/rustc-TMP/@g' "$1"; }
inspect(){
    readelf -Wld "$1" | grep -E 'Requesting program interpreter|NEEDED|R[U]?N?PATH|SONAME|FLAGS(_1)? ' | sed -E 's/^ +//'
    readelf -Wl "$1" | awk '/GNU_STACK/{print $1,$7} /GNU_RELRO/{print $1}'
    readelf --version-info "$1" | awk '/File: / {lib=$5} /Name: / {print lib,$3,$5}' | sort
    nm --defined-only "$1" | awk '$3=="gust_native" || $3=="main" {print $2, $3}' | sort
}
build_one(){
    local input=$1
    echo "$input" > src/input.rs
    local -a command=("${build[@]}")
    if [[ $route != plain ]]; then
        command=(env "GUST_LINKER=$route" "$gust" --local --trace=json "${build[@]}")
    fi
    if ((rounds)); then
        command=(/usr/bin/time -a -o times -f "$route %e %U %S %M %I %O" "${command[@]}")
    fi
    "${command[@]}" 2>log || fail "Cargo failed"
    [[ $("$app") == $((input + 10)) ]] || fail "Rust/C behavior changed"
    case "$route" in
        plain|default) [[ ! -s log ]] || fail "unexpected diagnostics" ;;
        wild) event default "Wild cannot preserve external library bindings" || fail "unguarded external bindings" ;;
        *)
            if [[ $route == lld && $original_bundle == 1 ]]; then
                expect_original_bundle
            elif ! event "$route" selected; then
                fail "missing selection"
            elif event default "retry after $route failure"; then
                grep -Eq '(unused library version requirement|strong library version for weak references)' log ||
                    fail "unexpected fallback"
            else
                grep -iq "$route" <<<"$(readelf -p .comment "$app")" || fail "linker marker missing"
            fi
            ;;
    esac
    if [[ $route == plain ]]; then
        inspect "$app" > expected
        grep -q 'T gust_native' expected || fail "missing C symbol"
    else
        inspect "$app" | diff -u expected - || fail "ELF contract changed"
    fi
}

printf 'fn main(){println!("bundled");}\n' >bundle.rs
rustc --print link-args bundle.rs -o reference >driver.log
driver=$(rust_driver driver.log)
rustbin=$(dirname "$(rustc --print target-libdir)")/bin
original_bundle=0
if grep -Fq -- "-B$rustbin/gcc-ld" driver.log && ! native_gcc "$driver"; then
    original_bundle=1
fi
routes=(plain default wild)
for linker in lld mold; do
    if command -v "ld.$linker" >/dev/null && printf 'int main(void){return 0;}' |
        "$driver" -x c - "-fuse-ld=$linker" -o probe >/dev/null 2>&1; then
        routes+=("$linker")
    fi
done

check_original_bundle() (
    export PATH="$root/tools:$PATH" RUSTC="$1"
    rustc bundle.rs -o original
    GUST_LINKER=lld "$gust" --local --trace=json rustc bundle.rs -o direct 2>log || fail 'original bundled driver failed'
    expect_original_bundle
    cmp original direct || fail 'changed original bundled executable'
    [[ $(./direct) == bundled ]] || fail 'original bundled program result'
    cargo clean --offline --quiet
    "${build[@]}" 2>log || fail 'plain Cargo with original driver'
    cp "$app" original
    cargo clean --offline --quiet
    GUST_LINKER=auto "$gust" --local --trace=json "${build[@]}" 2>log || fail 'Cargo with original driver'
    expect_original_bundle
    cmp original "$app" || fail 'changed original Cargo executable'
    [[ $("$app") == $((10 + $(cat src/input.rs))) ]] || fail 'original Cargo result'
    echo 'Rust bundled LLD retained the original non-GCC driver for rustc and Cargo'
)

# Exercise rustc's own -B selection even on distributions that ship the
# self-contained entries but choose the system linker by default.
check_bundle() (
    route=bundled
    local compiler bundle_driver status=0 plain_status=0
    compiler=$(command -v rustc)
    if [[ ! -x $rustbin/gcc-ld/ld.lld || ! -x $rustbin/rust-lld ]]; then
        echo 'SKIP Rust toolchain has no bundled LLD'
        return
    fi
    mkdir -p "$root/tools"
    if ! grep -Fq -- "-B$rustbin/gcc-ld" driver.log; then
        export FIXTURE_RUSTC="$compiler"
        cat >"$root/tools/rustc" <<'SH'
#!/bin/sh
export RUSTC_BOOTSTRAP=1
exec "$FIXTURE_RUSTC" -Z unstable-options -C link-self-contained=+linker "$@"
SH
        chmod +x "$root/tools/rustc"
        compiler="$root/tools/rustc"
        if ! "$compiler" --print link-args bundle.rs -o reference >driver.log 2>log ||
            ! grep -Fq -- "-B$rustbin/gcc-ld" driver.log; then
            echo 'SKIP rustc cannot select self-contained LLD on this host'
            return
        fi
    fi
    grep -Fq -- '-fuse-ld=lld' driver.log || fail 'missing rustc LLD selection'
    bundle_driver=$(rust_driver driver.log)
    if [[ -z $bundle_driver ]]; then
        echo 'SKIP Rust bundle uses an unsupported driver name'
        return
    fi
    if ! native_gcc "$bundle_driver"; then
        check_original_bundle "$compiler"
        return
    fi
    # Exercise Clang behind the actual alias rustc chose, including prefixed GCC.
    if command -v clang >/dev/null; then
        mkdir "$root/clang"
        ln -s "$(command -v clang)" "$root/clang/$bundle_driver"
        if PATH="$root/clang:$PATH" "$compiler" bundle.rs -o clang-probe 2>log; then
            PATH="$root/clang:$PATH" check_original_bundle "$compiler"
        else
            echo 'SKIP installed Clang cannot link the plain Rust bundle'
        fi
    fi
    if ((rounds)) && [[ -n $baseline ]]; then
        (
            : >bundle-times
            local -a tools=("$baseline" "$gust")
            local -a labels=(baseline candidate)
            for ((i=0; i<=rounds; i++)); do
                for ((j=0; j<2; j++)); do
                    local k=$(((i+j)%2)) metrics=bundle-times
                    if ((i==0)); then metrics=/dev/null; fi
                    PATH="$root/tools:$PATH" GUST_LINKER=lld /usr/bin/time -a -o "$metrics" \
                        -f "${labels[k]} %e %U %S %M %I %O" \
                        "${tools[k]}" --local --trace=json rustc bundle.rs -o direct 2>log || fail 'timed link failed'
                    event lld selected || fail 'timed link skipped LLD'
                    if event default 'retry after lld failure'; then fail 'timed link retried'; fi
                    cmp reference direct || fail 'timed link output changed'
                done
            done
            echo 'BUNDLE WALL_S USER_S SYS_S MAXRSS_KIB INPUT_BLOCKS OUTPUT_BLOCKS'
            cat bundle-times
        )
    fi
    cat >"$root/tools/ld.lld" <<'SH'
#!/bin/sh
echo used >"${0%/*}/wrong-linker"
exit 83
SH
    chmod +x "$root/tools/ld.lld"
    export PATH="$root/tools:$PATH" RUSTC="$compiler"
    GUST_LINKER=lld "$gust" --local --trace=json rustc bundle.rs -o direct 2>log || fail 'direct bundled link'
    expect_selected_bundle
    cmp reference direct || fail 'changed self-contained Rust executable'
    [[ $(./direct) == bundled ]] || fail 'direct program result'
    cat >"$root/explicit-cc" <<'SH'
#!/bin/sh
echo called > explicit-driver
exec cc "$@"
SH
    chmod +x "$root/explicit-cc"
    GUST_LINKER=lld "$gust" --local --trace=json rustc bundle.rs -Clinker="$root/explicit-cc" -o explicit 2>log || fail 'explicit bundle driver'
    event default 'explicit Rust linker settings' && [[ -s explicit-driver && $(./explicit) == bundled ]] || fail 'lost explicit bundle driver'
    cargo clean --offline --quiet
    "${build[@]}" 2>log || fail 'plain bundled Cargo'
    cp "$app" reference
    cargo clean --offline --quiet
    GUST_LINKER=auto "$gust" --local --trace=json "${build[@]}" 2>log || fail 'automatic bundled Cargo'
    expect_selected_bundle
    cmp reference "$app" || fail 'changed bundled Cargo executable'
    [[ $("$app") == $((10 + $(cat src/input.rs))) ]] || fail 'Cargo program result'
    printf 'extern "C" { fn gust_missing(); } fn main() { unsafe { gust_missing(); } }\n' > broken.rs
    rustc broken.rs 2>plain-error || plain_status=$?
    GUST_LINKER=lld "$gust" --local --trace=json rustc broken.rs 2>log || status=$?
    if [[ $plain_status != 1 || $status != "$plain_status" ]] || ! grep -q gust_missing log || ! event default 'retry after lld failure'; then
        fail 'lost bundled linker failure'
    fi
    diff -u <(normalize plain-error) <(normalize log) || fail 'bundled linker diagnostic changed'
    [[ ! -e $root/tools/wrong-linker ]] || fail 'used PATH linker instead of the Rust bundle'
    echo 'Rust bundled LLD direct, Cargo and failed-link retry passed'
)
for route in "${routes[@]}"; do
    cargo clean --offline --quiet
    build_one 32
    printf 'Rust/C %s passed\n' "$route"
    cat log
done
GUST_LINKER=auto "$gust" --local --trace=json "${build[@]}" 2>log || fail 'no-op'
[[ ! -s log ]] || fail 'changing preference rebuilt a fresh target'

if ((rounds)); then
    : >"times"
    for ((i=0; i<rounds; i++)); do
        for ((j=0; j<${#routes[@]}; j++)); do
            route=${routes[(i+j) % ${#routes[@]}]}
            build_one "$((33+i*${#routes[@]}+j))"
        done
    done
    echo 'ROUTE WALL_S USER_S SYS_S MAXRSS_KIB INPUT_BLOCKS OUTPUT_BLOCKS'
    cat times
fi

check_bundle
route=coordinator
cat > no-sortie <<'SH'
#!/bin/sh
echo contacted > "${0%/*}/contacted"
exit 77
SH
chmod +x no-sortie
cargo clean --offline --quiet
GUST_WORKERS=gust-rust-fixture GUST_PROVIDER=sortie GUST_SORTIE="$root/no-sortie" GUST_VIA='' \
    GUST_ROUTE=remote GUST_KEEPALIVE=off GUST_LINKER=auto RUSTFLAGS="-L native=$root/native" \
    "$gust" --trace=json "${build[@]}" 2>log || fail 'coordinated link failed'
grep -q '"reason":"opt-in Rust link on client"' log || fail 'local coordinator bypassed'
[[ ! -e contacted && $("$app") == $((10 + $(cat src/input.rs))) ]] || fail 'unexpected worker call or result'

route=custom
cat > custom <<'SH'
#!/bin/sh
echo called >custom.log
exec cc "$@"
SH
chmod +x custom
cargo clean --offline --quiet
CARGO_TARGET_X86_64_UNKNOWN_LINUX_GNU_LINKER="$root/custom" GUST_LINKER=auto "$gust" --local --trace=json "${build[@]}" 2>log || fail "custom linker failed"
event default "explicit Rust linker settings" && [[ -s custom.log ]] || fail "lost custom linker"
GUST_LINKER=auto "$gust" --local --trace=json rustc -L native=native src/main.rs -Clinker=cc -o direct 2>log || fail "direct rustc"
event default "explicit Rust linker settings" && [[ $(./direct) == $((10 + $(cat src/input.rs))) ]] || fail "direct linker override"
GUST_LINKER=auto "$gust" --local --trace=json rustc -L native=native src/main.rs -Clink-args=-Wl,-Map=direct.map -o direct 2>log || fail "direct link arguments"
event default "explicit Rust linker settings" || fail "missing link argument trace"
grep -q gust_native direct.map || fail "lost direct link arguments"
cat > build.rs <<'RS'
fn main() {
    assert!(!std::env::var("PATH").unwrap().contains("/gust-rust-link-"));
    println!("cargo:rustc-link-arg=-Wl,-Map=from-build.map");
}
RS
cargo clean --offline --quiet
GUST_LINKER=auto "$gust" --local --trace=json "${build[@]}" 2>log || fail "build script"
event default "explicit Rust linker settings" || fail "missing build-script link trace"
grep -q gust_native from-build.map || fail "lost build-script argument"
[[ $("$app") == $((10 + $(cat src/input.rs))) ]] || fail "build-script output"
cross=(--target=aarch64-unknown-linux-gnu --emit=metadata src/main.rs)
plain_code=0
rustc "${cross[@]}" 2>plain-cross || plain_code=$?
cross_code=0
GUST_LINKER=auto "$gust" --local --trace=json rustc "${cross[@]}" 2>log || cross_code=$?
[[ $plain_code == "$cross_code" ]] || fail "cross status changed"
event default "cross target" || fail "cross target intercepted"
grep -v '"event":"linker"' log >gust-cross || true
diff -u plain-cross gust-cross || fail "cross diagnostics changed"
if [[ " ${routes[*]} " == *" lld "* ]]; then
    printf 'extern "C" { fn gust_missing(); } fn main() { unsafe { gust_missing(); } }\n' > broken.rs
    plain_code=0
    rustc broken.rs 2>plain-error || plain_code=$?
    code=0
    GUST_LINKER=lld "$gust" --local --trace=json rustc broken.rs 2>log || code=$?
    if [[ $plain_code != 1 || $code != "$plain_code" ]] || ! grep -q 'gust_missing' log; then
        fail "lost original linker error or exit status"
    fi
    if ((original_bundle)); then
        expect_original_bundle
    else
        event default 'retry after lld failure' || fail 'missing Rust link retry'
    fi
    diff -u <(normalize plain-error) <(normalize log) || fail 'original diagnostic changed'
fi
echo 'Rust freshness, build scripts, linker overrides, cross targets and diagnostics passed'
