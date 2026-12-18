---
title: What may leave
description: The rule for everything outbound, the agents' web tools and their checks, and how it is enforced.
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
| Go version check | The worker | Public module paths, to proxy.golang.org | Well-known hosts only, never `GOPRIVATE` or internal names |

**No Zunft component can reach a model provider.** Your model gateway has no external models configured.

## Web tools for agents

Agents often need public documentation and upstream source: a library's types, the fields of a Kubernetes resource, an error message from a public tool. A repository with only YAML has none of that locally. So every agent gets three web tools from Zunft:

| Tool | What it does |
|---|---|
| `search_web` | A web search, through a self-hosted SearXNG or the Brave Search API |
| `search_code` | Searches public code on Sourcegraph |
| `fetch_page` | Loads one page as text: the main content as Markdown, long pages in parts |

Zunft makes each request itself; the sandbox still has no internet. OpenCode's own web tools stay off. The tools are on only when Presidio is configured.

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

## How it's enforced

- **Network:** no Zunft component can reach a model provider. Only the worker reaches GitHub (which already hosts the code). Runs reach only Zunft; the web tools go out from the server, through an egress proxy in a cluster.
- **Every tool that reaches the internet is egress:** search, page fetches, package registries. Agents reach none of them directly.
- **Laptops:** OpenCode runs against Zunft's model endpoint or your internal model gateway only, with session sharing and telemetry off.

For the security team: [the egress review](../project/egress-review.md) lists every check, the bypasses tried and the residual risks.
