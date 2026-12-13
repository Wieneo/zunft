---
title: What may leave
description: The rule for everything outbound, the agents' web tools and their checks, consults to external models, and how it is enforced.
---

**Internal information never leaves the organisation.** Code, names of services, customers and people, logs, configuration, tickets and plans stay inside. Zunft enforces this with the network, with automatic checks, and with people.

The test for everything outbound:

> **Would you publish this under your organisation's name?** As a StackOverflow question, say, or a post on your engineering blog.

Accounts with search providers and model providers belong to the organisation, so nothing sent is anonymous.

## What goes out, and through what

| Channel | Who | What goes out | Controls |
|---|---|---|---|
| [Web tools](#web-tools-for-agents) | Agent runs | Search queries of at most 120 characters; addresses of public pages | Automatic checks, a budget per run, audit |
| [Dependencies](runs.md#dependencies-on-request) | Fetch sandboxes | A command and the dependency files it reads, to package registries | The command and files approved by a person or merged by the team; no code, no credentials |
| [Consults](#consults) | Engineers' laptop agents | A generic question of up to 4,000 characters | Automatic checks, an engineer's approval, a daily limit; sent by the engineer by hand |
| Go version check | The worker | Public module paths, to proxy.golang.org | Well-known hosts only, never `GOPRIVATE` or internal names |

**No Zunft component can reach a model provider.** Your model gateway has no external models configured, and a consult that leaves is sent by a person.

## Web tools for agents

Agents often need public documentation and upstream source: a library's types, the fields of a Kubernetes resource, an error message from a public tool. A repository with only YAML has none of that locally. So every agent gets three web tools from Zunft:

| Tool | What it does |
|---|---|
| `search_web` | A web search, through a self-hosted SearXNG or the Brave Search API |
| `search_code` | Searches public code on Sourcegraph |
| `fetch_page` | Loads one page as text: the main content as Markdown, long pages in parts |

Zunft makes each request itself; the sandbox still has no internet. Crush's own web tools stay off. The tools are on only when Presidio is configured.

**What goes out is checked.** Each query passes these checks, cheapest first, and is refused at the first that fails:

1. **Shape:** at most 120 characters, one line, so no code fits.
2. **No encoded data and plain text:** no base64 or long hex, no invisible characters, no letters from mixed scripts.
3. **No secrets:** gitleaks' rules.
4. **No internal names:** repositories and their organisations, git hosts, services and registries from the catalog, Zunft's users, email domains, Jira projects and issue keys, and names engineers add (codenames, customers, hosts). Case, punctuation and spacing don't hide them. A name made only of ordinary words (Ledger, Payments) passes when written as plain words; the judge is told it's also an internal name.
5. **No internal code:** any 13 consecutive words from a repository's default branch.
6. **No personal data:** Presidio, by pattern (email addresses, phone numbers, IPs, IBANs, card numbers).
7. **Publishable:** your model applies the publish test. It fails closed: no answer means no request.

A refused query comes back with the reason, so the agent can rephrase it generically: *"gardener Shoot spec.provider.workers maxSurge"* passes, *"billing-api ExternalSecret"* doesn't. There is no human approval per query: that would make the tools useless, and the checks are deemed enough for short search terms.

**Where it goes is limited.** An agent can't make up addresses. `fetch_page` loads only results of the run's own searches, addresses in the repository (reported before the agent starts), addresses in the task, and links on a fetched page to the same host. On documentation hosts (`ZUNFT_WEB_DOC_HOSTS`: GitHub, pkg.go.dev, kubernetes.io, …) it may build addresses itself, after the checks above. Every request goes over HTTPS, never to a model provider and never to an internal address, and in a cluster also through an egress proxy (`ZUNFT_EGRESS_PROXY`).

**What comes in** is marked as untrusted data. As always, the agent holds no credentials that can write.

**Limits and record:** each run has a budget of 30 requests, refused ones included (`ZUNFT_WEB_BUDGET`). Every query and address is in the run's transcript and the audit log.

**The accepted risk.** A query may contain something internal the checks don't recognise, such as a service name too new for the catalog; it would reach the search provider, a third party, not an attacker. An agent hijacked by a malicious page could leak a few bits at a time through which result it opens next. The budget keeps this very small, not zero. This is a deliberate exception to the absolute rule, for short search terms and public documentation only.

## Consults

A consult is how an agent gets a generic answer from outside: it can't reach external models itself. Engineers don't need consults for their own questions; they ask generic questions from their own seat, within the rules here.

| Allowed | Never |
|---|---|
| Generic problems using public technology | Internal code, even with names changed |
| Scale in rough orders of magnitude ("~5k requests/s") | Internal names: services, repositories, hosts, projects, customers, people, codenames |
| Small made-up examples written for the question | Logs, metrics, data, configuration, ticket text |
| Questions about public libraries and APIs | Internal architecture, roadmap and business context |

- ✅ *"We're building a per-tenant rate limiter in Go for an HTTP API, around 5k requests/s, with Redis available. Token bucket or sliding window? Which libraries, which pitfalls?"*
- ❌ *"Our billing-gw service needs rate limiting per customer ID. Here's the handler…"*

```mermaid
flowchart TB
  draft(["An agent drafts a generic question"]) --> checks["Automatic checks"]
  checks -- "fail" --> blocked(["Blocked, with the reasons"])
  checks -- "pass" --> decide{"An engineer"}
  decide -- "answers it" --> answer(["The answer goes back to the agent"])
  decide -- "rejects it" --> rejected(["Rejected"])
  decide -- "approves it" --> send["Sends it to a model by hand,<br/>and pastes the answer back"]
  send --> answer
```

1. **Drafting.** An engineer's laptop agent calls `draft_consult` with the question, written fresh for the outside and never copied from internal text, and why it asks (which stays inside).
2. **Checks.** The same checks as for web queries, with a length of 20 to 4,000 characters. A failed check blocks the draft, with the reasons, so it can be rewritten.
3. **An engineer decides,** in Work › Needs you or on Knowledge › Consults: answer it directly (nothing leaves), edit it (the checks run again), reject it, or approve it. The checks run again at approval.
4. **The approver sends it** from their own seat, to a model of their choice: the UI copies the exact approved text. Subscription credentials may only be used in the provider's own apps, so **Zunft itself never talks to a model provider** and holds no credentials for one.
5. **The answer** is pasted back with the model's name, stored as untrusted input, and returned to the agent through `get_consult`.

At most `ZUNFT_CONSULT_DAILY_LIMIT` (20) consults are approved in 24 hours, and Knowledge › Consults shows how many left. Drafts, checks, approvals with their exact text, answers and rejections go into the audit log. Consults drafted by agent runs, and runs continuing with the answer, are planned.

**Aggregation.** Questions that are harmless one at a time can, together, sketch a roadmap. Hence the daily limit, visible volume, no business context in questions, and a periodic review by security of everything sent.

## How it's enforced

- **Network:** no Zunft component can reach a model provider. Only the worker reaches GitHub (which already hosts the code). Runs reach only Zunft; the web tools go out from the server, through an egress proxy in a cluster.
- **Every tool that reaches the internet is egress:** search, page fetches, package registries. Agents reach none of them directly.
- **Laptops:** OpenCode and Crush run against Zunft's model endpoint or your internal model gateway only, with session sharing and telemetry off.

For the security team: [the egress review](../project/egress-review.md) lists every check, the bypasses tried and the residual risks.
