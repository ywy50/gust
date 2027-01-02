---
kind: guide
topic: parallel Cargo dependencies for a single Rust executable
audience: users
---

# Build one Rust executable on two workers

**Two workers can compile two independent library crates at the same time.** Cargo then builds the binary that uses both. If your program already has independent dependencies, keep your code and manifests.

The [calculator](../../examples/rust-crates/Cargo.toml) has one binary and two local dependencies.

| Machine | Input | What it produces |
| --- | --- | --- |
| Worker A | [add](../../examples/rust-crates/add/src/lib.rs) library crate | Returns a Rust library archive (`.rlib`) containing the addition function. |
| Worker B | [mul](../../examples/rust-crates/mul/src/lib.rs) library crate | Returns a Rust library archive (`.rlib`) containing the multiplication function. |
| Your machine or one eligible worker | [main.rs](../../examples/rust-crates/src/main.rs) and both libraries | The Rust compiler builds and links the `calc` executable. |
| Your machine | Verified `calc` executable | Running the program prints `42`. |

Gust returns the compiled libraries and their metadata to Cargo on your machine. If a worker handles the last step, Gust makes both libraries available there and brings back the executable. Cargo chooses the archive filenames.

The **build** of `mul` has no dependency on `add`, even though the **program** multiplies the result of an addition.

## In your project

Use Linux x86-64, a native Rust toolchain and [Gust with two trusted workers](README.md#set-up-the-examples) with Bubblewrap. Workers receive build inputs and return executable code.

Inspect the dependencies of your package. Choose two libraries that can build without each other. Cargo already knows how to schedule them.

```sh
cargo tree
```

If you only have a single crate, adding `mod` declarations or moving modules to other files leaves them in one `rustc` call. To create separate compile jobs where the code has a natural boundary, follow the example.

1. Put each independent library in its own package with a [Cargo.toml](../../examples/rust-crates/add/Cargo.toml) and `src/lib.rs`. Expose the functions the binary needs with `pub`. Give each library its own dependencies and features.
2. In the binary's [manifest](../../examples/rust-crates/Cargo.toml), add a path dependency for each library under `[dependencies]`. Declare both directly. If one library needs the other, Cargo must respect that order.
3. In [main.rs](../../examples/rust-crates/src/main.rs), call the functions through their crate names. Build and test with plain Cargo first. Check that feature selection, inputs and program output still match your original build.

Prefix the usual command with `gust`. Allow at least two jobs. By default, jobs that fit on your machine can stay there. Use the settings below to demonstrate distribution with a small build.

## Try the example

From the Gust checkout, build the calculator with only its two local dependencies. `-j2` lets Cargo run both compiles together. `GUST_ROUTE=remote` offers eligible work to workers first. `GUST_WORKER_SLOTS=1` allows one active job on each worker.

This comparison uses a fresh target directory for each build so a previous executable cannot mask a failure. It checks the output bytes before running the result.

```sh
(
    set -e
    cd examples/rust-crates
    work=$(mktemp -d)
    trap 'rm -rf "$work"' EXIT
    cargo build --release --locked --offline -j2 --target-dir "$work/plain"
    GUST_CACHE_DIR="$work/gust" GUST_ROUTE=remote GUST_WORKER_SLOTS=1 \
        gust --trace=json cargo build --release --locked --offline -j2 --target-dir "$work/wrapped"
    cmp "$work/plain/release/calc" "$work/wrapped/release/calc"
    "$work/wrapped/release/calc"
)
```

## Verify the build

Expect `42`. In the JSON lines on standard error, find the `rustc` events named `add` and `mul`. Both should have `event: remote`, `cached: false` and **different worker names**. Either worker can take either crate. A third event named `calc` shows where the final binary was built.

With Rust 1.100.1 and two offline worker processes, the libraries compiled on different workers. One worker built `calc`. The executable printed `42` and matched a plain release build byte for byte. The example also passed with `CARGO_TARGET_DIR` pointing elsewhere and left that directory untouched. The [local smoke test](../../scripts/traditional-smoke.sh) checks the calculator's output without workers. The [workspace check](../cookbook/verification.md#cargo-workspace) covers distribution, edits and worker loss.

## Limits

- Cargo can skip fresh crates entirely. A `hit` or `cached: true` means Gust reused an earlier result. Editing just the binary leaves unchanged libraries alone.
- A second checkout in another folder can reuse libraries if you [give both folders one name](../cookbook/traditional.md#the-same-code-in-another-folder). A library that could contain its folder compiles again.
- Without `--release`, Cargo compiles your own crates incrementally. A crate that your machine has compiled before stays there, so an edit redoes only the changed code. Crates from workers give the same files as plain Cargo. After a distributed build your machine has no earlier work to reuse, so the first edit of a crate [compiles that crate in full](../cookbook/traditional.md#incremental-compilation).
- A single crate remains one compiler job even with many code generation units. For tiny libraries, transferring the compiler and dependencies can take longer than compiling locally.
- After an edit, a worker compiles the whole crate. Rust's incremental compilation, which redoes only the changed code inside a crate, [works on your machine only](../contracts/languages.md#what-an-edit-recompiles).
- Linker options in `RUSTFLAGS`, such as `-C link-arg=-Wl,-z,relro,-z,now`, do not keep library crates on your machine, because rustc uses them only when it links. Workers also link programs and tests when every option has the form `-Wl,-z,KEYWORD`. Any other linker argument keeps the link on your machine.
- These options in `RUSTFLAGS` keep crates eligible for the cache and workers, as `-C NAME=VALUE` or `-CNAME=VALUE`: `opt-level`, `debuginfo`, `strip`, `panic`, `lto`, `codegen-units`, `debug-assertions`, `overflow-checks`, `embed-bitcode` and `linker-plugin-lto`. Most others, such as `target-cpu`, keep every crate on your machine.
- Workers compile the test programs of `cargo test`. The tests themselves always run on your machine, every time. The tests of a procedural macro crate compile on your machine.
- Cargo runs build scripts locally. Supported native GNU links can run on workers. [Explicit local linker selection](../cookbook/traditional.md#local-rust-linker-selection) keeps the final link on your machine.
- A crate that uses a procedural macro, such as `serde`'s derive, compiles on your machine, because the macro can read files that Gust does not know about. If you know that it does not, [allow the crate](../cookbook/traditional.md#procedural-macro-inputs) with `GUST_RUST_HERMETIC_PACKAGES`.
- If no worker is needed and you have sccache, Cargo uses it. From sccache 0.20, your own crates still compile incrementally. With an older version they do not, and the JSON trace [says so](../contracts/cli.md#rust-incremental-compilation).
- For missing worker events, check [Cargo wrapper settings](../cookbook/traditional.md#cargo-and-rustc), [settings that turn incremental compilation on](../cookbook/traditional.md#incremental-compilation) and [worker diagnostics](../cookbook/troubleshooting.md). To keep any package on your machine, name it in [`GUST_RUST_LOCAL_PACKAGES`](../contracts/configuration.md#environment-variables).
