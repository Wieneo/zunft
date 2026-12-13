---
title: Connect your laptop
description: Give your OpenCode or Crush the team's memory, every repository's summary and code, briefings and Jira - through Zunft's model endpoint, or as an MCP server.
---

Your own coding agent can use what Zunft knows: the team's memory, every repository's summary and code, the service catalog, briefings for a task, and Jira. There are two ways to connect it, both with a personal token:

| | With the model (recommended) | Tools only, over MCP |
|---|---|---|
| **Your tool's model** | The internal model, through Zunft | Your own model address, as before |
| **Setup** | One provider: an address and a token | An MCP server added to your tool |
| **Zunft's tools** | Zunft runs them for the model, and shows what it looked up | Your tool calls them |
| **Extra** | Reads and searches the code of every repository Zunft knows; knows their names without looking; suggests cases | Consults |

## 1. Create a token

In Zunft, click the avatar at the top right, then **Your tokens**. Name it, choose when it expires (at most a year) and click **Create token**. It's shown once, together with the configuration for OpenCode and Crush, both ways, filled in with your Zunft's address and your model's context window.

Store it as an environment variable, e.g. in your shell profile:

```sh
export ZUNFT_TOKEN=zft_…
```

You can revoke it any time on the same page; Zunft refuses it from then on.

## 2a. With the model

Your tool uses the internal model through Zunft's model endpoint, `/v1`. The model has Zunft's tools in reach, and Zunft runs them: there is no MCP server to add, and everyone's tool is set up the same way.

Replace the address with your Zunft's, plus `/v1`, and the context window with your model's. The token dialog in Zunft fills both in.

**OpenCode** (`opencode.json` in the project, or `~/.config/opencode/opencode.json`):

```json
{
  "$schema": "https://opencode.ai/config.json",
  "share": "disabled",
  "providers": {
    "zunft": {
      "name": "Zunft",
      "package": "@opencode/ai/providers/openai-compatible",
      "settings": {
        "baseURL": "https://zunft.example.com/v1",
        "apiKey": "{env:ZUNFT_TOKEN}"
      },
      "models": {
        "zunft": {
          "modelID": "zunft",
          "name": "Zunft",
          "capabilities": { "tools": true },
          "compatibility": { "reasoningField": "reasoning_content" },
          "limit": { "context": 120000, "output": 8192 }
        }
      }
    }
  },
  "model": "zunft/zunft"
}
```

- `capabilities.tools` lets the model call tools; without it, OpenCode sends none, and Zunft adds none of its own either.
- `compatibility.reasoningField` is where Zunft sends the model's thinking, and the lines that say what Zunft looks up.
- `"share": "disabled"` keeps OpenCode from sharing a session to opencode.ai.

:::note
This follows OpenCode's current configuration (`providers` with `package` and `settings`). Older versions use `provider`, with `npm` and `options` (`baseURL`, `apiKey`) instead. It is written to OpenCode's published schema and hasn't been run against Zunft yet; the Crush configuration has (Crush v0.105).
:::

**Crush** (`crush.json` in the project, or the global config):

```json
{
  "options": { "disable_metrics": true },
  "providers": {
    "zunft": {
      "name": "Zunft",
      "type": "openai-compat",
      "base_url": "https://zunft.example.com/v1",
      "api_key": "$ZUNFT_TOKEN",
      "models": [
        { "id": "zunft", "name": "Zunft", "context_window": 120000, "default_max_tokens": 8192 }
      ]
    }
  },
  "models": {
    "large": { "model": "zunft", "provider": "zunft" },
    "small": { "model": "zunft", "provider": "zunft" }
  }
}
```

The `models` block pins Crush to Zunft, so it never falls back to another provider.

### What happens then

- **The model `zunft` is the internal model with Zunft's tools next to your tool's own,** and with the list of repositories Zunft knows. Zunft tells it that your tool's own tools still do the work on your machine, and that its own only read what the company knows. When the model calls one of Zunft's tools, Zunft runs it and lets the model go on; when it calls a tool that doesn't exist, Zunft tells it the name it likely meant, or lists the tools there are. A call of one of your tool's own tools (read a file, run a command, load a skill) reaches your tool as always.
- **You see what Zunft does.** While one of its tools runs, a line in the model's thinking says so (`Zunft is reading billing-api: internal/retry.go…`), if your tool shows thinking. Afterwards one line in the answer says what was looked up:

  ```
  > Zunft searched the team's memory for “retry”; read billing-api: internal/retry.go. (ref zk3v…)
  ```

  Leave that line in the conversation. Your tool sends it back with the next call, and Zunft uses its reference to give the model back what it looked up, and what it thought meanwhile. Zunft keeps that for 30 days, for you alone.
