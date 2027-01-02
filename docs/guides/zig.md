---
kind: guide
topic: one Zig executable across several workers
audience: Zig project maintainers
---

# Build one Zig executable on two workers

**Gust can distribute separate compiler calls within one `zig build`.** In the [calculator example](../../examples/zig-objects), two workers compile addition and multiplication at the same time. Your machine links both objects with `main.zig` into one program, `calc`. [See the diagram](../../README.md#how-distributed-compilation-works).

| Machine | Input | What it produces |
| --- | --- | --- |
| Worker A | `add.zig` | Returns `add.o`, the object file containing the compiled addition function. |
| Worker B | `mul.zig` | Returns `mul.o`, the object file containing the compiled multiplication function. |
| Your machine | `main.zig`, `add.o` and `mul.o` | Zig builds and links `calc`. Running it evaluates `(1 + 5) × 7` and prints `42`. |

The two object files hold machine code. Neither runs by itself. Zig manages their paths in its build cache and uses the verified copies that Gust returns. [Step through the build](https://ywy50.github.io/gust/?tab=architecture) to compare workers with a client-only build or change addition and see which object Gust reuses.

### Will the next build go back to worker A?

**Only if Gust needs a worker and A holds a usable copy.** After A compiles `add.zig`, A keeps the result and your machine saves a verified copy. Gust also records where it found the result. The cache key includes the compiler, target, flags and inputs. Another build using the same filename with different code needs a different result.

| Next build | Where `add.o` comes from | Trace |
| --- | --- | --- |
| Your machine has a matching result | Gust restores it without contacting a worker. | `hit` |
| Your machine misses and the directory lists a valid copy on A | A returns the verified object without running Zig or receiving sources. | `remote` with `cached=true` and `discovered=true` |
| A lost its copy and B also reported one | Gust asks B for the object and verifies it. | `remote` with `cached=true` and `discovered=true` |
| Gust finds no verified copy and your machine has a free local slot in automatic mode | Zig compiles it locally. A free local slot can also avoid starting a cold SSH gateway solely to search. | `local` |
| Gust assigns a normal compilation to B | B checks its own cache, then requests missing inputs and compiles only on a miss. | `remote` with `cached=true` for reuse or `cached=false` for a compile |

**When both objects are needed**, suppose A and B have `add.o` and only B has `mul.o`. Gust [matches requests ready together](../designs/scheduling.md#discover-verified-zig-results) so free worker A returns `add.o` and B returns `mul.o`, even if addition arrived first. If only B has both, B can return both without compiling. There is no permanent assignment.

The [directory](../designs/result-index.md#where-the-directory-lives) follows the provider and gateway. A fresh checkout and an empty client artifact cache can still use it. Direct connections share records for the same user on the client machine. Gateway connections share records through the same gateway account. An unreported copy can be missed until a normal worker request finds it. Gust never polls every worker.

## In your project

First inspect the compiler calls for a clean build. Keep your normal target, optimization and build options.

```sh
zig build --verbose
```

If you already see independent `build-obj` or `build-lib` calls feeding the executable, **leave the code alone**. Enroll workers and try `gust --trace zig build`. Each step can start as soon as its inputs are ready.

If `build-exe` does all the compilation and no separate objects or libraries feed it, Zig analyzes the root and its imports together. More files, `@import` statements, threads or workers won't divide [that one call](../decisions/0001-compiler-boundary.md). To expose separate work, choose two substantial components that can compile without each other's outputs.

| Where to change the project | What the calculator does |
| --- | --- |
| Component sources | [add.zig](../../examples/zig-objects/add.zig) and [mul.zig](../../examples/zig-objects/mul.zig) each define an `export fn`. Keep the implementation and its private imports inside the component. |
| Application code | Replace direct imports of the extracted implementations with matching `extern fn` declarations and calls as in [main.zig](../../examples/zig-objects/main.zig). Match names, argument types, result types and calling convention. |
| Build graph | [build.zig](../../examples/zig-objects/build.zig) creates one module and one `b.addObject` step per component. Attach each component's imports and generated files to its module. Use the same target and optimization mode as the executable. |
| Final executable | `app.addObjectFile(obj.getEmittedBin())` makes the application wait for each object. Neither object waits for the other. `b.addExecutable` produces the single program. |

The example uses the host target and strips symbols for a repeatable comparison. Keep your project's target, debug settings, dependency imports and generated inputs when adapting it. The ordinary `zig build` must still work without Gust.

## Try the example

Use a Linux x86-64 client, Zig 0.17.1, `jq` and [Gust with two trusted workers](README.md#set-up-the-examples) with a matching Zig toolchain. From a Gust checkout, confirm the workers are reachable and enter the example.

```sh
gust workers check &&
cd examples/zig-objects
```

Build a reference first. It should print `42`. A separate prefix keeps it available for comparison.

```sh
zig build -j2 -Doptimize=small --prefix zig-out/plain &&
./zig-out/plain/bin/calc
```

For this demonstration, `-j2` allows two concurrent jobs, `GUST_ROUTE=remote` offers work to workers first and `GUST_WORKER_SLOTS=1` lets each worker take one job at a time. The trace goes to a file so you can check placement. On Zig 0.16.0, use `-Doptimize=ReleaseSmall` in both builds.

```sh
GUST_ROUTE=remote GUST_WORKER_SLOTS=1 gust --trace=json zig build -j2 -Doptimize=small 2>zig-out/trace.jsonl
```

## Verify the build

The program should print `42`. A silent `cmp` means the two executables match byte for byte. The last command shows which machine completed each step.

```sh
./zig-out/bin/calc
cmp zig-out/plain/bin/calc zig-out/bin/calc
jq -r 'select(.name) | [.name, .command, .event, .worker, .cached] | @tsv' zig-out/trace.jsonl
```

For a first build with no cached results, this [calculator-specific check](../../examples/zig-objects/placement.jq) prints `true` only if **two distinct workers compiled** `add` and `mul` and the client built `calc`. It rejects worker cache hits, local fallback and missing object results.

```sh
jq -se -f placement.jq zig-out/trace.jsonl
```

**In your own trace**, find the `build-obj` or `build-lib` rows for your components. Look for `remote`, `cached=false`, distinct worker names and no retries. A client `hit` or a `remote` event with `cached=true` means previous work was reused. To exercise both compiles again, make a fresh harmless edit to both sources before repeating the comparison. Deleting `zig-out` leaves both caches available.

Compare the original tests and program behavior with plain Zig. Then edit just one component and check which objects recompile. Compare finished programs byte for byte, not objects or static libraries. Those [can differ between two builds with plain Zig](../cookbook/reproducible-builds.md#known-upstream-compiler-limitations), for example with another number of threads.

## Rebuild after every edit

Zig can keep watching your sources and rebuild when you save a file. Gust then uses its cache and workers for each rebuild.

```sh
gust --trace zig build --watch
```

Change `add.zig` and save. Only `add` and `calc` compile again. Undo the change and save. Both are a `hit`. Press Ctrl+C to stop.

The cache and workers also serve `--webui`, `--fuzz` and the build server that editors start with `--listen=-`. See [what each of them reports](../contracts/cli.md#zig-builds-that-wait-for-edits).

## Limits

A `local` or `pass` event can be expected even for independent jobs. Host libraries, native C builds and links with object inputs can require the client. Check [eligibility](../contracts/cli.md#eligibility), [trace fields](../contracts/cli.md) and [worker diagnostics](../cookbook/troubleshooting.md) before changing your code.

With `-fincremental`, Zig compiles everything itself. The trace [says so](../contracts/cli.md#zig-builds-without-the-cache).

After an edit, a worker compiles the whole program, library or object that contains it. Only the Zig compiler on your own machine can redo just the changed code, with `-fincremental`. See [what an edit recompiles](../contracts/languages.md#what-an-edit-recompiles).

Use this pattern for components with a small, stable interface. Generic functions and compile-time Zig types need their definitions available during compilation. Keep them in imported modules or expose a concrete, ABI-compatible function. Separate objects can reduce cross-module optimization and add transfer and linking costs. Measure a representative clean build and an edit before keeping the split.

For everyday builds, `gust zig build` can reuse a worker copy before choosing where to compile. [Try changing the route and cache contents](https://ywy50.github.io/gust/?tab=routing) to follow `add.o` through a client hit, worker lookup, new compilation or retry.

**Verified on Linux x86-64, 2027-01-01.** Two live workers each compiled one object with Zig 0.17.1 and 0.16.0. Both optimized executables matched plain Zig and printed `42`. An initial 0.17.1 debug build also printed `42`, but its bytes differed across directories, including between two plain Zig builds. The [smoke test](../../scripts/zig-smoke.sh) checks the example's local result.

Repeating the 0.17.1 instructions on a second pair of workers took 6,521 ms in total. The two uncached requests took 4,652 and 4,717 ms, so they overlapped. These durations include communication. The next build restored all three outputs locally. Changing `add` to return `a + b + 1` recompiled only that object on a worker, reused `mul`, relinked locally and printed `49`.
