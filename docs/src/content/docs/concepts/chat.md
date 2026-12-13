---
title: The chat
description: Ask the model what the company knows. It looks things up in memory, the repositories and their code, the services and Jira, and says what each answer rests on.
---

**Chat** in Zunft's top bar is where anyone asks the internal model about the company (D117): "what is billing-api for", "which of our services use pgx", "what did we decide about feature flags". The model has Zunft's tools in reach, the same ones a harness gets through the [model endpoint](../guides/laptop.md#2a-with-the-model), and looks things up before it answers. It only reads.

It doesn't refuse other questions, such as "explain a readiness probe". It answers them without tools and says so.

## What the model can look up

- **The repositories.** Every question comes with the list of repositories Zunft knows: their names, kinds and what each is for. A first question about them needs no lookup, and the model doesn't guess names.
- **Their code,** at the default branch, from the worker's clones: a directory, a file, a search in one repository or in all of them at once, limited to files by name if it likes (`go.mod`, `package.json`, `*.proto`).
- **Their summaries,** the team's **memory**, the **services** in the catalog, and **Jira** while a project is connected.

All tools are listed in [Tools](../reference/mcp-tools.md).

The model is told to try another way when a lookup finds nothing (other words, the list, a summary, a search of all repositories), and never to send the person off to look something up.

## What an answer shows

While the model works, one line says what goes on (thinking, a lookup, reading what it found), and under it a log of a fixed height lists its thoughts and Zunft's lookups in the order they happened, as Crush shows them. Switching between thinking and looking something up doesn't move the page. Once the answer is being written, the log folds to one line ("Thought for 9 s · looked 3 things up"), which opens it again.

Under each answer is what it rests on:

| Mark | Means |
|---|---|
| **With sources** | Zunft looked these up for the answer: the files, issues, summaries and memory are listed beside the mark, as links. The answer is still the model's reading of them |
| **Looked, found nothing** | Zunft looked, and none of its lookups found anything |
| **From earlier in this chat** | Nothing was looked up for this answer; it rests on what was looked up before |
| **From the list of repositories** | Nothing was looked up; the answer names repositories from the list the model gets with every question |
| **From the model alone, not checked** | Nothing was looked up. The answer is what the model knows by itself |

**Zunft checks what the answer names.** Files and Jira issues the answer mentions that Zunft never showed the model in the chat are listed under it: "It names what Zunft never showed it: `internal/app/wire.go`". The model may be right about them, but nobody checked.

## Suggesting a case

When the person and the model agree that something should be built or changed, the model can suggest a case. It shows under the answer as a card with the repository, a title and what should change. **Open this case…** opens *New case* filled in, and the person opens the case as themselves or edits it first. Nothing starts from the suggestion itself. Agents only propose (D5).

## Answers that don't finish

- **Stop** ends an answer, and so does leaving Zunft while it is written. What there is of it is kept, marked *Stopped*, and the next question reads it.
- **An answer whose server stopped** (a restart, a crash) is marked as broken off within half a minute: its server marks it alive every few seconds while it works. Its text so far is kept.
- **Ask again** repeats the last question of a chat whose answer didn't finish.
- **A misspelled tool name** ("zuft_read_file") is answered by Zunft with the name the model likely meant, and the model goes on. A name like no tool's gets the list of tools there are. **An empty reply**, which small models sometimes give, is asked for once more.

## Whose chats

A chat is its owner's alone: nobody else lists or reads it, and the model's tools act as that person, so their personal memory counts and nobody else's does. A chat is deleted 90 days after its last question, like the agents' transcripts (D25), or when its owner deletes it.

The model's calls take no slot at the [model gate](model-proxy.md) and don't move its limit; they are recorded as `person/chat`, never by name.

## Thinking

The model's thinking is shown as it comes and kept with the answer. A model thinks only if its server sends the thinking and the chat doesn't switch it off: `ZUNFT_CHAT_REASONING_EFFORT` is sent with every call when it's set ([configuration](../reference/configuration.md)). Empty, the default, sends nothing, so the model thinks as it does by default.

## Related

- [Connect your laptop](../guides/laptop.md): the same tools in OpenCode or Crush.
- [Architecture: the model through Zunft](../project/architecture.md#the-model-through-zunft): how the loop works.
