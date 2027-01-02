#!/usr/bin/env bash
set -euo pipefail

# Contain the outermost command in one systemd scope. A test that starts
# copies of itself then hits these limits instead of exhausting the machine,
# and nothing it started survives. Nested calls share the first scope.
if [[ -z ${GUST_HEADLESS_SCOPE:-} && -d /run/systemd/system ]]; then
    bus=${XDG_RUNTIME_DIR:-/run/user/$(id -u)}
    scope=gust-headless-$$-$RANDOM.scope
    manager() { env -u DBUS_SESSION_BUS_ADDRESS XDG_RUNTIME_DIR="$bus" "$@"; }
    if manager systemctl --user show-environment >/dev/null 2>&1; then
        trap 'manager systemctl --user kill --signal=KILL "$scope" >/dev/null 2>&1 || true' EXIT
        status=0
        manager systemd-run --user --scope --quiet --collect --unit="$scope" \
            -p MemoryMax="${GUST_HEADLESS_MEMORY:-25%}" -p MemorySwapMax=1G -p OOMPolicy=kill \
            -p TasksMax="${GUST_HEADLESS_TASKS:-4000}" \
            env GUST_HEADLESS_SCOPE="$scope" "$0" "$@" || status=$?
        exit "$status"
    fi
fi

unset DISPLAY WAYLAND_DISPLAY WAYLAND_SOCKET XAUTHORITY MIR_SOCKET
unset DBUS_SESSION_BUS_ADDRESS SESSION_MANAGER PULSE_SERVER
runtime=$(mktemp -d "${TMPDIR:-/tmp}/gust-headless.XXXXXXXX")
trap 'rm -rf "$runtime"' EXIT
export XDG_RUNTIME_DIR="$runtime"
export WINEPREFIX="$runtime/wine"
export SDL_AUDIODRIVER=dummy
# The runtime directory disappears with this command, so keep no sessions.
export GUST_KEEPALIVE=${GUST_KEEPALIVE-off}
export QT_QPA_PLATFORM=offscreen

if [[ ${1:-} == --gamescope ]]; then
    shift
    unset SDL_VIDEODRIVER QT_QPA_PLATFORM
    gamescope --backend headless -- "$@"
else
    export SDL_VIDEODRIVER=dummy
    "$@"
fi
