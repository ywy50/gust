---
kind: design
topic: native compiler actions from MSBuild
audience: contributors
status: implemented
---

# Native C and C++ from MSBuild

## Goal

Keep the selected MSBuild driver, restore, compiler settings, targets and incremental scheduling. Reuse verified native compiler results from mixed projects.

## Current behavior

[`gust msbuild`](../cookbook/traditional.md#msbuild), `gust dotnet msbuild` and `gust dotnet build` keep MSBuild in charge and can send eligible GCC compile-only calls from Unix `Exec` tasks to enrolled workers. Managed compilation stays local.

## Design

Accept `gust msbuild`, `gust dotnet msbuild` and `gust dotnet build`. Run the named executable and arguments unchanged. With enrolled workers, use the existing temporary C compiler aliases and GCC coordinator. Keep MSBuild's job count, logger, C# task, compiler server and target selection. Leave absolute compiler paths and task-specific replacement paths intact. Never dispatch whole projects or arbitrary shell commands.

## Settings

Use existing worker configuration and trace flags. Do not synthesize an SDK verb for a missing standalone executable. Other `dotnet` commands run normally without automatic aliases.

## Failure handling

Trace the local managed boundary and per-compiler placement. Preserve explicit launchers and local or bypass modes. If the remote job fails, use Gust's local retry and let MSBuild interpret the original tool status and messages.

## Implementation steps

1. Register both drivers and route eligible child compilers through the existing build coordinator.
2. Verify command selection and compiler placement with a public native and managed fixture.

## Checks

Check the native object, managed library, incremental skips, changed headers, selected compiler, invalid input and loss of workers. Run headlessly with local SDK packs, isolated user directories, telemetry disabled, package feeds cleared and no persistent build server.

## Measurement

Compare wall and CPU time, peak RSS and worker traffic against plain SDK commands. Count remote actions and local hits separately. Timing never gates correctness.

## Out of scope

No remote Roslyn, F#, Visual Basic, MSVC, Windows workers, restore, tests or arbitrary project tasks. A managed worker would need a separate input contract for SDK references, analyzers, generators, signing, compiler servers and all outputs.
