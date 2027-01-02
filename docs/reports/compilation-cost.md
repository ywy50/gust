---
kind: report
topic: increasing useful compilation work per program
audience: users, contributors
date: 2027-01-02
---

# Did changing the JSON parser from 2 to 66 fields increase compilation work?

**Yes.** In a 128-program calibration, plain Zig used 73% more CPU time to compile the version with 64 additional fields per JSON record. Each [generated executable](zig-workloads.md) parses the record and checks the values when run. We time the build, then check program exits separately. The follow-up holds the program count at 8,192.

## Results

One run per shape. Both produced the expected program exit values. The two builds ran on the X570 host while the other computer ran a plain Zig reference. No worker compiled either of these calibration builds.

| Measurement | Two fields per record | 66 fields per record |
| --- | ---: | ---: |
| Typed fields in each JSON record | 2 | 66 |
| Source bytes across 128 numbered programs | 57,726 | 664,064 |
| Elapsed time, µs | 6,325,221 | 11,200,700 |
| CPU time, µs | 127,521,213 | 220,881,934 |
| Peak resident memory, KiB | 205,984 | 204,372 |
| Input / output blocks | 0 / 0 | 0 / 0 |
| Exit code | 0 | 0 |

## Setup

Linux x86-64, Ryzen 9 5950X, Zig 0.17.1, small optimization, ordinary job count and a shared Zig global cache. Each calibration used a new project and seed 700,000,000. The [generator](../../scripts/projectcheck/json_workload_test.go) adds 64 typed numeric fields, parses the record, computes a weighted sum in Zig and checks that sum against an independent value generated in Go. Every program still has the same expected exit value. The check ran in a 12 GiB, 3,500-task headless scope.

## Sizing and limits

The original [plain Zig timing](cache-discovery/observed-1-baseline.jsonl) on the 7950X client used 4,954.97 CPU seconds for 8,192 programs. Applying the observed ratio of 1.732 estimates 1.048 CPU seconds per larger program. Two minutes of work for the 32 client and 16 worker logical CPUs would take approximately 5,498 programs at that cost. Keep 8,192 to compare the same number of programs and allow for variation. If the measured work runs out early, increase the count using the [follow-up plan](../designs/sustained-compilation.md#follow-up-with-measurements-on-all-five-machines).

This estimate includes build overhead. The machines have different processors. Elapsed time and the fraction delivered by workers depend on much more than CPU cost. The calibration cannot qualify a workload for the 100 pairs.

## Reproduce

Run the [plain Zig cost probe](../designs/sustained-compilation.md#increase-work-per-program) with the original and enlarged schemas. Record both command times before validating program outputs.

## Calibration for fewer large programs

**Adding 256 fields made each extra program take about 11 CPU seconds to compile.** The 64-field variant took about two. The 1,024-field parser exceeded the standard JSON parser's compile-time limit. We retained the failed attempt. It provides no successful compilation timing.

We ran plain Zig on the same X570 host, this time with fast release optimization. Source bytes count numbered programs only. Every successful row passed the exit checks. The supporting jobs were identical within each pair of sizes. The smaller runs have little opportunity for distributed work because they fit on the client.

| Extra fields | Programs | Source bytes | Exit | Elapsed µs | CPU µs | Peak KiB | Input / output blocks |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 64 | 16 | 82,401 | 0 | 5,384,013 | 38,324,591 | 220,012 | 3,112 / 5,152 |
| 64 | 32 | 165,058 | 0 | 5,850,633 | 69,670,701 | 212,960 | 0 / 0 |
| 1,024 | 2 | 158,800 | 1 | 3,617,154 | 5,446,448 | 203,720 | 0 / 0 |
| 256 | 2 | 39,658 | 0 | 13,293,859 | 24,528,472 | 635,168 | 0 / 0 |
| 256 | 4 | 79,254 | 0 | 13,672,836 | 46,654,415 | 608,460 | 0 / 0 |

Subtract the CPU times of the two successful builds at the same field count and divide by the difference in number of programs. The estimates are 1.959 and 11.063 CPU seconds per additional program. For the failed build, Zig reported that evaluation exceeded 1,000 backwards branches in the parser. A flat record with 256 extra fields needs no compiler modification. The time per program on the live client must be measured independently.

To reproduce a row, select its program count and additional field count with the cost probe. This runs the four-program case.

```sh
GUST_HEADLESS_MEMORY=12G GUST_HEADLESS_TASKS=3500 scripts/headless.sh go test -count=1 -timeout 20m -v -run '^TestCalibrateLoad$' ./scripts/projectcheck -args -calibrate-load -live-programs=4 -live-fields=256 -live-optimization=fast
```
