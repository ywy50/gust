---
kind: report
topic: what the generated Zig programs do and how much source they contain
audience: users, contributors
date: 2027-01-02
---

# What did Zig compile?

**One build produces many separate executables. Each one parses JSON when you run it.** We time the build. Afterwards we run the programs to check their answers. No timing here measures JSON parsing speed.

## Read a workload

In the 8,192-program comparison, Zig builds 8,192 numbered executables and six supporting jobs. Each executable has a separate compiler call. Different machines can compile different programs in this one build. A single compiler call stays on one machine.

A **record** is one JSON object embedded in the Zig source. A **field** is one named value in that object. The two-field version reads a seed and a program number. For example, the first program of the original build reads `{"seed":800000000,"part":0}`.

The **66-field** version reads the same two identifiers plus 64 measurements named `metric0` through `metric63`. It multiplies each measurement by its position, adds the products and checks the sum against a value calculated independently in Go. The 258-field version adds 256 measurements instead. In trial 6 one program parses **four separate records**, each with 258 fields. That makes 1,032 values to parse in one executable.

Each program returns a value derived from the identifiers and shared inputs. We compare every installed file and exit value with plain Zig. The six supporting jobs build a source generator, two libraries, a program using those libraries, a program using C and a program reading embedded data. They count toward build time and whole-build cache hits. Only the numbered programs count toward the worker share.

## Source size

Each row describes one [declared workload](cache-discovery/workloads.jsonl). The byte range is the shortest through longest numbered Zig file. The line count includes blank lines. Individual files vary because the numeric literals differ and the first program imports additional modules.

| Trial | Programs | JSON records per program | Fields per record | Lines per program | Bytes per program | Zig optimizes for |
| ---: | ---: | ---: | ---: | ---: | ---: | --- |
| 1 | 8,192 | 1 | 2 | 9 | 449–557 | Smaller binaries |
| 2 | 16 | 1 | 66 | 75 | 5,138–5,237 | Faster execution |
| 3 | 16 | 1 | 258 | 267 | 19,739–19,979 | Faster execution |
| 4 | 32 | 1 | 258 | 267 | 19,749–20,016 | Faster execution |
| 5 | 64 | 1 | 258 | 267 | 19,758–20,130 | Faster execution |
| 6 | 16 | 4 | 258 | 1,060 | 84,505–85,738 | Faster execution |
| 7 | 309 | 1 | 258 | 267 | 19,775–20,270 | Faster execution |
| 8 | 8,192 | 1 | 66 | 75 | 5,136–5,330 | Smaller binaries |

Project totals count the numbered files plus the other 21 Zig and C files in the generated checkout. They include build scripts, local package sources and the unpacked dependency. They exclude package manifests, archives, data files, Zig's standard library, build outputs and code generated during the build. Source size measures the files present before compilation. It does not say how much code the compiler visited.

| Trial | Numbered source bytes | Project source files | Project source lines | Project source bytes |
| ---: | ---: | ---: | ---: | ---: |
| 1 | 3,701,782 | 8,213 | 73,826 | 3,706,524 |
| 2 | 82,396 | 37 | 1,298 | 87,136 |
| 3 | 318,211 | 37 | 4,370 | 322,951 |
| 4 | 638,364 | 53 | 8,642 | 643,104 |
| 5 | 1,280,869 | 85 | 17,186 | 1,285,609 |
| 6 | 1,364,731 | 37 | 17,058 | 1,369,471 |
| 7 | 6,238,425 | 330 | 82,601 | 6,243,166 |
| 8 | 43,455,247 | 8,213 | 614,498 | 43,459,989 |

## What the comparisons test

These are **exploratory pilots**. The questions and workload settings came from the linked plans. The table below explains their interpretation after collection began. It does not introduce a new pass criterion for earlier data.

| Comparison | What changes | What would count against the proposed explanation |
| --- | --- | --- |
| [1 and 8](../designs/sustained-compilation.md#increase-work-per-program) | At 8,192 programs, add 64 values and their checks to each record. Keep optimization for smaller binaries. | If plain Zig CPU time stays flat or drops, the extra code did not increase measured compiler work in that pair. Worker participation is a separate outcome. |
| [2, 3 and 6](large-programs.md) | At 16 programs, increase values per record and then records per program. Keep optimization for execution speed. | More compiler CPU without more worker results shows that increasing work inside a job alone did not distribute this build. |
| [3, 4, 5 and 7](large-programs.md#results) | Keep one 258-field record per program. Increase the program count from 16 to 32, 64 and 309. | If the accepted worker share stays flat or falls, adding independent jobs did not increase that share at that step. |
| [1 and 7](large-programs.md#similar-total-compiler-work) | Compare a similar measured CPU budget across two very different projects. | Similar total work with different worker shares argues against predicting placement from total CPU alone. Code, count and optimization all differ. |
| [Rebuilds](large-programs.md#rebuilding-the-309-programs) | Repeat each version's original inputs. Keep worker copies. Empty the client store, then retain it and remove Zig outputs. | Failing to recover more original worker results would count against improved discovery here. A longer elapsed time despite more hits would count against a speed benefit. |

The [original five-machine requirements](https://github.com/ywy50/gust/blob/8903e1823bbf1e434149a48a0aa82aac6348341d/docs/designs/sustained-compilation.md#observer-evidence) are separate. They test whether all machines sustain compilation together. They do not define optimal scheduling. A worker can return a cached program without compiling it.

## Setup and limits

We reconstructed these [source counts](cache-discovery/source-sizes.jsonl) after collection began using the [same generator](../../scripts/projectcheck/json_workload_test.go), both input seeds per trial and the [original graph](../../scripts/projectcheck/generate.go). The two seeds produced the same counts within each trial. The [trial 7 and 8 settings](https://github.com/ywy50/gust/blob/8903e1823bbf1e434149a48a0aa82aac6348341d/docs/reports/cache-discovery/workloads.jsonl) were committed before their runs. There was no numerical classification as small, medium or large. The compiler setting `-Doptimize=small` asks Zig to minimize the output binary. `-Doptimize=fast` targets runtime speed.

Compare [elapsed and CPU time](https://ywy50.github.io/gust/?tab=sustained#load-summary) separately. Elapsed seconds measure waiting time for one build. CPU seconds add up processor time across concurrent processes. The mean plain Zig CPU time per program includes the project's fixed costs and is an estimate of compiler work. Neither the number of lines nor the number of fields predicts a fixed compilation cost across machines.

## Reproduce

Regenerate the input counts in memory and compare them with the published rows. This check needs no worker and runs during the Pages build.

```sh
scripts/headless.sh go test -count=1 -run '^TestSourceInventory$' ./scripts/projectcheck
```
