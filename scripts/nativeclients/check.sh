#!/usr/bin/env bash
set -euo pipefail

if [[ $(uname -sm) != 'Linux x86_64' || $# -gt 1 || (${1:-} != '' && $1 != --pinned) ]]; then
    echo 'usage on Linux x86-64: scripts/headless.sh bash scripts/nativeclients/check.sh [--pinned]' >&2
    exit 2
fi
root=$(mktemp -d "${TMPDIR:-/tmp}/gust-nativeclients.XXXXXXXX")
trap 'rm -rf "$root"' EXIT
mkdir -p "$root/work/home"
if [[ ${1:-} == --pinned ]]; then
    bazel=$root/bazel
    buck=$root/buck2
    fetch() {
        curl -qfsSL --retry 2 --max-time 120 --proto '=https' -o "$1" "$2"
        echo "$3  $1" | sha256sum -c --quiet -
    }
    fetch "$bazel" https://releases.bazel.build/7.6.1/release/bazel-7.6.1-linux-x86_64 \
        ac6249d1192aea9feaf49dfee2ab50c38cee2454b00cf29bbec985a11795c025
    fetch "$buck.zst" https://github.com/facebook/buck2/releases/download/2027-01-01/buck2-x86_64-unknown-linux-gnu.zst \
        88a4c3a3ac1e3960a75fdccb252a126f558f6a50db5ceb720d2c3e4445497e39
    unzstd -q -o "$buck" "$buck.zst"
    chmod 700 "$bazel" "$buck"
else
    bazel=$(command -v bazel) || { echo 'Install Bazel or use --pinned' >&2; exit 2; }
    buck=$(command -v buck2) || { echo 'Install Buck2 or use --pinned' >&2; exit 2; }
fi

# Keep both clients, their native cache directories and the Buck2 daemon
# inside a private namespace without network access or a user configuration.
timeout 5m bwrap --unshare-all --die-with-parent --ro-bind /usr /usr \
    --symlink usr/bin /bin --symlink usr/lib /lib --symlink usr/lib64 /lib64 \
    --ro-bind /etc /etc --proc /proc --dev /dev --tmpfs /tmp \
    --bind "$root/work" /work --chdir /work \
    --ro-bind "$bazel" /tools/bazel --ro-bind "$buck" /tools/buck2 \
    --ro-bind "$PWD/bin/gust" /tools/gust --ro-bind "$PWD/scripts/nativeclients/fixture.sh" /fixture.sh \
    --clearenv --setenv PATH /tools:/usr/bin:/bin --setenv HOME /work/home --setenv USER builder \
    --setenv LC_ALL C --setenv RAYON_NUM_THREADS 2 --setenv TOKIO_WORKER_THREADS 2 \
    -- /bin/bash /fixture.sh
