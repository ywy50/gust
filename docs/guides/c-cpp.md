---
kind: guide
topic: parallel C, C++ and Fil-C compilation
audience: users
---

# Build one C or C++ executable on two workers

**Workers can compile separate source files at the same time. Your machine links their object files into one program.** If your build already runs one independent `-c` command per source, you need no code changes.

The [C example](../../examples/c/Makefile) builds just `north` when you request that target.

| Where | Input | Output |
| --- | --- | --- |
| Worker 1 | [north.c](../../examples/c/src/north.c) defines `main` | Returns `north.o`, the object file containing the program entry point. |
| Worker 2 | [compass.c](../../examples/c/src/compass.c) implements `compass_announce` | Returns `compass.o`, the object file containing the function that prints the direction. |
| Your machine | `north.o` and `compass.o` | The linker connects the call in `main` to its implementation and produces one executable, `north`. |

Each `.o` contains machine code for part of the program. Gust verifies the returned files and places them where Make expects them. The C++ and Fil-C examples follow this same sequence.

Either worker can take either source. The shared [header](../../examples/c/src/compass.h) declares the function, so neither compilation waits for the other.

## In your project

Use Linux x86-64 and [set up Gust and two trusted workers](README.md#set-up-the-examples) with Bubblewrap. They receive sources and return executable code.

Look at the build output for one executable. If you see separate compiles followed by a link, keep your normal compiler and flags. Prefix your build command with `gust` and allow at least two jobs. For a GNU Make project, try the default target with a trace.

```sh
gust --trace=json make -j2
```

With enough local slots, that command can stay entirely local. Use the settings in [the example](#try-the-example) to check worker placement.

Make recipes with absolute compiler paths bypass the aliases on `PATH`. For an existing [CMake build](../cookbook/traditional.md#cmake), configure with `gust cmake` before building so CMake records the launcher. Explicit project launchers take precedence.

If the driver compiles and links everything in one call, give the build tool separate jobs.

- **Source files.** Put independent functions in separate source files. Declare their interfaces in headers and track header dependencies on each object.
- **Make.** Give each source its own object rule with `-c`. Keep include paths, defines, target and optimization flags on each compile. Make the executable depend on all the objects. Preserve library order and link flags on the final link.
- **CMake.** List all sources on one executable target. Check whether a unity build combines them into one compilation.

Rebuild without Gust first and run your tests to catch missing dependencies or changes in behavior. Keep the ordinary build working without workers.

## Try the example

Run one example from the Gust checkout. `-B` asks Make to rerun the recipes and `-j2` allows both compiles together. For this demonstration, `GUST_ROUTE=remote` offers eligible work to workers first and `GUST_WORKER_SLOTS=1` limits each machine to one active job. Normal builds can omit both settings to use local capacity first.

### C

Build with GCC and check that the program prints `north`.

```sh
GUST_ROUTE=remote GUST_WORKER_SLOTS=1 gust --trace=json make \
    -C examples/c -B -j2 CC=gcc BUILD=build/gcc build/gcc/north &&
./examples/c/build/gcc/north
```

### C++

The [C++ Makefile](../../examples/cpp/Makefile) compiles [north.cpp](../../examples/cpp/src/north.cpp) and [compass.cpp](../../examples/cpp/src/compass.cpp) against [compass.hpp](../../examples/cpp/src/compass.hpp). Build with G++ and check for `north`.

```sh
GUST_ROUTE=remote GUST_WORKER_SLOTS=1 gust --trace=json make \
    -C examples/cpp -B -j2 CXX=g++ BUILD=build/g++ build/g++/north &&
./examples/cpp/build/g++/north
```

For [Clang](../cookbook/traditional.md#clang-workers), replace all occurrences of `gcc` with `clang` in the C example or `g++` with `clang++` in the C++ example. Each driver gets its own output directory.

### Fil-C

With the [Fil-C 0.687 musl package](../cookbook/traditional.md#fil-c) on `PATH`, keep the separate object rules and let the Fil-C driver perform the local link too. Build the C example with `filcc`.

```sh
GUST_ROUTE=remote GUST_WORKER_SLOTS=1 gust --trace=json make \
    -C examples/c -B -j2 CC=filcc BUILD=build/filcc build/filcc/north &&
./examples/c/build/filcc/north
```

For C++, use `fil++` and compile the same two files as C++17. The separate [iostream example](../../examples/cpp/src/compass.cpp) includes `ctime` indirectly. Gust keeps those compilations local because Fil-C does not report all their inputs.

```sh
GUST_ROUTE=remote GUST_WORKER_SLOTS=1 gust --trace=json make \
    -C examples/c -B -j2 CC=fil++ 'CFLAGS=-x c++ -std=c++17 -O2' \
    BUILD=build/fil++ build/fil++/north &&
./examples/c/build/fil++/north
```

Both examples should print `north`. Fil-C can produce different bytes across plain builds. The [Fil-C comparison](../reports/filc.md#one-program-on-two-workers) covers placement, symbols, behavior and replay.

## Verify the build

Read the JSON lines on standard error. Expect one `remote` event per source, with the two source names in `name`, **different** `worker` values and `cached: false` on both. The `command` is `gcc` for GCC and G++, `clang` for either Clang driver or `filc` for either Fil-C driver. A `local` link is expected.

With two offline worker processes, GCC/G++ 16.2.1 and Clang/Clang++ 23.1.7 each placed the two compiles on distinct workers. Both objects and the linked program matched plain Make byte for byte for each driver. The Fil-C example requires the separate distribution.

## Limits

- A `hit` or `cached: true` means reuse. Make's `-B` leaves Gust's caches intact. Edit both sources to exercise both compiles again.
- One worker name means one machine handled both jobs. Even with two slots available across the fleet, the first job can finish before a second worker is ready.
- Small jobs often fit on the client. For a local compile, check the trace reason, [driver and flag restrictions](../cookbook/traditional.md#workers-for-c-and-c) and [worker connectivity](../cookbook/troubleshooting.md). A successful build alone can hide a local retry.
- Gust checks every header a source file read before it reuses an object. Compiles that create or use a precompiled header stay on your machine.