- **The model gets its thinking back.** A model working through several tool calls needs the thinking that led to them. Crush sends it back as `reasoning_content`, which Ollama doesn't read; Zunft gives it to the model under the name its server reads. With gpt-oss on Ollama, this is the difference between finishing a task and writing a call out as text.
- **A suggested case is yours to open.** When you and the model agree that something should be built, it can suggest a case and give you a link. The link opens **New case** in Zunft, filled in; you open the case, edit it first, or close the dialog. Nothing starts before you do.
- **The internal model under its own name** (`GET /v1/models` lists it) is the same model without Zunft's tools. Calls your tool makes without tools of its own, such as a session's title, also pass through unchanged.
- **Your calls don't wait behind Zunft's agents.** They take no slot at the [model gate](../concepts/model-proxy.md). Zunft records them like every model call: tokens and timings, never their content, and as one group, not per person.
- **If Zunft is down, so is your model.** Keep your gateway as a second provider in your tool if you want a way around.

## 2b. Tools only: Zunft as an MCP server

Your tool keeps its own model address and gets Zunft's tools over MCP, at your Zunft's address plus `/mcp`.

**OpenCode:**

```json
{
  "$schema": "https://opencode.ai/config.json",
  "share": "disabled",
  "mcp": {
    "servers": {
      "zunft": {
        "type": "remote",
        "url": "https://zunft.example.com/mcp",
        "oauth": false,
        "headers": { "Authorization": "Bearer {env:ZUNFT_TOKEN}" }
      }
    }
  }
}
```

`"oauth": false` makes OpenCode send the token instead of trying to sign in. Older versions put the server directly under `mcp` instead of `mcp.servers`.

**Crush**, next to your model's provider in `crush.json`:

```json
{
  "options": { "disable_metrics": true },
  "mcp": {
    "zunft": {
      "type": "http",
      "url": "https://zunft.example.com/mcp",
      "headers": { "Authorization": "Bearer $ZUNFT_TOKEN" }
    }
  }
}
```

To check the token over MCP (prints `200`; `401` means wrong, expired or revoked):

```sh
curl -s -o /dev/null -w '%{http_code}\n' -X POST https://zunft.example.com/mcp \
  -H "Authorization: Bearer $ZUNFT_TOKEN" \
  -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"curl","version":"1"}}}'
```

## 3. Try it

Ask your agent something only the team knows, e.g. *"How do I run billing-api's integration tests?"*, *"Which repositories deploy ledger-api?"* or *"Which of our repositories still use pgx v4?"* The same questions work in Zunft's [chat](../concepts/chat.md), without any setup.

## The tools

With the model, the tools' names start with `zunft_`, so none is mistaken for one of your tool's own.

| Tool | What it does | With the model | Over MCP |
|---|---|:-:|:-:|
| `get_briefing` | A start for a task, a Jira issue, a repository or a service: the services involved with owners and dependencies, the repository's guidelines, related memory, open findings | ✓ | ✓ |
| `search_memory` | Searches your personal memory and the team's confirmed entries | ✓ | ✓ |
| `propose_memory` | Remembers a fact: personal by default (usable at once), or proposed to the team (used once another engineer confirms it) | ✓ | ✓ |
| `get_memory` | One entry, with where it came from and who reviewed it | | ✓ |
| `search_repos`, `get_repo_summary` | Finds the team's repositories by what they do (through the model, all of them without words), and reads Zunft's summary of one | ✓ | ✓ |
| `list_files`, `read_file`, `search_code` | Reads the code of any repository Zunft knows, at its default branch: a directory, a file's lines (400 a call), the lines that match a pattern (60 a call), in one repository or in all of them, limited to files by name (`go.mod`, `*.proto`). For repositories you haven't cloned | ✓ | |
| `get_service` | One service's catalog entry | ✓ | ✓ |
| `search_jira`, `get_jira_issue` | Finds issues in the connected Jira projects, and reads one | ✓ | ✓ |
| `suggest_case` | Suggests a case: a change Zunft's agents would plan and implement. You get a link and open it yourself | ✓ | |
| `draft_consult`, `get_consult` | Drafts a generic question for an external model, which an engineer checks, approves and sends ([consults](../concepts/egress.md#consults)) | | ✓ |

Zunft tells the model when to use them: get the briefing before starting a task, look the company's own things up instead of guessing, propose a fact when it learns something worth keeping, and never store secrets or personal data. With the model, Jira's tools are on offer only while a Jira project is connected. All tools, including the agents': [Tools](../reference/mcp-tools.md).

## Keep everything internal

- **Point your tool's model at Zunft or at your internal model gateway,** never at an external provider. OpenCode's `model` and Crush's `models` block pin the tool to that provider.
- **Turn off what sends data out:** in OpenCode, sharing sessions (`"share": "disabled"`); in Crush, its metrics (`"options": { "disable_metrics": true }`, or `CRUSH_DISABLE_METRICS=1`). Check your version's docs for anything else it reports.
