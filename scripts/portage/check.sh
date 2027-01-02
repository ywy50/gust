#!/usr/bin/env bash
set -euo pipefail
if [[ $# != 1 || ! -x $1 || $(uname -sm) != 'Linux x86_64' || $EUID == 0 ]]; then
    echo 'Usage on unprivileged Linux x86-64: scripts/headless.sh bash scripts/portage/check.sh bin/gust' >&2
    exit 2
fi
for tool in bwrap bsdtar sha512sum sha256sum /usr/bin/time; do
    command -v "$tool" >/dev/null || { echo "missing tool: $tool" >&2; exit 2; }
done
work=$(mktemp -d "${TMPDIR:-/tmp}/gust-portage.XXXXXXXX")
trap 'rm -rf -- "$work"' EXIT
stage=${PORTAGE_STAGE3:-"$work/stage3.tar.xz"}
cache=${PORTAGE_CCACHE:-"$work/ccache.tar.xz"}
if [[ -z ${PORTAGE_STAGE3:-} ]]; then
    curl -qfsSL --proto '=https' --max-time 300 -o "$stage" \
      https://distfiles.gentoo.org/releases/amd64/autobuilds/20261231T001550Z/stage3-amd64-openrc-20261231T001550Z.tar.xz
fi
if [[ -z ${PORTAGE_CCACHE:-} ]]; then
    curl -qfsSL --proto '=https' --max-time 120 -o "$cache" \
      https://github.com/ccache/ccache/releases/download/v4.14.4/ccache-4.14.4-linux-x86_64-glibc.tar.xz
fi
expected=e3a7d11049f85fbe7cf3b5adc0565535b708df30995d2312e437abb2b884d05510c128a893771e0351ef5bd2ef3cc3ff536969892543167eaf0b99ce102f25fe
[[ $(sha512sum <"$stage") == "$expected "* ]] || { echo "wrong stage3 checksum" >&2; exit 1; }
expected=dbc51b98cf6813a9c46b410d1859a010043a20e161f762e483079f87af6f34ba
[[ $(sha256sum <"$cache") == "$expected "* ]] || { echo "wrong ccache checksum" >&2; exit 1; }

root="$work/root"
mkdir "$root"
bsdtar --no-same-owner --no-same-permissions --exclude './dev/*' -xf "$stage" -C "$root"
repo="$root/var/db/repos/gentoo"
profile="$repo/profiles/default/linux/amd64/23.0"
mkdir -p "$profile" "$repo"/{metadata,app-misc/gust-check} "$root"/{usr/lib/ccache/bin,var/cache/ccache,var/lib/portage/home}
echo gentoo >"$repo/profiles/repo_name"
echo app-misc >"$repo/profiles/categories"
echo amd64 >"$repo/profiles/arch.list"
echo 'amd64 default/linux/amd64/23.0 stable' >"$repo/profiles/profiles.desc"
printf '%s\n' 'masters =' 'cache-formats = md5-dict' >"$repo/metadata/layout.conf"
printf '%s\n' ARCH=amd64 CHOST=x86_64-pc-linux-gnu ACCEPT_KEYWORDS=amd64 >"$profile/make.defaults"
echo 8 >"$profile/eapi"
printf '%s\n' 'FEATURES="unprivileged"' 'MAKEOPTS="-j2"' >>"$root/etc/portage/make.conf"
cp "$(dirname "$0")/gust-check-1.ebuild" "$repo/app-misc/gust-check/"
bsdtar -xOf "$cache" ccache-4.14.4-linux-x86_64-glibc/ccache >"$root/usr/bin/ccache"
chmod 755 "$root/usr/bin/ccache"
for driver in gcc g++ cc c++; do
    ln -s /usr/bin/ccache "$root/usr/lib/ccache/bin/$driver"
done

isolate=(bwrap --die-with-parent --unshare-all --uid 250 --gid 250 --hostname gust-fixture
    --bind "$root" / --ro-bind "$(realpath "$1")" /usr/local/bin/gust --proc /proc --dev /dev
    --ro-bind /usr/bin/time /usr/local/bin/time
    --clearenv --setenv PATH /usr/local/bin:/usr/bin:/bin --setenv HOME /var/lib/portage/home
    --setenv LC_ALL C.UTF-8 --setenv CCACHE_DIR /var/cache/ccache --setenv SOURCE_DATE_EPOCH 1600000000
    --setenv CFLAGS '-O2 -pipe -DGUST_FLAG=3' --setenv CXXFLAGS '-O2 -pipe -DGUST_CXX_FLAG=4')
"${isolate[@]}" -- /bin/bash -ec '
    [[ $(id -un) == portage && $(id -u) != 0 ]]
    emerge --version
    ccache --version | head -1
    ebuild /var/db/repos/gentoo/app-misc/gust-check/gust-check-1.ebuild manifest
'
count=0
build() {
    local phase=$1 use=$2 hits=$3 misses=$4
    local log="$work/$phase.log" route=plain prefix=/usr/bin code=0
    local -a command=(emerge) settings=()
    if [[ $phase != plain* ]]; then
        command=(gust --trace=json emerge)
        settings=(--setenv GUST_PORTAGE ccache)
        prefix=/usr/lib/ccache/bin
        route=ccache
    fi
    "${isolate[@]}" --setenv USE "$use" "${settings[@]}" -- \
      /usr/local/bin/time -f '%e %U %S %M' -o "/tmp/$phase.time" \
      "${command[@]}" --buildpkgonly --usepkg=n --getbinpkg=n --nodeps --oneshot --jobs=1 app-misc/gust-check \
      >"$log" 2>&1 || code=$?
    if ! grep -Fq "sandbox active gcc=$prefix/gcc g++=$prefix/g++" "$log" ||
       { [[ $route == ccache ]] && ! grep -Fq '"reason":"requested Portage ccache feature"' "$log"; }; then
        tail -45 "$log" >&2
        exit 1
    fi
    if [[ $use == broken ]]; then
        if [[ $code == 0 ]] || ! grep -Fq fixture_failure "$log"; then
            tail -30 "$log" >&2
            exit 1
        fi
        echo "$code" >"$work/$phase.status"
        return
    fi
    if [[ $code != 0 ]]; then tail -45 "$log" >&2; exit "$code"; fi
    "${isolate[@]}" -- ccache --print-stats >"$work/stats"
    awk -v hits="$hits" -v misses="$misses" '
        $1 == "direct_cache_hit" || $1 == "preprocessed_cache_hit" { h+=$2 }
        $1 == "cache_miss" { m=$2; seen=1 }
        END { exit !(seen && h==hits && m==misses) }
    ' "$work/stats" || { echo "wrong cache counts: $phase" >&2; cat "$work/stats" >&2; exit 1; }
    count=$((count+1))
    local id="gust-check-1-$count"
    local pkg="$root/var/cache/binpkgs/app-misc/gust-check/$id.gpkg.tar"
    mkdir "$work/$phase"
    for member in image metadata; do
        bsdtar -xOf "$pkg" "$id/$member.tar.zst" | bsdtar -xf - -C "$work/$phase"
    done
    for file in usr/bin/gust-check usr/share/gust-check/{unit,main}.o; do
        test -s "$work/$phase/image/$file"
    done
    (cd "$work/$phase"; find image -printf '%y %m %p %l\n' | LC_ALL=C sort >inventory)
    printf '%-13s %s  %s %s\n' "$phase" "$(cat "$root/tmp/$phase.time")" "$hits" "$misses"
}
compare() {
    diff -ru --no-dereference "$work/$1/image" "$work/$2/image"
    cmp "$work/$1/inventory" "$work/$2/inventory"
    for field in USE CFLAGS CXXFLAGS CHOST CATEGORY PF SLOT EAPI IUSE; do
        cmp "$work/$1/metadata/$field" "$work/$2/metadata/$field"
    done
}
printf '%-13s %s\n' PHASE 'WALL USER SYS PEAK_KiB HITS MISSES'
build plain extra 0 0
build cold extra 0 2
compare plain cold
build warm extra 2 2
compare plain warm
build plain-edit -extra 2 2
build edit -extra 3 3
compare plain-edit edit
if cmp -s "$work/plain/image/usr/share/gust-check/unit.o" "$work/edit/image/usr/share/gust-check/unit.o"; then
    echo "USE edit left the C object unchanged" >&2
    exit 1
fi
build plain-error broken 0 0
build error broken 0 0
cmp "$work/plain-error.status" "$work/error.status"
[[ ! -e "$root/usr/bin/gust-check" ]]
echo 'Verified sandbox, source builds, package images, cache statistics, USE edit and compiler failure'
