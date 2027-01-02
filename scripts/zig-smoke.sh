#!/usr/bin/env bash
set -euo pipefail
repo=$(cd "$(dirname "$0")/.." && pwd)
if [[ "${GUST_SMOKE_HEADLESS:-}" != 1 ]]; then
    exec "$repo/scripts/headless.sh" env GUST_SMOKE_HEADLESS=1 bash "$0" "$@"
fi
gust=${1:-"$repo/bin/gust"}
gust=$(cd "$(dirname "$gust")" && pwd)/$(basename "$gust")
stage=$(mktemp -d "${TMPDIR:-/tmp}/gust-zig-smoke.XXXXXXXX")
trap 'rm -rf "$stage"' EXIT
export GUST_CACHE_DIR="$stage/gust"
export GUST_TRACE=1
unset GUST_WORKERS GUST_VIA
mkdir "$stage/objects"
cp "$repo"/examples/zig-objects/*.zig "$stage/objects/"
(
    cd "$stage/objects"
    optimize=small
    if [[ "$("$gust" zig version)" == 0.16.* ]]; then
        optimize=ReleaseSmall
    fi
    "$gust" --local zig build -j2 -Doptimize="$optimize"
    test "$(zig-out/bin/calc 2>&1)" = 42
)
mkdir -p "$stage/project with spaces"
cp -R "$repo"/examples/zig/{build.zig,src} "$stage/project with spaces/"
cd "$stage/project with spaces"
verify() {
    if ! grep -Eq "$1" "$2"; then
        cat "$2" >&2
        printf 'Expected %s in %s\n' "$1" "$2" >&2
        exit 1
    fi
}
"$gust" --local zig build 2>cold.log || { cat cold.log >&2; exit 1; }
verify '4 local' cold.log
test "$(zig-out/bin/north 2>&1)" = north
rm -rf .zig-cache zig-out
"$gust" --local zig build 2>warm.log || { cat warm.log >&2; exit 1; }
verify '4 hits' warm.log
test "$(zig-out/bin/east 2>&1)" = east
printf 'sunrise\n' > src/east.txt
"$gust" --local zig build 2>edit.log || { cat edit.log >&2; exit 1; }
verify '3 hits +1 local' edit.log
test "$(zig-out/bin/east 2>&1)" = sunrise
"$gust" --local zig build test --summary all 2>tests.log || { cat tests.log >&2; exit 1; }
verify '4/4 tests passed' tests.log
"$gust" --local zig build-obj src/north.zig -target aarch64-linux-musl -femit-bin=north.o
file north.o | grep -Ei 'aarch64|arm64'
"$gust" --local zig run src/east.zig 2>run.log
verify '^sunrise$' run.log
printf 'this is invalid\n' >> src/east.zig
if "$gust" --local zig build 2>bad.log; then
    echo 'compiler error incorrectly reported as success' >&2
    exit 1
fi
verify 'east.zig.*error:' bad.log

# Zig 0.17 compiles build.zig with the ordinary compiler, so on Linux the
# result is cached too. Every input of the script has to invalidate it.
script() {
    want=$1 answer=$2
    rm -rf .zig-cache zig-out
    "$gust" --local zig build 2>script.log || { cat script.log >&2; exit 1; }
    verify "gust: script .*cached=$want" script.log
    verify '0 pass-through' script.log
    test "$(zig-out/bin/app 2>&1)" = "$answer"
}
if [[ "$(uname -s)" == Linux && "$("$gust" zig version)" == 0.17.* ]]; then
    mkdir -p "$stage/script/dep" "$stage/script/build"
    cd "$stage/script"
    cat > build.zig <<'ZIG'
const std = @import("std");
const helper = @import("build/helper.zig");
pub fn build(b: *std.Build) void {
    const options = b.addOptions();
    options.addOption(u32, "value", helper.value + @import("dep").value);
    const exe = b.addExecutable(.{ .name = "app", .root_module = b.createModule(.{
        .root_source_file = b.path("main.zig"),
        .target = b.graph.host,
    }) });
    exe.root_module.addOptions("options", options);
    exe.root_module.addImport("dep", b.dependency("dep", .{}).module("dep"));
    b.installArtifact(exe);
}
ZIG
    cat > build.zig.zon <<'ZIG'
.{
    .name = .app,
    .version = "0.0.0",
    .fingerprint = 0xc96e70cf00001234,
    .dependencies = .{ .dep = .{ .path = "dep" } },
    .paths = .{""},
}
ZIG
    cat > dep/build.zig <<'ZIG'
const std = @import("std");
pub const value = 20;
pub fn build(b: *std.Build) void {
    _ = b.addModule("dep", .{ .root_source_file = b.path("dep.zig") });
}
ZIG
    printf '.{ .name = .dep, .version = "0.0.0", .fingerprint = 0xf810543000001234, .paths = .{""} }\n' > dep/build.zig.zon
    printf 'pub const name = "value";\n' > dep/dep.zig
    printf 'pub const value = 1;\n' > build/helper.zig
    cat > main.zig <<'ZIG'
const std = @import("std");
pub fn main() void {
    std.debug.print("{s} {d}\n", .{ @import("dep").name, @import("options").value });
}
ZIG
    script false 'value 21'
    script true 'value 21'
    printf 'pub const value = 2;\n' > build/helper.zig
    script false 'value 22'
    sed -i 's/value = 20/value = 30/' dep/build.zig
    script false 'value 32'
    printf 'pub const value = 1;\n' > build/helper.zig
    sed -i 's/value = 30/value = 20/' dep/build.zig
    script true 'value 21'
    printf 'broken\n' >> build.zig
    rm -rf .zig-cache
    if "$gust" --local zig build 2>script.log; then
        echo 'broken build script incorrectly reported as success' >&2
        exit 1
    fi
    verify 'build.zig.*error:' script.log
else
    echo "Skipping Zig 0.17 build-script cache checks: need Linux and Zig 0.17, have $(uname -s) $("$gust" zig version)"
fi
echo "Zig smoke passed with $("$gust" zig version)"
