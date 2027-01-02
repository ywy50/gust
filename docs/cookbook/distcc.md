---
kind: cookbook
topic: distcc over Sortie
audience: users, operators, contributors
---

# Run distcc over Sortie

Opt-in SSH transport backing local `distcc` with [enrolled Sortie sessions](sortie.md) for C/C++ builds. Standard `distcc` handles preprocessing and distribution; with `ccache`, only misses reach `distcc`; build runners and linkers remain local.

## Choose the route

Use trusted projects and workers only (`distcc` sends preprocessed source, embedded data, paths, and flags; worker objects are executable code). Requires `distcc` locally and compatible `distccd` plus matching compiler/target/toolchain on workers (absolute compiler paths must match or be mapped on the server). Uses `distcc`'s own compiler selection and fallback (Zig fingerprinting applies only to native Zig workers).

Check your enrolled Sortie sessions, then enable for one build (leave `DISTCC_HOSTS` and `DISTCC_SSH` unset):

```sh
gust workers list
GUST_DISTCC=sortie gust --trace make -j4
```

Export `GUST_DISTCC=sortie` to reuse across Make, Ninja, and configured CMake via standard [wrapper selection](traditional.md#c-and-c-backend-selection); `unset GUST_DISTCC` to disable.

## What changes for the child build

- Allocates one `distcc` slot per enrolled session, pointing `DISTCC_SSH` at the current `gust` binary; never launches, lists, or releases VMs.
- Revalidates worker name and `distcc` args per connection and runs `distccd --inetd` over `sortie exec` (`distcc` 3.4's `--enable-tcp-insecure` is allowed only alongside fixed single-request stdio mode; no TCP listener or daemon opens).
- Set `GUST_DISTCCD` to an absolute path ending in `/distccd` if outside worker `PATH` (rejects spaces, shell syntax, and `..`).
- Explicit `DISTCC_HOSTS` or `DISTCC_SSH` (even empty) disables auto-routing; explicit `CCACHE_PREFIX` takes precedence; `--local` and `--no-cache` skip automatic transport.
- Each miss opens a Sortie connection, so small units may be faster locally. See [preprocessing checks](../reports/cpp-preprocessing.md) for source-location/diagnostic caveats.

## Verify without a cloud worker

[scripts/distcccheck/main.go](../../scripts/distcccheck/main.go) runs real `distcc`/`distccd` with isolated caches and an offline Sortie stand-in (Linux x86-64, Zig 0.17.1, Make, `ccache`, `distcc`, `distccd`; uses Zig's C/C++ frontends to match compilers):

```sh
make distcccheck
```

## Verify on enrolled workers

Temporarily uploads local Linux x86-64 `distccd`, two tiny launchers, and synthetic inputs to 1–4 trusted sessions (requires compatible shared libs), verifies bundle and worker Zig, and cleans up temp dirs without installing packages or leaving daemons running:

```sh
scripts/headless.sh bin/gust workers check
scripts/headless.sh go run ./scripts/distcccheck --live
```

Bundle a compatible local `libpopt` if workers lack it:

```sh
scripts/headless.sh go run ./scripts/distcccheck --live --libpopt /usr/lib/libpopt.so.0
```

Disables local retries; requires one C and one C++ remote action per worker, two client `ccache` hits after deleting outputs, and one remote C rebuild after a header edit; compares exported machine code against local builds without executing objects. Leaves worker `distcc` config unchanged.
