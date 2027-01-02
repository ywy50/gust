---
kind: architecture
topic: Zig build graph
audience: contributors
---

# How a Zig build runs

```mermaid
sequenceDiagram
    accTitle: Compiler request and verified artifact lifecycle
    participant Z as Zig runner
    participant S as Compiler shim
    participant G as Gust coordinator
    participant K as Verified cache
    participant C as Local or worker compiler
    Z->>S: Invoke compiler with original arguments
    S->>G: Send working directory and arguments
    G->>G: Resolve inputs and fingerprint toolchain
    G->>K: Look up action key
    alt Verified hit
        K-->>G: Restore output and saved reply
    else Miss
        G->>C: Compile with the selected toolchain
        C-->>G: Return artifacts and compiler reply
        G->>G: Validate reply and recheck inputs
        G->>K: Publish blobs, then action record
    end
    G-->>S: Return protocol reply
    S-->>Z: Pass artifact back to the runner
    Note over Z,S: An unverifiable request stays with the original compiler
```

1. [The launcher](../../internal/app/app.go) resolves Zig and runs `zig env`. Its [CPU query](../../internal/zig/native.go) uses the selected Zig standard library to serialize the host triple and CPU features. Direct compiler paths allow the query to run in parallel with discovery. Both must use the same executable. On Linux x86-64 the [compact helper](../../internal/zig/native_linux.zig) computes the report at compile time. Other platforms, launchers, relative overrides and retries use [the runtime helper](../../internal/zig/native.zig). After `zig env`, Gust verifies the toolchain fingerprint and (for build graphs) locates the runner. All checks must pass before building. On Linux, [startup.go](../../internal/zig/startup.go) memoizes `zig env`, host CPU, and runner path until the compiler, Zig settings, libc, kernel, boot ID, or CPU features change. The toolchain fingerprint is always checked.
2. [tool.go](../../internal/zig/tool.go) locates Zig 0.17's Maker and launches it with a private compiler shim as `--zig=`. On a fresh Linux x86-64 installation, [maker.go](../../internal/zig/maker.go) can compile 0.17.1's installed Maker directly. [Eligibility and checks](../designs/hot-path.md#first-maker-compilation). Zig 0.16 uses a patched private copy of its stdlib build runner via `--build-runner` (one assignment changed, installed files untouched).
3. [shim.go](../../internal/app/shim.go) forwards each compile command over a private Unix socket to the coordinator. Config, package fetching, install, tests, and user programs stay with Zig. Stdin stays untouched until a complete reply arrives so fallback to the original compiler works cleanly. Zig passes long commands as `COMMAND @FILE`. The coordinator [verifies and expands the file](../../internal/zig/argfile.go) before planning.
4. [plan.go](../../internal/zig/plan.go) resolves native targets per module while preserving explicit cross targets. [source.go](../../internal/zig/source.go) walks declared module roots following literal imports and `@embedFile` via [scan.go](../../internal/zig/scan.go) (using [SIMD](../decisions/0004-simd-scanner.md) where available). Gust hashes ordered flags, source paths/bytes, compiler version and [toolchain fingerprint](../../internal/zig/fingerprint.go). Only actions using [concatenated embed paths](../designs/zig-workers.md#concatenated-embed-paths) include the `EmbedConcat` key field.
5. [compile.go](../../internal/zig/compile.go) sends one update + exit over Zig's stdio protocol and verifies the compiler's input report against planned inputs. [protocol.go](../../internal/zig/protocol.go) requires matching version, output digest, and final empty error bundle (exit 0 alone is insufficient).
6. [Capture](../../internal/store/capture.go) opens each accepted compiler output once, stages it privately, compares every byte with the source while hashing the staged file, then checks the source path and metadata. [The store](../../internal/store/store.go) publishes complete SHA-256 blobs before the checksummed action record. [Restore](../../internal/store/restore.go) verifies bytes, leaves already-matching outputs in place, and stages before publishing. On a client or worker cache hit, Gust sets the cache-hit bit in the protocol reply so Zig reuses the restored output.

Direct `build-obj` shares the same plan, copying only the primary object to the requested path (leaving intermediate digest files behind).

Some files contain the name from `-femit-bin`. For direct compiles Gust [treats them as follows](../../internal/zig/outputs.go). [A test](../../internal/zig/outputs_test.go) compares renamed outputs with plain Zig byte for byte.

| Output with a chosen name | What contains the name | Gust |
| --- | --- | --- |
| Windows program or DLL | The PDB reference and the import library | Passes the name to Zig with `--name` and makes it part of the key |
| Program for macOS or another Apple system | The signature on Apple silicon | Leaves it to Zig, because `--name` also reorders the program's functions |
| Dynamic library for macOS or another Apple system | The install name, which is the whole path | Leaves it to Zig, even under its default filename |
| Static library with Zig 0.16 | The label of its member | Leaves it to Zig |

## Toolchain identity

The pure-Zig fingerprint hashes the compiler, stdlib, compiler runtime, and support files while skipping `libc`, `libcxx`, `libcxxabi`, `libtsan`, and `libunwind` (which dominate cold metadata reads). If a compilation reports a dependency in a skipped tree, Gust discards the result and falls back to Zig. Any change in compiler binary, size, mode, mtime, or ctime invalidates the memoized identity.

Gust [walks each library in lexical order](../designs/hot-path.md#cold-toolchain-fingerprints) and rechecks the compiler and file stamps before publishing a fresh fingerprint. If a build also needs the full C library, its second hash can resume after the same settled compiler bytes. Only the completed fingerprints are saved to disk. The fingerprint identities and memo keys match 0.10.1.

## Delivering a compiler reply

[scripts/build.sh](../../scripts/build.sh) embeds the native [Zig shim](../../internal/shim/shim.zig); Gust verifies its digest and stages it privately (builds without the payload use the equivalent Go shim). Requests carry working directory and argv over the Unix socket with a `u32` byte length and NUL separators. Empty response = exec original compiler; non-empty response = Zig binary protocol reply, forwarded after reading the one-shot request and acknowledged back to Gust ([shim measurements](../reports/shim.md)).

Local misses and remote replies (including worker hits) recheck declared inputs before storing or installing; concurrent edits defer to plain Zig. Named imports override same-named files on disk (including `@embedFile`). Scans escaping a module root or hitting a symlink defer to Zig.

Relative cache/lib paths reported by Zig are resolved against the project directory before spawning helpers elsewhere. Maker discovery handles quoted paths with spaces and validates compiler, lib, cache, digest, and seed before launch.

## The build script

Zig 0.17 compiles `build.zig` into `configurer` alongside a stdlib root file, package scripts, and generated dependency list. On Linux, [plan.go](../../internal/zig/plan.go) plans it like any action with two exceptions:
- **Local only** (it executes only on the client).
- **External root path** is normalized relative to Zig's lib dir (already covered by the toolchain fingerprint).

Zig still runs the script uncached; if Zig's generated global-cache file disappears, Gust recompiles it ([zig-smoke.sh](../../scripts/zig-smoke.sh) tests edits and breakages; [plan_test.go](../../internal/zig/plan_test.go) tests missing files). Zig 0.16 compiles `build.zig` in-process (invisible to Gust); macOS links files outside the fingerprint, so Zig handles it.

## C code and system libraries

Gust discovers C headers and libraries from compiler reports and linker output, storing them as [notes](../../internal/zig/foreign.go) alongside the result, including negative search paths checked without finding a match. Hits require every noted file's content to match and every negative path to stay absent. Note keys cover args, project path, native system, and the C compiler Zig queries for libc.

This observation path runs on the client. See [zig-c-code.md](../designs/zig-c-code.md) for exclusions and [ccodecheck](../../scripts/ccodecheck/main.go) for syscall-trace validation.

For [C code that a worker can compile](../designs/zig-workers.md#whole-programs-and-ordinary-c-sources), [portable.go](../../internal/zig/portable.go) finds every project file that any header name could select. Gust hashes those files into `gust-zig-c-v3` with the existing Zig inputs and a second fingerprint covering the complete Zig library. Workers check that fingerprint before looking up an action or requesting files. Each job replans the staged inputs and validates the compiler report. Absolute C input names in verified replies become relative to the working directory before caching. The client rechecks sources on hits and misses.

### C header translation

Maker's [translation step](../../internal/zig/translate.go) goes through both shims. A fresh private compiler cache on each miss avoids stale include resolution. The [reply parser](../../internal/zig/protocol.go) requires a final digest for a successful translation. Only the expected generated Zig file is staged into the project cache, including on a local miss. All other compilations and worker replies still require a final empty error bundle. See the [protocol observations](../research/zig-c-inputs.md#zig-0171-translation).

## Worker lifecycle

### One compilation across the network

The [README overview](../../README.md#how-distributed-compilation-works) shows two workers compiling parts of [one Zig executable](../guides/zig.md). This sequence follows one of those compiler calls. Gust chooses a worker by load and the files it already has. A worker cache hit skips compilation. [Small files travel without being asked for](../designs/hot-path.md#round-trips-per-job). On a miss the worker requests any other missing files by hash. The client verifies the result and runs tests and programs locally. If an input changed, Gust discards the result and lets Zig rebuild locally.

```mermaid
sequenceDiagram
    accTitle: How distributed compilation works
    accDescr: The local scheduler sends one eligible miss to a trusted worker with a matching Zig toolchain. The request carries small inputs the worker may lack. A worker cache hit skips compilation. Otherwise the worker requests other missing files by hash and compiles in a fresh directory. The answer carries small outputs. Gust verifies and restores the result on the client. If the connection fails, Gust can retry another ready worker or compile locally. Zig runs tests and programs on the client.
    participant Z as Local Zig runner
    participant G as Gust on the client
    participant W as Enrolled worker
    Z->>G: Request one compile
    Note over G: Choose a worker by load<br/>and cached inputs
    G->>W: Zig version and toolchain hash
    W-->>G: Matching toolchain verified
    G->>W: Flags, target, input hashes<br/>and small new inputs
    alt Worker cache hit
        Note over W: Verify cached output
    else Worker cache miss
        opt Inputs still missing
            W-->>G: Request them by hash
            G->>W: Only the requested files
        end
        Note over W: Check inputs and compile<br/>in a fresh directory
    end
    W-->>G: Compiler reply, output hashes<br/>and small outputs
    opt Outputs still missing
        G->>W: Request them
        W-->>G: Only the requested bytes
    end
    Note over G: Recheck local inputs<br/>Verify and restore outputs
    G-->>Z: Return the artifact
    Note over Z: Run tests and programs<br/>on the client
    Note over G,W: If the connection drops at any stage,<br/>try another ready worker or compile locally.
```

### Sessions and transfers

For eligible Zig actions requiring a worker, [result discovery](../designs/result-index.md) looks up the exact digest in a private directory on the client or gateway. An enrolled holder can return a verified object without receiving source or invoking the compiler. A stale report can be withdrawn only if its publication token still matches. A connection error retains the report. [The scheduler](../../internal/fleet/discovery.go) resumes normal placement if no valid copy arrives. A local hit bypasses all these steps.

[Cache maintenance](../../internal/fleet/cache.go) opens one bounded provider connection to the saved worker through its configured gateway. After binary bootstrap it opens a dedicated [cache conversation](../../internal/worker/cache.go). Only the operation and optional size travel to the worker. Inspection, preview and eviction need no compiler or project inputs. The connection closes after the report. Builds never scan for automatic eviction.

[pool.go](../../internal/fleet/pool.go) opens sessions lazily on cache misses, multiplexing [worker jobs](../designs/worker-slots.md) as numbered streams over one session per host. Between builds, the [keeper](../../internal/fleet/keep.go) [retains idle sessions](../designs/sessions.md). [transport.go](../../internal/fleet/transport.go) SHA-256-verifies the worker binary and uploads it on the same stream if missing; workers verify their Zig install before requesting inputs.

With a gateway (`--via`), all streams share **one SSH connection** via [relay/server.go](../../internal/relay/server.go) (uploaded and verified the same way), running `sortie exec` per worker with 1 MiB per-direction stream windows so a stalled reader blocks only its stream. After a build, the relay retains idle workers and the keeper holds the single SSH connection. A dead relay restarts once; if the relay cannot run, workers fall back to per-stream SSH; SSH login failures stop further attempts behind that gateway.

Bootstrap sends a stream-version greeting ahead of remote shell startup. On the gateway, [the client](../../internal/relay/client.go) queues it with the worker stream open. On a binary miss the shell skips that frame and advertises any patch-capable predecessor. If the client holds that predecessor it can send a smaller [binary delta](../../internal/delta/delta.go) applied by `gust __patch`. Otherwise the client gzips the binary once per pool and reverifies its hash. After upload the client resends the greeting. The shell checks SHA-256 before launching the worker.

The client [records a patch base](../../internal/fleet/transport.go) once per missing executable in a pool. Simultaneous workers share this copy. The writer verifies the exact length and SHA-256 before atomic publication. A failed copy can be retried and never prevents compilation. Delta generation checks both input hashes again.

[Each job slot](../../internal/fleet/gateway.go) queues its protocol version, Zig version and toolchain fingerprint with the stream open. Only greetings can precede acknowledgment. The client waits for the stream and the verified toolchain reply before sending a job. This permits different Zig versions on one session while detecting toolchain changes. Reused sessions skip bootstrap and reconnect if the greeting times out after 5 s.

[Protocol v10](../../internal/worker/wire.go) uses size-bounded control frames with a session sliding compression dictionary and solid `flate` batches for small missing inputs. [Small inputs and outputs are sent ahead](../../internal/worker/push.go) within fixed limits. Clients fetch the remaining outputs: they skip locally verified outputs/large replies and send 8-byte base prefixes; workers resolve bases from sharded blob dirs and transmit the smallest of raw, `flate`, or binary delta. Intermediate LLVM `*_zcu.o` / `*_zcu.obj` files beside linked Zig outputs are skipped. Clients reject undeclared hash requests, validate replies before storing blobs, recheck local inputs, and never send host env. Workers compile in fresh dirs, recompile if stored output is corrupt, and verify manifests.

Clean worker rejections leave streams reusable. Broken connections drop the slot for the build, waking waiting jobs to run locally when the last slot fails. Cache entries do not attest worker identity. Enroll trusted workers only.

## One shim for several compilers

[shim.zig](../../internal/shim/shim.zig) handles Zig build-runner socket calls; [delegate.zig](../../internal/shim/delegate.zig) dispatches other entry points by `argv[0]`:

| Entry point | Compiler source | Action |
| --- | --- | --- |
| C/C++ driver name | Resolved by Go before alias injection | Forward real binary and args to selected wrapper |
| `gust-cc` | First arg from CMake or direct compiler CLI | Forward full compiler command |
| `gust-rustc` | First arg from Cargo or direct Rust CLI | Forward `rustc` and args to `sccache` or Rust coordinator |
| Named cache tool or `cmake` inside Make/Ninja | Original `PATH` executable | Strip temporary aliases so explicit commands run normally |

[traditional/run.go](../../internal/traditional/run.go) selects the route once via child-only env vars, which the shim strips along with its directory from `PATH` before `exec`. Missing automatic wrappers allow direct fallback; once a wrapper starts, its exit status is final. Outside Gust, a persisted CMake launcher runs the original compiler directly (see [traditional.md](../cookbook/traditional.md)).

## Direct Rust actions

Cargo invokes the wrapper with the original `rustc` command; the wrapper queries the local coordinator over a private socket. For eligible libraries and supported links, the coordinator uses `rustc` to discover source and env dependencies, validates paths, and hashes inputs plus compiler, stdlib, args, and runtime libraries.

Rust setup `bundle-v3` requests the runtime and the first queued crate's selected sysroot files together. Each stream stages its verified subset privately. When the selection and file identities match, individual read-only mounts preserve runtime aliases such as Arch's `rustc_driver`. Other sets use normal per-action staging. Every action retains its full manifest and existing key.

Workers mount the verified Rust toolchain and staged inputs at original paths inside a private namespace (`bwrap`), using the same verified blob transport as Zig. Successful outputs must match declared dependencies and expected library, metadata, and dep-info artifacts. The coordinator rechecks inputs and restores files before emitting `rustc` artifact messages. Unsupported calls or invalid outputs fall back to local `rustc`.
