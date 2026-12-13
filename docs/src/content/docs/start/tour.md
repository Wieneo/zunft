---
title: A 30-minute tour
description: Memory, OpenCode on your laptop through Zunft, a QA review, an Engineer task, the chat, the web tools and Jira, step by step on your laptop.
---

A walkthrough of what works today, in about 30 minutes. You play two engineers, Lena and Jonas, share something the team should know, let OpenCode use the team's memory through Zunft, let Zunft's agents review a change and implement a task, and ask the chat about the code. Everything runs on your laptop, and nothing leaves it; only the model can run elsewhere, on a machine of your own.

You need Go 1.27, Node, Docker and Ollama, on the laptop or on a machine with a GPU. Steps 6 to 8 also need [OpenCode](https://opencode.ai) or [Crush](https://github.com/charmbracelet/crush); the agents in steps 9 to 12 bring their own, in the run image. If you only want to watch agents at work, the [quickstart](quickstart.md) is shorter.

## 1. Start Zunft

Zunft's memory runs on Mem0, which needs a model. On a laptop, that's Ollama with two small models (about 4.5 GB):

```sh
brew install ollama
brew services start ollama
ollama pull qwen3.5:4b            # extracts facts, and answers in OpenCode and the chat
ollama pull qwen3-embedding:0.6b  # embeddings for search
```

:::tip[Ollama on a machine with a GPU?]
Pull the two models there instead, and before you start Zunft, copy `deploy/dev.local.env.example` to `deploy/dev.local.env` and set the host in it ([Ollama on another machine](../guides/model.md#ollama-on-another-machine)). Zunft's model calls then go there; OpenCode and Crush reach the model through Zunft as before.
:::

Then start Zunft:

```sh
make dev-services   # Postgres, Keycloak, Mem0, Presidio and SearXNG in Docker (the first run builds Mem0 and pulls about 1.2 GB)
make dev-api        # terminal 1: server and worker on :8070
make dev-web        # terminal 2: the UI on http://localhost:5175
```

Open http://localhost:5175 and log in as `lena` with the password `password`.

## 2. Remember something for yourself

Open **Knowledge → Team memory**. On the *Personal* tab, under *Add to personal memory*, enter

> billing-api's integration tests need the ledger stub running (make stub-ledger)

and click **Add**. A personal entry is usable right away, and only Lena sees it. What you type in Zunft is stored as you wrote it.

## 3. Share it with the team

Click **Share…** on the entry, keep *Team* and click **Propose**. **Work › To confirm** now shows the entry with *You proposed it, so a second engineer confirms it.* Nobody confirms their own entry (D52).

## 4. Confirm it as Jonas

Open a private browser window (it has its own login), go to http://localhost:5175 and log in as `jonas`. Open **Work › To confirm**, then the entry, and click **Keep in memory**.

Under **Knowledge → Team memory → Team** the entry now reads *Confirmed by Jonas Weber · expires …*. Agents and tools use it from now on. It expires unless someone confirms it again.

## 5. Create a token for OpenCode

Back as Lena: on the **Team memory** page, click **Connect OpenCode or Crush** (or the avatar at the top right, then **Your tokens**). Name it *OpenCode on my laptop* and click **Create token**. Copy the token; it's shown only once, together with the configuration for OpenCode and Crush.

```sh
export ZUNFT_TOKEN=zft_…
```

To check that Zunft accepts it (lists the models `zunft` and `qwen3.5:4b`; an error means wrong, expired or revoked):

```sh
curl -s http://localhost:5175/v1/models -H "Authorization: Bearer $ZUNFT_TOKEN"
```

## 6. Let OpenCode search the memory

Install [OpenCode](https://opencode.ai/docs/). Make an empty folder for the test and put this `opencode.json` in it. It points OpenCode's model at Zunft's model endpoint, as the token dialog showed under **With the model**, with the context window of the laptop setup:

```json
{
  "$schema": "https://opencode.ai/config.json",
  "share": "disabled",
  "providers": {
    "zunft": {
      "name": "Zunft",
      "package": "@opencode/ai/providers/openai-compatible",
      "settings": {
        "baseURL": "http://localhost:5175/v1",
        "apiKey": "{env:ZUNFT_TOKEN}"
      },
      "models": {
        "zunft": {
          "modelID": "zunft",
          "name": "Zunft",
          "capabilities": { "tools": true },
          "compatibility": { "reasoningField": "reasoning_content" },
          "body": { "reasoning_effort": "none" },
          "limit": { "context": 32768, "output": 4096 }
        }
      }
    }
  },
  "model": "zunft/zunft"
}
```

In that folder, with `ZUNFT_TOKEN` set:

```sh
opencode run "What do you know about the integration tests of billing-api? Answer in one sentence."
```

After a few seconds to a minute (the first run loads the model), it answers that the tests need the ledger stub and `make stub-ledger`. Above the answer, a line like this says what Zunft did for it:

```
> Zunft searched the team's memory for “billing-api integration tests”. (ref z…)
```

The model `zunft` is the local model with Zunft's tools in reach. The model called `zunft_search_memory`, Zunft ran it as Lena and handed the model the result; OpenCode only saw the answer. The search goes by meaning, so "how do I run billing's tests" finds the entry too. Plain `opencode` starts the interactive session, where you can ask the same and follow up.

:::note
The OpenCode configuration follows OpenCode's current schema and hasn't been run against Zunft yet. The Crush one below has (Crush v0.105).
:::

**With Crush instead:** install it (`brew install charmbracelet/tap/crush`), put this `crush.json` in the folder, and use `crush run "…"` in place of `opencode run "…"` here and in step 7:

```json
{
  "$schema": "https://charm.land/crush.json",
  "options": { "disable_metrics": true },
  "providers": {
    "zunft": {
      "name": "Zunft",
      "type": "openai-compat",
      "base_url": "http://localhost:5175/v1",
      "api_key": "$ZUNFT_TOKEN",
      "extra_body": { "reasoning_effort": "none" },
      "models": [
        { "id": "zunft", "name": "Zunft", "context_window": 32768, "default_max_tokens": 4096 }
      ]
    }
  },
  "models": {
    "large": { "model": "zunft", "provider": "zunft" },
    "small": { "model": "zunft", "provider": "zunft" }
  }
}
```

To keep your tool's model on Ollama and give it Zunft's tools as an MCP server instead, use the configuration under **Tools only (MCP)** ([Connect your laptop](../guides/laptop.md#2b-tools-only-zunft-as-an-mcp-server)).

## 7. Let OpenCode propose something

```sh
opencode run "Propose this to Zunft's team memory: billing-api is never deployed on Fridays, and its staging database is reset every Sunday night."
```

This takes longer, up to two minutes on a laptop: Mem0 has the model extract the facts from what the model proposes. It may split the text into several entries, or rephrase it.

As Jonas, **Work › To confirm** shows what Mem0 extracted, proposed by Lena, with the source *Zunft's model endpoint*. Confirm or reject it. Until someone confirms it, no agent or tool relies on it.

## 8. Revoke the token

As Lena, click **Revoke** next to the token. Zunft refuses it from then on: the check from step 5 answers with an error, and OpenCode gets no model.

## 9. Let QA review a change

Now an agent works on its own. You need a git repository on your laptop with a change on a branch, e.g. a feature branch off `main`, and the image agent runs execute in:

```sh
make runner-image   # Crush, git, Go, Python and language servers; a few minutes the first time
```

1. Open **Settings** (the gear at the top right) → **Sources** and add the repository: a name, and as remote the absolute path to the repository (e.g. `/Users/you/src/billing-api`). On a laptop, Zunft reads local repositories; in a cluster only https remotes are allowed.
2. Click **New case**, choose **A review of a branch**, pick the repository, give it a title, and set base (`main`) and the branch to review.
3. QA starts at once. The case's page updates by itself; the review is a section of it, and each of its runs opens the run's page, which shows each step live: what the agent was told, the commands it ran, and its calls to Zunft's tools.
4. After a minute or two, the drafted review appears: a verdict, a summary, comments by file and line, and missing tests. **Copy as Markdown** for posting it by hand. For a pull request on GitHub, QA's review waits in **Work › Needs you** and the GitHub App posts it after an ack ([QA](../concepts/agents.md#qa)).

What happens underneath: Zunft starts a container from that image, on a Docker network without internet. Its only way out is a gateway to Zunft's internal port. In it, `zunft run` clones the repository through Zunft's read-only git proxy and runs Crush with Zunft as its only model provider and MCP server. Crush's web tools are off, and for QA its file-editing tools too. The run's token works only while the run is active; afterwards the container is removed.

With the small local model, reviews are hit and miss: it sometimes calls Crush's tools wrongly. Zunft is designed for a larger model, such as a 27B Qwen.

Or, without the UI, `make e2e` runs the same QA review headlessly: it logs in as Lena, creates a throwaway repository with a change on a branch, starts the review and prints the drafted verdict and comments once the run finishes. It exercises the whole path — model proxy, Zunft's tools and the run lifecycle — so it is a quick way to verify an image or config change end to end. To review your own repository instead, pass `--repo <path>` with `--base` and `--head` (see `python3 scripts/e2e.py --help`). The dev setup runs one agent run at a time on a laptop.

`make e2e SCENARIO=…` drives the other flows the same way, against throwaway repositories, and acks for you where a person would: `engineer` (a change to a service and the repository that deploys it: the Architect's plan, the Engineer on its tasks, QA before each ack, the push to both), `architect` (the same path, looked at for the plan: its evidence and one task per repository), `finding` (an audit of a repository with a planted flaw, a case from the finding fixed and merged, and the Auditor checking it again before the case ends), or `all`. Each prints what happens in its case as it goes; with the small local model they take from minutes to an hour, and the model doesn't always manage.

## 10. Let the Engineer work on a task

1. Click **New case**, pick the repository the change starts in and describe what should change. **Open the case** opens it; nobody picks an agent. The Architect plans it first (D112): it reads the repository and the ones related to it, and writes one task for each repository that changes. When Zunft finds every line the plan quotes, the Engineer starts on the tasks at once; otherwise the plan waits for you in **Work › Needs you**, to approve or send back.
2. The case's page updates by itself; the task is a section of it, and each of its runs opens the run's page, which shows each step live. The Engineer works on its own branch `zunft/<task>-…`, commits as the bot, and submits a summary. If the task is unclear, it asks a question instead.
3. The runner then commits anything the agent left uncommitted and uploads the new commits. Zunft checks them: they build on the starting commit and contain no secrets.
4. The change set shows the summary, the checks and the diff. To try it, download the bundle and fetch it into your clone, e.g. `git fetch cs-1cc02f02.bundle zunft/…:zunft/…`.

5. Once the checks pass, **Work › Needs you** shows *Ack the push to …* inside the case, with the same summary, checks and diff. Click **Ack and push**: Zunft pushes the branch to the repository, as the bot. In your repository, `git branch --list 'zunft/*'` shows it, and your CI checks it like any other branch. **Reject…** asks for a reason instead, which stays with the item.

The run itself can't push: its token only reads. Zunft pushes after an ack, only `zunft/` branches, and the task shows who acked it.

## 11. Ask the chat

Open **Chat** in the top bar and ask about the repository from step 9, e.g. *What does this repository do, and where are its tests?*, or across all of them, e.g. *Which of our repositories use a database?*

1. While the model works, one line says what goes on, and under it a log shows its thoughts and Zunft's lookups in the order they happen: the summary it reads, the files it lists and opens, the searches. The log folds to one line once the answer is being written; click it to open it again.
2. Under the answer, a mark says what it rests on: **With sources** lists what Zunft looked up, as links; **From the model alone, not checked** means nothing was. Files the answer names that Zunft never showed the model are listed in orange.
3. Agree with the model on a change ("add a test for the empty case, please suggest it as a case"). It suggests a case, which shows as a card under its answer; **Open this case…** opens **New case** filled in. Nothing starts until you open it.

The chat only reads, and its chats are Lena's alone. On a laptop the chat lets the model think, so answers take longer than in OpenCode with `reasoning_effort: none` (set `ZUNFT_CHAT_REASONING_EFFORT=none` before `make dev-api` to turn it off).

## 12. Watch the web tools

Agents in runs can search the web (`search_web`), search public code on Sourcegraph (`search_code`) and load pages as text (`fetch_page`). Zunft checks every query before it leaves: no secrets, no internal names, no personal data, and the local model judges whether it could be published under your organisation's name.

1. In **Settings → Internal names**, add a codename, e.g. *Project Falcon*. Zunft already knows the repositories, your colleagues' names and email domains (under *Known to Zunft*).
2. Give the Engineer a task that needs documentation the repository doesn't have, e.g. *Add a doc comment to Median that links the Go documentation of sort.Float64s*.
3. In the run's transcript, the agent's web calls appear as `zunft · search_web` and `zunft · fetch_page`; a refused query shows which check refused it. **Settings → Audit log** lists every query and address.

On a laptop, the web search runs on SearXNG with DuckDuckGo, which answers automated queries with a CAPTCHA after a few dozen; then `search_web` finds nothing for a while. If that happens too often in production, the Brave Search API is built in as the alternative (D70).

## 13. Connect Jira

`deploy/dev.env` starts a fake Jira Data Center with a made-up project, *Payments* (`PAY`), with issues about billing-api and ledger-api.

1. In **Knowledge → Jira**, connect a project: server `http://localhost:8071/fake-jira`, key `PAY`, any token; leave *Read issues finished since* a year back, which reads all of them.
2. The worker reads its 19 issues within seconds. Search them, e.g. *double postings*, and open one to see it as agents read it.
3. Agents find them with `search_jira` and `get_jira_issue`, in runs, in OpenCode on your laptop and in the chat. `PAY-101` in a web search is now refused as an internal name.
4. Within 5 minutes the local model reads the finished issues and proposes what's worth keeping. The facts wait in **Work › To confirm**, each with its issue as the source; confirm them as Jonas. With `qwen3.5:4b` this takes a few minutes, and the facts are rougher than with a larger model.
5. Ask OpenCode for a briefing on an issue: `get_briefing` with ticket `PAY-117`.

## Look around

- **Settings → Audit log** lists every step above: who proposed, confirmed or shared what, and which tokens were created and revoked.
- **Work** shows what waits for you inside each case, what each agent is doing right now, every open case by stage, and what ended this week.
- **Chat** keeps Lena's chats, the one asked in last first.
- **Guild → Model capacity** shows how many model calls Zunft allows at once, and every call Mem0, the agents, OpenCode and the chat made through Zunft's model proxy: how long it waited, how long it took, and how many tokens it used. People's calls are grouped as *People's harnesses* and *People's chats*, never by name.
- **Guild → Runs** lists every agent run, with its status, duration and tokens, and each run's transcript.

## Start over

```sh
make reset-db   # deletes all local Zunft data
```

Then restart `make dev-api`; it sets up the empty database again. Mem0 is restarted with an empty memory; Keycloak's users stay.

When you're done for the day, stop `make dev-api` and `make dev-web`, then run `make dev-stop`: it stops the services in Docker and keeps all data, and `make dev-services` starts them again.

To start over with something for Zunft to work on, stop `make dev-api` and run `make dev-fresh` in its place. It empties the database, starts the API and, once it's up, adds two upstream repositories as Lena, each pinned to a commit: [podinfo](https://github.com/stefanprodan/podinfo), a small Go web service, at a release with four problems upstream fixed later (listed in `scripts/examples.py`, with upstream's fixes to compare the Auditor's findings and the Fixer's work with), and [Flux's kustomize-helm example](https://github.com/fluxcd/flux2-kustomize-helm-example), which deploys it. Nothing else is set up: within minutes the Indexer summarises them, then the Auditor audits them and the Engineer takes on what it finds. The first run clones them from GitHub. Zunft's remotes are fresh copies in your cache directory (`zunft/examples`), so what it pushes stays on your laptop.

## Good to know

- `qwen3.5:4b` is enough to test the flows, not to judge answer quality or how well Mem0 extracts facts. A larger model on [another machine](../guides/model.md#ollama-on-another-machine) shows more. In production, Zunft's model proxy calls your internal model gateway, and your OpenCode or Crush reaches the model through Zunft.
- OpenCode's `model` and Crush's `models` block pin the tool to Zunft, so it never falls back to an external provider.
- `reasoning_effort: none` (OpenCode's `body`, Crush's `extra_body`) turns off the model's thinking; through Zunft it reaches the model unchanged. With thinking on, the 4B model is several times slower.
- Without Ollama, `ZUNFT_LLM_URL=fake make dev-api` runs Zunft on a scripted fake model: memory works (stored as written), OpenCode, Crush and the chat get scripted answers. Run `make reset-db` when switching between the fake and a real model, since their embeddings don't mix.
