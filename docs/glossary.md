# Glossary

| Term | Meaning |
|---|---|
| **Ack** | A human engineer's approval of something an agent wants to write, given in Work. Nothing is written outside Zunft without one. |
| **Case** | One piece of work from its trigger to done, across agents and repositories: a task, a finding someone takes on, or a review of a person's pull request. It holds the tasks and reviews, goes through stages (audit, implement, ship; review, post) and waits at **gates**, decisions for a person; [Work](architecture.md#work-cases-and-what-waits-for-people) shows them (D101). |
| **Suggested case** | What a case would say, proposed by the model while a person talks with it (D116): a repository, a title and a description. Nothing starts from it. The person gets a link that opens *New case* filled in, and opens the case themselves, or doesn't. |
| **Task** | What the Engineer works on in a case: a title, what is asked for, a repository and the branch to start from. It goes through implement, review and ship, and is a section of its case's page, with its runs and its change (D114); it has no page of its own (D108). The API's fields and the agents' tools and prompts still call it a *ticket* or a *work item*; elsewhere a *ticket* is an issue in the team's tracker, such as Jira. |
| **Briefing** | Compact context bundle for one task, put together by the orchestrator: ticket, design, affected services, guidelines, related memory. |
| **Job file** | The work organizer's shared working state of one big job: plan, sub-task status, results, open questions and a running summary. |
| **Change set** | Code changes an agent produced in its sandbox (diff, test results, summary). Stays in Zunft until acked. |
| **Consult** | A generic question from an agent. An engineer answers it directly, or, after automatic checks and approval, sends it to an external model. |
| **Dependency request** | An agent asking Zunft to run a command that installs dependencies, with the files it reads. A fetch sandbox with internet but none of the code runs it; a new command or changed files wait for a person (D99). |
| **Gate** | A decision a case waits for: an ack of a push or of a fix for failing checks, a review to post, the Engineer's question, dependencies to approve. Worked out from the outbox, change sets and dependency requests, not stored (D101). |
| **Derived state** | Data regenerated from the source systems and never edited by hand in Zunft. |
| **Finding** | A structured issue flagged by a sweep or an agent, with evidence and a proposed fix. |
| **Outbox** | Holds every write meant for GitHub or Jira until it is acked, then carries it out. The only component that writes to other systems. |
| **Model endpoint** | Zunft's OpenAI-compatible address for people's harnesses (`/v1`, D116). The model `zunft` there is the internal model with Zunft's tools in reach: Zunft runs them, and the harness needs no MCP server. |
| **Proposal** | Any agent output meant for humans: a finding or draft inside Zunft, or an outbox item. |
| **Service catalog** | The list of the team's services with everything that connects them across systems: repos, Jira components, Kubernetes workloads, metric and log labels, owners. |
| **Sweep** | A scheduled check over the context layer that produces findings. |
| **Work plan** | The work organizer's split of a big task into sub-tasks, each with a scope, a role, a budget and an output format. Checked and executed by plain code. |
