# Laptop setup

How to use Zunft from OpenCode or Crush on your laptop, and how to test Zunft with a local model.

## Connect OpenCode or Crush to Zunft

1. **Create a personal token** in Zunft: the avatar at the top right → *Your tokens*. It's shown once; it expires after the time you choose (at most a year), and you can revoke it any time.
2. **Store it as an environment variable**, e.g. in your shell profile:

   ```sh
   export ZUNFT_TOKEN=zft_…
   ```

3. **Connect your tool** in one of two ways. The Zunft UI shows the snippets for both, with your Zunft's address, when you create a token.

### With the model

Your tool uses the internal model through Zunft (D116). The model has Zunft's tools in reach, and Zunft runs them: there is no MCP server to add, and everyone's tool is set up the same.

Replace the address with your Zunft's, plus `/v1`, and the context window with your model's (*Your tokens* fills both in).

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

**OpenCode** (`opencode.json` in the project, or `~/.config/opencode/opencode.json`):

```json
{
  "$schema": "https://opencode.ai/config.json",
  "provider": {
    "zunft": {
      "npm": "@ai-sdk/openai-compatible",
      "name": "Zunft",
      "options": { "baseURL": "https://zunft.example.com/v1", "apiKey": "{env:ZUNFT_TOKEN}" },
      "models": {
        "zunft": { "name": "Zunft", "limit": { "context": 120000, "output": 8192 } }
      }
    }
  },
  "model": "zunft/zunft"
}
```

The OpenCode snippet is untested: check the provider's format against your version's docs.

What happens then:

- **The model `zunft` is the internal model with Zunft's tools next to your tool's own.** When the model calls one of Zunft's, Zunft runs it and lets the model go on. A call of one of your tool's own tools (read a file, run a command) reaches your tool as always.
- **You see what Zunft does.** While one of its tools runs, a line in the model's thinking says so (`Zunft is reading billing-api: internal/retry.go…`), if your tool shows thinking. Afterwards one line in the answer says what was looked up:

  ```
  > Zunft searched the team's memory for “retry”; read billing-api: internal/retry.go. (ref zk3v…)
  ```

  Leave that line in the conversation. Your tool sends it back with the next call, and Zunft uses its reference to give the model back what it looked up. Zunft keeps that for 30 days, for you alone.
- **A suggested case is yours to open.** When the model and you agree that something should be built, it can suggest a case and give you a link. The link opens *New case* in Zunft, filled in; you open the case, edit it first, or close the dialog. Nothing starts before you do.
- **The internal model under its own name** (`GET /v1/models` lists it) is the same model without Zunft's tools. Calls your tool makes without tools of its own, such as a session's title, also pass through unchanged.
- **Your calls don't wait behind Zunft's agents.** They take no slot at Zunft's model gate. Zunft records them like every model call: tokens and timings, never their content, and as one group, not per person.
- **If Zunft is down, so is your model.** Keep your gateway as a second provider in your tool if you want a way around.

### Tools only: Zunft as an MCP server

Your tool keeps its own model address and gets Zunft's tools over MCP. Replace the URL with your Zunft's, plus `/mcp`.

**Crush** (`crush.json` in the project, or the global config):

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

**OpenCode** (`opencode.json` in the project, or `~/.config/opencode/opencode.json`):

