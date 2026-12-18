---
title: Large reviews
description: How Zunft reviews a change too big for one context window - split by directory, reviewed in parallel, merged into one review.
---

Some changes don't fit into one agent's context window. Zunft doesn't squeeze them: it splits the review across several QA runs, keeps the shared state outside any single context, and merges the results into the one review an engineer sees. This is the part of the **work organizer** that's built; the rest is [planned](#planned).

```mermaid
flowchart TB
  change(["A change to review"]) --> count["Count the diff, in plain code"]
  count -- "fits one run" --> one["One QA run"]
  count -- "too big" --> split["Split by directory"]
  split --> p1["Part 1"] & p2["Part 2"] & p3["Part 3 …"]
  p1 & p2 & p3 --> synth["Synthesis run"]
  one --> review(["One review"])
  synth --> review
  opt["OpenCodeReview pass (ZUNFT_REVIEW_OCR)"] --> synth
```

## How it works

1. **Count.** When a review starts, the worker counts the change with `git diff base...head`: files, lines and size, a token taken as four bytes. Lock files, vendored and generated code are skipped. This is plain code, not a guess by the model.
2. **Split.** Up to `ZUNFT_REVIEW_PART_TOKENS` of diff (by default a quarter of the context window) gets one run. A larger change is split by directory: a directory's files stay in one part unless the directory alone is too large; neighbouring directories share a part while it has room. More than `ZUNFT_REVIEW_MAX_PARTS` (10) parts is refused, with the numbers, so the engineer can split the change.
3. **Review the parts.** Each part is an ordinary QA run with the same sandbox, budget and time limit, `ZUNFT_REVIEW_PARALLEL` (3) at a time. Its briefing is the change, every part's files with their line counts, its own files, and the summaries of the parts finished so far. A part whose run fails is tried once more, then reported as not covered.
4. **Merge.** Once every part ended, a synthesis run gets the parts' reviews (never their transcripts), checks how the parts fit together where they name shared interfaces, drops duplicates and submits one review. It names the files no part covered. If it fails twice, or the review's token budget (`ZUNFT_REVIEW_TOKEN_BUDGET`, 10M) is used up, plain code merges the parts' reviews instead, most severe comments first, and says so.

With `ZUNFT_REVIEW_OCR` on, a run of **Open Code Review** (alibaba/open-code-review) also reviews the change, **natively** on Zunft's own model: the `ocr` CLI picks the files and review rules (shipped in the run image at `config/ocr/`) and drives its own review agent, which calls Zunft's model through Zunft's proxy; the runner sends its findings to Zunft. A change that would fit one run is a split of one part then, so the pass runs beside QA and a synthesis merges both into the one review. The pass's verdict never decides the review — the synthesis and the plain-code merge take its comments and ignore its verdict, and QA's verdict stands. QA's parts never see the pass's findings, so its output can't steer QA's own review.

The review's page shows the plan, each part's status, run, attempts and result, and the cost so far, and lets an engineer cancel it.

## The rules

- **The plan is data, executed by plain code.** Limits are counted and enforced, not left to the model.
- **Results travel between runs, transcripts don't.** Each part returns a structured result with a size limit.
- **Coverage is explicit.** What wasn't covered is named in the review. Nothing is dropped silently.
- **Same permissions as everywhere.** Parts are ordinary runs: they only propose.

## Planned

The full work organizer is designed but not built: a plan by concern made by the model instead of by directory, plans that wait for an ack above 10 parts, follow-up rounds for open questions, merging in levels, and other kinds of work, such as explorations across many repositories and design discussions between agents in rounds. [The full design](../project/design.md#the-work-organizer) describes it.
