#!/usr/bin/env bash
# Put pinned build tools into DIRECTORY/bin without touching the system.
# Downloads stay in DIRECTORY, so a second call only verifies what is there.
set -euo pipefail

if [[ $# -lt 2 ]]; then
    echo 'Usage: tools.sh DIRECTORY {gradle|maven|sbt|c3|hare|swift}...' >&2
    exit 2
fi
mkdir -p "$1/bin"
dir=$(realpath "$1")
shift

# unpack NAME SHA256 URL [TAR-OPTION...] verifies an archive and extracts it once.
unpack() {
    local name=$1 sum=$2 url=$3 file="$dir/${3##*/}"
    shift 3
    if [[ ! -f $file ]]; then
        curl -qfsSL --retry 3 --max-time 900 --proto '=https' -o "$file.part" "$url"
        mv "$file.part" "$file"
    fi
    echo "$sum  $file" | sha256sum -c --quiet
    if [[ -d $dir/$name ]]; then return; fi
    rm -rf "$dir/$name.part"
    mkdir "$dir/$name.part"
    case $file in
        *.zip) unzip -q "$file" -d "$dir/$name.part" ;;
        *) tar -C "$dir/$name.part" -xf "$file" "$@" ;;
    esac
    mv "$dir/$name.part" "$dir/$name"
}

for tool; do
    case $tool in
        gradle)
            unpack gradle b2e9488498a2495d12f499d55c9a16fc48b1961ef051d384e13276e333de9f9b \
                https://services.gradle.org/distributions/gradle-9.9.4-bin.zip
            ln -sf "$dir/gradle/gradle-9.9.4/bin/gradle" "$dir/bin/gradle" ;;
        maven)
            unpack maven 80ffca22aed9e8b9713a232f3394fd81d7f20322df75efdb2b047dbd3e3a23bb \
                https://archive.apache.org/dist/maven/maven-3/3.9.16/binaries/apache-maven-3.9.16-bin.tar.gz
            ln -sf "$dir/maven/apache-maven-3.9.16/bin/mvn" "$dir/bin/mvn" ;;
        sbt)
            unpack sbt 074d603e6ffded274e59d90e717de785c6912538b477e84f2443124eecb65025 \
                https://github.com/sbt/sbt/releases/download/v1.13.2/sbt-1.13.2.tgz
            ln -sf "$dir/sbt/sbt/bin/sbt" "$dir/bin/sbt" ;;
        c3)
            unpack c3 97b06a58b980da272911ced271660174b61a712644fdf725f83e5d1d74c22a5b \
                https://github.com/c3lang/c3c/releases/download/v0.8.7/c3-linux.tar.gz
            ln -sf "$dir/c3/c3/c3c" "$dir/bin/c3c" ;;
        hare)
            archive=https://archive.archlinux.org/packages
            unpack hare e2d5266d7188ceb9a0c30cda97e3b3bf92b7e7b2ac2ba1f417a43207ad34430c \
                "$archive/h/hare/hare-0.26.3-1-x86_64.pkg.tar.zst"
            unpack harec 3f8f3a704197986d268ed05782473817066cb816572236eb2ba3548cf1c07ecc \
                "$archive/h/harec/harec-0.26.3-1-x86_64.pkg.tar.zst"
            unpack qbe ef3ea9b069d66a0b3aad104862fe183d72106ee8b8d40dd895d6fd6f4a0f8af8 \
                "$archive/q/qbe/qbe-1.3-1-x86_64.pkg.tar.zst"
            for name in hare harec qbe; do ln -sf "$dir/$name/usr/bin/$name" "$dir/bin/$name"; done ;;
        swift)
            unpack swift d43c5cd756284117b617ffc7a2bfa262073c2777eb13c26ef5f2fc68b6e28ef6 \
                https://download.swift.org/swift-6.4.4-release/ubuntu2404/swift-6.4.4-RELEASE/swift-6.4.4-RELEASE-ubuntu24.04.tar.gz
            for name in swift swiftc; do
                ln -sf "$dir/swift/swift-6.4.4-RELEASE-ubuntu24.04/usr/bin/$name" "$dir/bin/$name"
            done ;;
        *) echo "unknown tool $tool" >&2; exit 2 ;;
    esac
done
