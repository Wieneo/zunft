# Laptop setup

How to use Zunft's memory from OpenCode or Crush on your laptop, and how to test Zunft with a local model.

## Connect OpenCode or Crush to Zunft

1. **Create a personal token** in Zunft: the avatar at the top right → *Your tokens*. It's shown once; it expires after the time you choose (at most a year), and you can revoke it any time.
2. **Store it as an environment variable**, e.g. in your shell profile:

   ```sh
   export ZUNFT_TOKEN=zft_…
   ```

3. **Add Zunft as an MCP server.** Replace the URL with your Zunft's, plus `/mcp`.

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

The Zunft UI shows both snippets with your Zunft's URL when you create a token.

### What the tools can do

| Tool | What it does |
|---|---|
| `search_memory` | Searches your personal memory and the team's confirmed entries |
| `propose_memory` | Remembers one fact: personal by default (usable right away), or shared as `repo`, `team` or `global` (used once another engineer confirms it) |
| `get_memory` | Shows one entry with where it came from and who reviewed it |
| `get_briefing` | A start for a ticket, repository or service: the ticket, the services it touches with owners and dependencies, the repository's guidelines, related memory, open findings and recent tickets |
| `get_service` | One service's catalog entry: repositories, workloads, images, owners, dependencies, alert rules |
| `search_repos` | Finds the team's repositories by what they do, searching Zunft's summaries |
| `get_repo_summary` | Zunft's summary of a repository: purpose, how to build and test it, structure, what it offers and uses, deployment, conventions |
| `search_jira` | Finds issues in the connected Jira projects by their words (summary, description, comments) or key |
| `get_jira_issue` | One Jira issue: status, description, links and comments |
| `draft_consult` | Drafts a generic question for an external model; the checks run at once, then an engineer (you, or anyone on the team) approves and sends it, or answers it ([consults](egress.md#consult-flow)) |
| `get_consult` | A consult's status and, once there is one, its answer |

Zunft tells the tool when to use them: search before starting a task, propose a fact when it learns something worth keeping, and never store secrets or personal data.

### Keep everything internal

- Point your tool's **model** at your internal model gateway, never at an external provider (D4).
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
