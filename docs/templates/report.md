---
kind: template
topic: reports
audience: contributors, agents
---

# Report template

A report preserves a measurement as it was on one day. Do not update its numbers later. Write a new report and link the two. See the [scanner report](../reports/scanner.md) for an example.

Link the [measurement plan](design.md#measurement) at the revision committed before collection. Link subsequent amendments separately. For an exploratory pilot, state the question and limits. Keep hypotheses suggested by its results for a new test with independent inputs.

```markdown
---
kind: report
topic: what was measured
audience: contributors
date: YYYY-MM-DD
---

# The result as a statement

The main number, what it compares and what it does not show.

## Hypotheses and controls

Give each hypothesis its prediction, comparison and competing explanation. State the observation that would count against it. Identify any question or criterion added after seeing the data.

## Results

A verdict for each hypothesis, with the primary metric and denominator. Show all conditions, independent sample counts, spread and uncertainty where justified. Include failures, regressions and inconclusive evidence.

## Setup

Describe what the program actually does. Define each quantity and unit before its first use. Specify hardware, versions, workload, fixed inputs, controlled changes, order, repetitions, state of each cache, timing boundaries and checks of the actual execution path and outputs.

## Limits

Record deviations from the protocol, possible confounders and what could make this result different elsewhere. Separate observations from causal claims and follow-up ideas.

## Reproduce

The exact commands.
```
