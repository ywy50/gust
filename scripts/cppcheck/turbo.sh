#!/usr/bin/env bash
set -euo pipefail
if [[ $(uname -sm) != "Linux x86_64" ]]; then
    echo "turbocheck requires Linux x86-64" >&2
    exit 1
fi
if [[ -n ${TURBO:-} ]]; then
    turbo=$(realpath "$(command -v "$TURBO")")
else
    stage=$(mktemp -d "${TMPDIR:-/tmp}/gust-turbo.XXXXXXXX")
    trap 'rm -rf "$stage"' EXIT
    (
        cd "$stage"
        env -i PATH=/usr/bin:/bin HOME="$stage" curl -qfsSL --max-time 90 --proto '=https' \
            https://registry.npmjs.org/@turbo/linux-64/-/linux-64-2.11.19.tgz -o turbo.tar.gz
        echo '7be66bacffd11a3951c59c848144665736c87df8e934b6735538bb1bd0e721db  turbo.tar.gz' | sha256sum -c -
        tar -xzf turbo.tar.gz --strip-components=1 turbo-linux-x64/bin/turbo
    )
    turbo=$stage/bin/turbo
fi
GUST_TEST_TURBO="$turbo" GUST_TEST_TURBO_GUST="$PWD/bin/gust" \
    go test ./scripts/cppcheck -run '^TestTurboAddon$' -timeout 3m -v -count=1
