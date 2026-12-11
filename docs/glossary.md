# Glossary

| Term | Meaning |
|---|---|
| **Ack** | A human engineer's approval of an item in the approvals inbox. Nothing is written outside Zunft without one. |
| **Inbox** | The one place in the UI where everything waiting for a human lands: outbox items, consults, the Engineer's questions, dependency requests, memory entries, catalog guesses, new findings, large work plans. |
| **Briefing** | Compact context bundle for one task, put together by the orchestrator: ticket, design, affected services, guidelines, related memory. |
| **Case file** | The shared working state of one big job: plan, sub-task status, results, open questions and a running summary. |
| **Change set** | Code changes an agent produced in its sandbox (diff, test results, summary). Stays in Zunft until acked. |
| **Consult** | A generic question from an agent. An engineer answers it directly, or, after automatic checks and approval, sends it to an external model. |
| **Dependency request** | An agent asking Zunft to run a command that installs dependencies, with the files it reads. A fetch sandbox with internet but none of the code runs it; a new command or changed files wait for a person (D99). |
| **Derived state** | Data regenerated from the source systems and never edited by hand in Zunft. |
| **Finding** | A structured issue flagged by a sweep or an agent, with evidence and a proposed fix. |
| **Outbox** | Holds every write meant for GitHub or Jira until it is acked, then carries it out. The only component that writes to other systems. |
| **Proposal** | Any agent output meant for humans: a finding or draft inside Zunft, or an outbox item. |
| **Service catalog** | The list of the team's services with everything that connects them across systems: repos, Jira components, Kubernetes workloads, metric and log labels, owners. |
| **Sweep** | A scheduled check over the context layer that produces findings. |
| **Work plan** | The work organizer's split of a big task into sub-tasks, each with a scope, a role, a budget and an output format. Checked and executed by plain code. |
