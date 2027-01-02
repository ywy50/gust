---
kind: template
topic: designs
audience: contributors, agents
---

# Design template

Copy the block below to `docs/designs/NAME.md`. Research first, then write. Add the page to the [index](../INDEX.md#designs) and the [milestones](../roadmaps/plan.md#milestones). See the [Zig worker design](../designs/zig-workers.md) for an example.

```markdown
---
kind: design
topic: what this covers
audience: contributors
status: planned
---

# What the feature does for the user

## Goal

One or two sentences about the result, not the technique.

## Current behavior

What happens today, with links to code and measurements.

## Design

How it works, step by step. Name the inputs, the data that is stored and
every check that protects correctness.

## Settings

New commands, variables and defaults. Write "None" if there are none.

## Failure handling

A table of what can go wrong and what the user then sees.

## Implementation steps

Numbered steps that can each be committed, tested and released.

## Checks

The tests that prove it works, including the ways it could fail.

## Measurement

Before measuring, state the hypothesis and a competing explanation. Specify what changes and what stays fixed. Describe the actual task in plain words, its inputs, units and scale. Name the baseline revision, workload generator, seeds, cache states, repetitions, run order and uncertainty analysis. Describe how to verify the intended path and outputs, what would contradict the hypothesis, how to handle failures and what remains inconclusive. Commit this protocol before the first run. Date and explain amendments before collecting further data.

## Out of scope

What this deliberately does not do.

## Open questions

What is unknown, and which step will answer it.
```
