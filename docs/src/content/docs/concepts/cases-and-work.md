---
title: Cases and Work
description: How work flows through Zunft, from what starts it to done, and where people decide.
---

All agent work in Zunft belongs to a **case**: one piece of work from what started it to done, across agents and repositories. Everything a case waits for from a person shows up in one place, **Work**.

## What starts a case

| Case | Started by |
|---|---|
| **Change** | **New case** in the top bar: a repository and what should change. Or a finding someone takes on. Or Zunft itself, when the model is idle and an open finding nobody took on qualifies for an [automatic fix](agents.md#engineer). |
| **Review** | A person's pull request on GitHub, when it's opened, reopened or marked ready for review. Or **New case → A review of a branch**, for a repository without the GitHub App. |

Nobody picks an agent: a change always starts with the Architect's plan, and a review with QA.

## How a change goes

```mermaid
flowchart TB
  start(["New case · a finding taken on · an automatic fix"]) --> design["<b>Design</b><br/>The Architect plans: options, evidence, one task per repository"]
  design --> impl["<b>Implement</b><br/>The Engineer works on each task in a sandbox"]
  impl --> review["<b>Review</b><br/>QA reviews the case's changes together"]
  review -- "asks for changes" --> impl
  review --> ship["<b>Ship</b><br/>You ack; Zunft pushes; you open the pull request; it's merged"]
  ship -- "CI fails, or the branch can't be merged" --> impl
  ship -- "a finding's case" --> verify["<b>Verify</b><br/>The Auditor checks the finding again"]
```

These are the five lanes of Work's **Pipeline**, and the stage rail on each case's page:

1. **Design.** The [Architect](agents.md#architect) reads the repository and the ones related to it, and writes a plan: one option, or up to three where there's a real choice, each with the places in the code it rests on, and one task for each repository that changes. Zunft looks for every quote in the plan in its file. When it finds them all, the tasks start at once; when it misses one, the plan waits for an engineer to approve it or ask for changes.
2. **Implement.** The [Engineer](agents.md#engineer) works on each task in a sandbox, on its own branch, and hands in the new commits as a **change set**. Zunft checks them: they build on the commit the run started from, contain only the run's branch, and add no secrets. If the task is unclear, the Engineer asks a question instead and keeps its commits.
3. **Review.** Once every task of the case is implemented, [QA](agents.md#qa) reviews the changes. When QA asks for changes, a new Engineer run revises the change with QA's review in its briefing, at most twice.
4. **Ship.** The change waits for an engineer's ack, with QA's review beside it. The ack pushes a `zunft/` branch. Where the GitHub App is installed, the case then asks for its pull request: a person opens it, from a form Zunft fills in, and is its author, so your team's review rules ask someone else to review the change ([why](../guides/sources.md#who-opens-the-pull-request)). A task counts as shipped once its change is on the default branch: the pull request was merged, or Zunft sees the commit there, or a person says it was merged.
5. **Verify.** For a case that started from a finding, a narrow Auditor run checks that one finding again on the default branch. When it's gone, the finding is resolved and the case ends. When it still holds, the case waits for a person.

A review of a pull request has two stages: QA reviews it, then an engineer acks posting the review.

**Going back.** A task moves back only when the Engineer is started on it again, and its card says what for: QA asked for changes, CI failed on its pull request, its branch can't be merged any more, an answer or a decision on dependencies came, an engineer gave input on it, someone else pushed to its branch, or an engineer started it again. The new change then makes the same trip: Implement, Review, Ship. While a pushed change is fixed, the case's other tasks don't wait for it.

**Your input.** Once the Engineer has started on a task, you can send it back at any time: open the task on the case's page, write what should be different, and click **Send back**. What happens then:

- A run that is working on the task is stopped, the Engineer's or QA's. A push of its change that waits for an ack is taken back.
- What the task's runs asked to fetch and nobody decided yet is cancelled, so the task doesn't wait for a decision on dependencies of work it no longer does. The new run asks for what it needs.
- A new run goes on from the task's commits, with your text. Before the push, those are the commits Zunft keeps. Once the change is pushed, the run starts from the head of its branch (the pull request's, if one is open), and its change goes on top of that commit only: Zunft doesn't push over what someone else pushed since.
- The change it hands in is checked, reviewed by QA and waits for an ack like any other. QA's count of rounds starts again.
- More input while that run works stops it too, and the next run is told both.
- Where the Engineer asks a question, your input is the answer.

Input is refused while Zunft checks a change the Engineer just handed in, while a push is being carried out, and once the change is merged or its pull request is closed: what should change then is a new case. A run on your input that fails is tried again on that input.

**When someone else pushes to the branch.** A change your input asked for on a pushed branch waits for QA and your ack, and a colleague may push to the branch meanwhile. Zunft never pushes over their commit, and you don't have to ack to find that out: once a minute it looks where the branch of each push that waits for an ack is, and takes back the push of one that moved, with that as its reason. The change isn't lost:

- The Engineer starts on its own and puts the change on top of what is on the branch now. The commits that couldn't be pushed are replayed onto the branch's new head; where one doesn't apply, the Engineer resolves it.
- The result is checked, reviewed by QA and waits for your ack, and is pushed onto that head only.
- If you send the task back instead, that run does the same first, then what you ask for.

This costs one more run and one more trip through QA, and that run starts before you have looked at the change. A fix for failing checks whose branch moved is taken back and left at that: once someone else pushed, the checks of their commit count, and the task stands where its pull request stands. A colleague's push in the minute between the look and your ack is caught at the push itself, which fails and says so; what follows is the same.

**Starting a task again.** *Run the Engineer again* makes the Engineer do the task from its base, not from the branch: the old attempt is thrown away. Once the change is pushed, the new one replaces the branch after your ack, but only what Zunft pushed there. If someone else pushed to the branch since, the push is taken back, or fails if you acked it in that minute, and their commit stays. A redo can't be put on top of the old attempt, so nothing happens on its own then: send the task back, and the Engineer goes on from the branch as it is, with their commit and without the redo. To keep what is on the branch and change it, *Send back* is the way from the start.

A case is done once everything in it shipped or was decided, and opens again when something new starts in it. An engineer can also close a case, with a reason. A case with a decision waiting is never done: it waits for you, whatever else goes on in it.

## Decisions

Everything that waits for a person is a decision inside its case. Each shows exactly what will happen: the diff, the review's text, the plan. Some can be edited before the ack.

| Decision | What it's about | What deciding does |
|---|---|---|
| **Approve a design** | A plan where Zunft didn't find every quote, or one an engineer asked to change | Its tasks start, the Engineer on each; or a new Architect run revises it |
| **Ack a push** | A change that passed Zunft's checks and QA | Zunft pushes the branch |
| **Open a pull request** | A change Zunft pushed to a repository on GitHub | GitHub's form opens, filled in with the task and what the Engineer did. You open the pull request and are its author; Zunft links it to the task |
| **Ack a fix for failing checks** | The Engineer's fix for CI that failed on Zunft's pull request, once Zunft has made its 3 pushes without an ack there (below) | Zunft pushes it onto the same pull request |
| **Post a review** | QA's first review of a person's pull request | Zunft posts it on GitHub as a review that only comments, and keeps it current after new commits (below) |
| **Answer a question** | The Engineer couldn't go on without a decision | A new run continues from its commits, with the answer |
| **Approve dependencies** | A command that installs dependencies, new for the repository or with changed files | A sandbox with internet fetches them, and the task goes on. The decision also settles the repository's other requests it answers ([how](runs.md#dependencies-on-request)) |
| **A finding still holds** | The Auditor still sees a finding after the case's work was merged | Send it back to the Engineer, ask the Auditor to check again, or close the case |

The rules:

- **Any engineer on the team** can decide, including whoever started the case.
- **One ack covers one bundle:** a whole change, or a whole review.
- **Rejecting asks for a short reason,** which stays with the item. For the push of a change you choose what follows: **Send back to the Engineer**, who goes on from the change's commits and does what your reason asks, or **Drop the change**, which ends it.

**After your ack, Zunft keeps the pull request green and mergeable on its own.** You ack a change once. What its pull request needs after that, Zunft pushes without another ack, up to 3 times per pull request:

- **A fix for failing checks,** while a check still fails on the commit Zunft pushed.
- **A rebase,** when the branch can't be merged any more and every commit on it is Zunft's. A rebase replaces the branch's commits, so with someone else's commit on the branch it waits for an ack.

Each such change is checked and reviewed by QA like any other, and is pushed only while the branch is where Zunft left it. Zunft says what it pushed in the comment it keeps on the pull request, which it edits in place: one about the checks, one about the merge. After 3 pushes, fixes and rebases together, the next one waits for an ack again. A fix whose checks pass again since they were run again waits too.

**A fix or a rebase that waits says so on the pull request.** The same comment then says that it waits for an engineer's ack in Zunft, why Zunft didn't push it on its own, and links to the task. Afterwards it says what became of it: pushed, and who acked it; dropped; sent back to the Engineer; or taken back because someone else pushed. Such a push gets no comment of its own. GitHub sends no notification for an edited comment, so this is for whoever opens the pull request; the decision itself is in Work, as always.

**After your ack of a review, Zunft keeps it current.** You ack QA's first review of a person's pull request, edited if you like. When new commits are pushed, QA reviews the pull request again on its own, and Zunft rewrites the review it posted, without another ack:

- While the new review is made, the review on GitHub says so, with the earlier one folded below; for a review in parts it shows how far it is.
- The new review replaces the text in place, so a pull request has one review by Zunft, not one per push. GitHub can't move a review's comments on lines, so the comments of a later review are in its text, each with a link to its line; the first review's comments on lines stay, and GitHub marks those whose lines changed as outdated.
- GitHub tells nobody of an edit. So when the new review has comments or names missing tests, Zunft adds one short comment that links to it, which GitHub notifies people of. It takes away its comment for the commits before, so a pull request carries one at most; a review with nothing to act on leaves none.
- A review is of the commit it started at. Commits pushed while it runs are reviewed after it.
- Without your ack of a first review, nothing is posted: a review of new commits waits like the first, which it replaces.

The price: nobody reads the later reviews before they are on GitHub, and your edits to the first one aren't carried over.

**What GitHub notifies people of.** GitHub notifies the people on a pull request of a new comment, a new review and a push, and of no edit; the mail it sends keeps the text as it was first posted. Zunft goes by that:

| What happens | On GitHub | Who is notified |
| --- | --- | --- |
| Zunft starts on failing checks, or on a branch that can't be merged | One new comment per pull request for each of the two | Everyone on the pull request, once |
| Anything after: the fix waits, was pushed, passes, fails again | That comment is edited | Nobody; a push is notified by GitHub itself |
| QA's first review, after your ack | A new review | Everyone on the pull request |
| QA is reviewing new commits, or couldn't | The review is edited | Nobody |
| QA's review of new commits has something to act on | The review is edited, and one new comment links to it | Everyone on the pull request |
| QA's review of new commits has nothing to act on | The review is edited | Nobody |

So a pull request gets a notification from Zunft when there is something new to read, and none for progress. What waits for your ack is in Work, not in a notification from GitHub.

**What Zunft writes on GitHub looks alike.** Every comment and review starts with a headline that says where things stand, with one emoji. A fix shows a line of its steps, *Fix → Push → CI*, which moves on as Zunft edits the comment, and a review in parts a bar of how far it is. What waits for a person is in a box, the Engineer's summary and an earlier review are folded, and small print says who drafted and acked what. On github.com, a headline that says Zunft is at work right now (fixing, rebasing, reviewing new commits) shows Zunft's mark with a wave running along it in place of the emoji. The picture is a file on Zunft's public documentation site, not on your Zunft, which GitHub couldn't reach; github.com fetches it itself, so no reader's browser asks that site. It is only in text that arrives by an edit, so it is never in a mail, where it would move for good: the first comment about failing checks on a pull request shows the emoji, a later one the mark. On a GitHub Enterprise server the emoji stays.

The price: the reviewer on GitHub is the first person to read those commits, and CI runs them before anyone looked. Nothing merges without the review your repository asks for.

## Work

Work is the first screen in Zunft. At the top, a band shows the agents at work right now. Below it:

| Tab | What's in it |
|---|---|
| **Needs you** | Every decision, as a queue, with the selected case beside it |
| **Stuck** | Open cases whose runs failed, with Retry and Close |
| **New findings** | Problems the Auditor found that no case covers yet: open a case for one, set it aside with *Not now*, or dismiss it with a reason. The Compactor's "handled elsewhere" proposals wait here too |
| **To confirm** | Knowledge that waits for a second engineer: proposed memory entries and unconfirmed links in the catalog |
| **Pipeline** | Every open case, in the lane of its earliest stage with work left. With several tasks, each stage says how many of them are past it |
| **Done this week** | What ended |

Each case also has its own page: the stage rail, its decisions, its tasks and reviews with all their runs, and a timeline from what started it to done. Each run has a page with its transcript, live while it runs.

Three things wait outside cases: consult questions from engineers' laptop agents and [dependency requests](runs.md#dependencies-on-request) of runs that belong to no open case (the Indexer's, an audit), which both wait in *Needs you* on their own, and the knowledge in *To confirm*.

## Related

- [The agents](agents.md): what each agent reads, does and hands in.
- [Agent runs](runs.md): what happens inside a run, and why it can't write.
- [Security](security.md): who may do what.