```json
{
  "$schema": "https://opencode.ai/config.json",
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

Older OpenCode versions put the server directly under `mcp` instead of `mcp.servers`. Check your version's docs if the server doesn't show up.

### What the tools can do

With the model, the tools' names start with `zunft_`, so none is mistaken for one of your tool's own.

| Tool | What it does | With the model | Over MCP |
|---|---|---|---|
| `get_briefing` | A start for a ticket, repository or service: the ticket, the services it touches with owners and dependencies, the repository's guidelines, related memory, open findings and recent tickets | ✓ | ✓ |
| `search_memory` | Searches your personal memory and the team's confirmed entries | ✓ | ✓ |
| `propose_memory` | Remembers one fact: personal by default (usable right away), or shared as `repo`, `team` or `global` (used once another engineer confirms it) | ✓ | ✓ |
| `get_memory` | Shows one entry with where it came from and who reviewed it | | ✓ |
| `search_repos` | Finds the team's repositories by what they do, searching Zunft's summaries | ✓ | ✓ |
| `get_repo_summary` | Zunft's summary of a repository: purpose, how to build and test it, structure, what it offers and uses, deployment, conventions | ✓ | ✓ |
| `list_files`, `read_file`, `search_code` | Reads the code of any repository Zunft knows, at its default branch: a directory's entries, a file's lines (400 a call), the lines that match a pattern (60 a call). For repositories you haven't cloned | ✓ | |
| `get_service` | One service's catalog entry: repositories, workloads, images, owners, dependencies, alert rules | ✓ | ✓ |
| `search_jira` | Finds issues in the connected Jira projects by their words (summary, description, comments) or key | ✓ | ✓ |
| `get_jira_issue` | One Jira issue: status, description, links and comments | ✓ | ✓ |
| `suggest_case` | Suggests a case to you: a change Zunft's agents would plan and implement. You get a link and open the case yourself | ✓ | |
| `draft_consult` | Drafts a generic question for an external model; the checks run at once, then an engineer (you, or anyone on the team) approves and sends it, or answers it ([consults](egress.md#consult-flow)) | | ✓ |
| `get_consult` | A consult's status and, once there is one, its answer | | ✓ |

Zunft tells the model when to use them: get the briefing before starting a task, look the company's own things up instead of guessing, propose a fact when it learns something worth keeping, and never store secrets or personal data. With the model, Jira's tools are on offer only while a Jira project is connected.

### Keep everything internal

- Point your tool's **model** at Zunft or at your internal model gateway, never at an external provider (D4).
- Turn off telemetry: Crush with `"options": { "disable_metrics": true }` (or `CRUSH_DISABLE_METRICS=1`), OpenCode per its docs for your version.

## Test Zunft with a local model

For trying Zunft on a laptop, without any other infrastructure. A Mac with 16 GB runs a small model well; the 27B model Zunft is designed for needs more memory than that.

```sh
brew install ollama
brew services start ollama
ollama pull qwen3.5:4b            # chat with tool calling, about 3.4 GB
ollama pull qwen3-embedding:0.6b  # embeddings, about 0.6 GB
```

Ollama serves an OpenAI-compatible API on `http://localhost:11434/v1`. A small model is enough to test Zunft's flows (memory, MCP tool calls, agent runs), not to judge answer quality.

To use it from Crush, add a provider and pin Crush to it, so it never falls back to an external provider:

```json
{
  "providers": {
    "ollama": {
      "name": "Ollama",
      "type": "openai-compat",
      "base_url": "http://localhost:11434/v1",
      "api_key": "ollama",
      "extra_body": { "reasoning_effort": "none" },
      "models": [
        { "id": "qwen3.5:4b", "name": "Qwen 3.5 4B", "context_window": 32000, "default_max_tokens": 4096 }
      ]
    }
  },
  "models": {
    "large": { "model": "qwen3.5:4b", "provider": "ollama" },
    "small": { "model": "qwen3.5:4b", "provider": "ollama" }
  }
}
```

`reasoning_effort: none` turns off the model's thinking. With thinking on, the 4B model is several times slower and sometimes ends without an answer. [Try it](try-it.md) walks through the whole flow with Crush, tested with Crush v0.105.

Zunft uses the same Ollama: `deploy/dev.env` points Zunft's model proxy at `http://localhost:11434/v1`, and Mem0 calls the model through that proxy. To use another endpoint, such as your LiteLLM over VPN, set `ZUNFT_LLM_URL`, `ZUNFT_LLM_API_KEY`, `ZUNFT_LLM_MODEL` and `ZUNFT_LLM_EMBEDDING_MODEL` before `make dev-api`; with another embedding model, also `MEM0_EMBEDDING_DIMS` before `make dev-services` ([configuration](configuration.md)). Without any model, `ZUNFT_LLM_URL=fake make dev-api` uses the scripted fake model.
