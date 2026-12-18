---
title: Connect repositories and Jira
description: Add GitHub organisations, GitLab groups and single repositories, set up the GitHub App for pull requests and reviews, and connect Jira Data Center.
---

Zunft reads everything with read-only credentials. The only credential that can write is the GitHub App's, and only the outbox uses it, after an ack.

## Git servers

In **Settings → Sources**, add a GitHub organisation (github.com or GitHub Enterprise) or a group on a GitLab, with a read-only token:

- **GitHub:** a fine-grained token with read access to the repositories' *Contents* and *Metadata* — or no token at all when the [GitHub App](#the-github-app) is installed on the organisation: Zunft lists it through the App (D128).
- **GitLab:** a group access token with `read_api` and `read_repository`. Subgroups are included.

Zunft checks that it can list the repositories before it stores a source (where the App covers it, the worker lists the source when it gets to it, and the source shows the result). The token is encrypted with `ZUNFT_SECRET_KEY` and never shown again. Runs never see it: they clone through the [git proxy](../concepts/runs.md#the-read-only-git-proxy).

Every 15 minutes, and when a source is added or changed, the worker keeps Zunft's repositories in step with the server:

- new repositories are added and fetched, with their default branch;
- renamed and moved ones keep their identity and follow;
- archived, deleted or empty ones, and ones left out by the source's *only* and *not* path patterns (e.g. `payments/*`), are archived in Zunft: kept with their cases and runs, no longer fetched. They come back if they reappear.

Two servers can have a repository at the same path; the second one's name gets its server in front (`gitlab.example.com/payments/api`). Removing a source archives its repositories.

What happens next is automatic: the [Indexer](../concepts/agents.md#indexer) summarises each repository, at the model's lowest priority, then the [Auditor](../concepts/agents.md#auditor) audits it. Hundreds of repositories take a night or two the first time.

## A single repository

For a repository that isn't on a git server you've added, use **Add a repository by hand** in Settings → Sources: a name, an https remote, and a token for a private one (stored encrypted, only a hint shown later). On a laptop with `ZUNFT_ALLOW_LOCAL_REPOS=true` (set in `deploy/dev.env`), the remote can be an absolute path to a local repository.

Zunft authenticates to each repository with that repository's own credential; there is no global git token. The outbox pushes acked `zunft/` branches with the same credential, so it needs write access where Zunft should push.

## The GitHub App

With the App, Zunft pushes its changes and hands you their pull requests to open, reviews your team's pull requests as they open, and sees CI results on the pull requests of its changes. Without it, reviews are started in Zunft, stay there (ready to copy as Markdown), and changes are pushed as branches with the repository's own token.

1. **Create a GitHub App** in your organisation's settings:
   - **Repository permissions:** Contents and Pull requests: read and write; Metadata, Checks, Commit statuses and Actions: read.
   - **Organisation permissions:** Members: read.
   - **Webhook:** URL `https://<your Zunft>/webhooks/github`, a long random secret, and the events *Pull request*, *Pull request review*, *Push*, *Check run*, *Check suite*, *Status* and *Workflow run*.
   - No *Workflows* permission, so Zunft can't change CI workflow files.
2. **Generate a private key** for the App, and install it on the repositories Zunft should work on.
3. **Give Zunft the App,** in the Helm values:

   ```yaml
   github:
     appID: "123456"
     url: https://github.com          # or your GitHub Enterprise server
     existingSecret: zunft-github     # keys: private-key.pem, webhook-secret
   ```

   Or set `github.privateKey` and `github.webhookSecret` and the chart creates the Secret. Only the worker mounts the key; only the server gets the webhook secret.

### Who opens the pull request

After the ack, Zunft pushes the branch as the App's bot and opens nothing. The case shows a decision, **Open the pull request**: it leads to GitHub's form, filled in with the task's title, what the Engineer did and who acked the push. Whoever submits it is the pull request's author, and Zunft links it to the task when GitHub tells of it. CI failures on it reach the Engineer as before.

The reason is your review rule. GitHub's required approvals and Prow's `/lgtm` both count the author out, so a change needs a second person. If the bot were the author, the engineer who asked for the change and acked it would be just another reviewer and could approve it alone.

Teams without such a rule can let the App open a draft pull request itself, as it did before:

```yaml
github:
  pullAuthor: app   # default: person
```

### Which CI Zunft sees

GitHub has two kinds of checks on a commit, and Zunft reads both on the pull requests of its changes: **check runs**, which GitHub Actions and other Apps report, and **commit statuses**, which CI systems outside GitHub report (Jenkins, Prow and others). When one fails on the commit Zunft pushed, the task shows it and the Engineer tries a fix.

- For a failed GitHub Actions job the Engineer reads the end of its log. A commit status has only its name, one line and a link to the CI system's own page, so the Engineer finds out what the check runs and runs it in its sandbox.
- Zunft keeps looking at the checks of a pull request's head commit for as long as it is open: every 3 minutes while they change, every 15 minutes after a quiet hour, hourly after a quiet day, and at once when GitHub reports that a check finished. What it finds replaces what the task showed. A check that is run again and passes takes its failure off the task; one that fails late is added.
- Nothing waits for a commit status that is pending, since one can stay so for as long as it waits for people, like a merge bot's that waits for a review. A failure counts at once, and while nothing failed the task says which statuses it waits for. Check runs are waited for: they end.
- When a failure is gone because its check was run again, the Engineer's fix for it is stopped if its run hasn't ended. A fix that is finished stays, marked, for you to ack or reject: Zunft doesn't push it on its own, and its comment on the pull request says that the fix waits and why.

The *Status* event tells Zunft of a finished commit status at once. An App without it, created before Zunft read commit statuses, still sees them at its next look; add the event in the App's settings under *Permissions & events* to make that quicker. The permission was asked for from the start.

The App needs the [ingress](deploy.md#install) to route `/webhooks/github` to Zunft. Every delivery is checked against the secret; unsigned requests are refused. What the App does is described under [The agents](../concepts/agents.md#qa) and [Cases and Work](../concepts/cases-and-work.md#decisions).

**The App also lists the repositories.** Where the App is installed on a GitHub organisation, Zunft lists that organisation's repositories through the App (D128): add the organisation as a source and leave the token empty. Settings › Sources shows the App — which organisations it's installed on, how many repositories it sees there, and when it last looked — and marks the sources it lists. Install the App with *All repositories* on an organisation so new repositories are discovered on their own; with *Only select repositories*, exactly those are listed. A token is only needed for a GitHub organisation the App isn't installed on.

## Jira Data Center

In **Knowledge → Jira**, connect a project: the server, the project's key and a personal access token of a service account that can browse it. Zunft checks that the token can read the project and search its issues before it stores it, encrypted. Nothing is written to Jira.

- **Polling:** every 5 minutes the worker asks for the issues updated since the newest it has seen, relative to Jira's own clock. Once a day it lists all of them and drops the deleted or moved ones. Jira webhooks aren't needed.
- **Read issues finished since:** a date, by default a year back. Every issue finished since then is read once by your model, which proposes what's worth keeping as team memory, for engineers to confirm in Work › To confirm. An earlier date reads older issues too.

What Zunft keeps and how agents use it: [Jira](../concepts/knowledge.md#jira). For development, `ZUNFT_FAKE_JIRA=true` (set in `deploy/dev.env`) serves a fake Jira with a made-up project `PAY` at `http://localhost:8071/fake-jira`, any token.

## Internal names

Zunft refuses web queries and consults that contain internal names. It derives most of them: repositories and their organisations, git hosts, services and registries from the catalog, every user's name, email domains, and connected Jira projects with their components and issue keys.

What it can't derive, add by hand in **Settings → Internal names** before you switch on the web tools: **customers, codenames, internal domains and hostnames** that appear only in configuration. Names made of ordinary words (Ledger, Payments) are judged in context when written as plain words; mark one *distinctive* to refuse it in any spelling. See [What may leave](../concepts/egress.md#web-tools-for-agents).
