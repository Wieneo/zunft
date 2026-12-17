---
title: Before you go live
description: What to set up and check before Zunft touches real repositories, and a suggested rollout, one agent at a time.
---

:::caution
Zunft has not been tested in production. Start with a test cluster, test repositories and a test GitHub organisation, and read the code before you give it credentials.
:::

## Checklist

**Access**

- [ ] Read-only tokens for the git servers ([Connect repositories](sources.md#git-servers)). With the GitHub App below, no GitHub token is needed for the organisations it's installed on.
- [ ] A GitHub App with the permissions in [Accounts](../concepts/security.md#accounts), installed *with all repositories* on the organisations Zunft should work on (it lists them, [sources](sources.md#the-github-app)).
- [ ] A Jira service account with a personal access token that can browse the projects.
- [ ] One ingress for the UI, the MCP endpoint and the GitHub webhook path, secured by the team. The internal port (8071) is never routed.
- [ ] Branch protection on default branches: human review required, the bot can't approve or merge.

**The cluster**

- [ ] The cluster enforces NetworkPolicies, and `deploy/kind/check-runs.sh` ends with "OK: run pods reach only Zunft" ([Agent runs in Kubernetes](runs-in-kubernetes.md#isolation)).
- [ ] `ZUNFT_SECRET_KEY` is backed up with the database.
- [ ] Postgres has backups.

**The model**

- [ ] Your gateway has no external models configured.
- [ ] Your model handles long chains of tool calls in OpenCode.
- [ ] Mem0's extraction holds up on your own content with your model.

**Before you switch on the web tools and consults**

- [ ] Your security team has read the [egress review](../project/egress-review.md). The bypasses it lists are tests; repeat them by hand in the UI once deployed.
- [ ] Internal names seeded by hand: customers, codenames, internal domains and hostnames ([Internal names](sources.md#internal-names)).
- [ ] Presidio, the judge's model and SearXNG run in the cluster.
- [ ] Security has reviewed how names made of ordinary words are judged in context: run `TestJudgeLive` against your production model, and check the names Zunft marks ordinary.

## A suggested rollout

One agent at a time, each with an exit criterion whose threshold the team sets.

**1. Guidelines and memory.** Write the team's standards down (`AGENTS.md` in each repository). Connect engineers' OpenCode to Zunft's memory, against your model gateway with telemetry off. *Exit:* engineers use it every day, and memory has entries people confirmed.

**2. Knowledge.** Connect the git servers and Jira. Let the Indexer summarise and map the repositories and the Auditor report findings; record why findings are dismissed. *Exit:* the team finds the findings worth reading: the dismissal rate is below the agreed threshold.

**3. QA.** Install the GitHub App on one or two pilot repositories. QA drafts reviews of pull requests; an engineer acks before anything is posted. *Exit:* the share of comments kept in acked reviews is above the threshold, and the team wants QA on more repositories.

**4. Consults.** Engineers answer agents' generic questions directly, or send a checked and approved question to an external model. *Exit:* security signs off.

**5. Architect and Engineer.** Try the Engineer on about 20 past closed tasks first, then pilot it in one repository; turn on automatic fixes (`ZUNFT_FIX_PARALLEL`) once the team trusts its changes. *Exit:* the share of changes acked and merged with only minor edits is above the threshold.

To try one agent alone, `ZUNFT_RUN_ROLES` limits which agents may start runs.
