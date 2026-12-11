import { createQuery } from '@tanstack/svelte-query';
import type {
	Consult,
	DependencyRequest,
	EngineerQuestion,
	Finding,
	MemoryEntry,
	OutboxItem,
	PendingJudgement,
	ServiceFact
} from '#lib/api/client.js';
import {
	approvalsSummaryQuery,
	consultsQuery,
	dependencyRequestsQuery,
	engineerQuestionsQuery,
	memoryQuery,
	newFindingsQuery,
	outboxQuery,
	pendingJudgementsQuery,
	unconfirmedFactsQuery
} from '#lib/queries.js';
import { factSentence } from '#lib/catalog.js';
import { draftedBy } from '#lib/consults.js';
import { scopeLabel } from '#lib/memory.js';

// The Inbox: everything that waits for a person. Git writes, proposed shared memories, consults
// and the catalog's guesses wait for an ack before anything happens; new findings wait for
// someone to look at them. Findings the Compactor found handled elsewhere wait for a decision (D90).
// A change that fixes a finding shows as one entry, in the finding's place (D95). QA's reviews of
// people's pull requests wait here before they're posted on GitHub (step 5b).
export type InboxKind =
	| 'change'
	| 'fix'
	| 'review'
	| 'dependencies'
	| 'ask'
	| 'memory'
	| 'question'
	| 'catalog'
	| 'handled'
	| 'finding';

export const kindLabels: Record<InboxKind, string> = {
	change: 'Change',
	fix: 'Fix',
	review: 'Review',
	dependencies: 'Dependencies',
	ask: 'Question',
	memory: 'Knowledge',
	question: 'Question',
	catalog: 'Catalog',
	handled: 'Handled elsewhere',
	finding: 'Finding'
};

export type InboxEntry = {
	id: string;
	at: string;
	title: string;
	sub: string;
	role: string;
	/** The repository it's about; empty if it isn't about one. */
	repo: string;
} & (
	| { kind: 'change'; item: OutboxItem }
	| { kind: 'fix'; item: OutboxItem; finding: Finding | null }
	| { kind: 'review'; item: OutboxItem }
	| { kind: 'dependencies'; item: DependencyRequest }
	| { kind: 'ask'; item: EngineerQuestion }
	| { kind: 'memory'; item: MemoryEntry }
	| { kind: 'question'; item: Consult }
	| { kind: 'catalog'; item: ServiceFact }
	| { kind: 'handled'; item: PendingJudgement }
	| { kind: 'finding'; item: Finding }
);

/** The agent behind a proposed memory, if an agent proposed it: the Indexer learns from Jira. */
function memoryRole(m: MemoryEntry): string {
	return /jira|indexer/i.test(`${m.source} ${m.proposedBy.name}`) ? 'indexer' : '';
}

/** Everything in the Inbox, decisions before findings. Call it while a component initialises. */
export function inboxData() {
	const outbox = createQuery(() => outboxQuery('pending'));
	const memory = createQuery(() => memoryQuery('review'));
	const facts = createQuery(() => unconfirmedFactsQuery());
	const consults = createQuery(() => consultsQuery());
	const deps = createQuery(() => dependencyRequestsQuery());
	const asks = createQuery(() => engineerQuestionsQuery());
	const findings = createQuery(() => newFindingsQuery());
	const handled = createQuery(() => pendingJudgementsQuery());

	const entries = $derived.by(() => {
		const out: InboxEntry[] = [];
		for (const w of outbox.data ?? []) {
			if (w.kind === 'post_review') {
				// QA's review of a person's pull request, to post on GitHub (step 5b).
				out.push({
					kind: 'review',
					id: w.id,
					item: w,
					at: w.createdAt,
					role: 'qa',
					repo: w.target,
					title: w.subject || w.title,
					sub: w.title.replace(/^Post QA's review on /, 'Review to post on ')
				});
				continue;
			}
			if (w.findingId) {
				out.push({
					kind: 'fix',
					id: w.id,
					item: w,
					finding: (findings.data ?? []).find((f) => f.id === w.findingId) ?? null,
					at: w.createdAt,
					role: 'engineer',
					repo: w.target,
					title: w.subject || w.title,
					sub: `${w.automatic ? 'Fixed on its own' : 'Fix'} · push to ${w.target}`
				});
				continue;
			}
			out.push({
				kind: 'change',
				id: w.id,
				item: w,
				at: w.createdAt,
				role: 'engineer',
				repo: w.target,
				title: w.subject || w.title,
				sub: w.checksFix
					? `Fixes failing checks of #${w.checksFix.number} · push to ${w.target}`
					: `Push to ${w.target}`
			});
		}
		// Questions the Engineer ended a run with; answering continues the task (D100).
		for (const q of asks.data ?? []) {
			out.push({
				kind: 'ask',
				id: q.changeSetId,
				item: q,
				at: q.createdAt,
				role: 'engineer',
				repo: q.repo,
				title: q.question,
				sub: `Question on ${q.title}`
			});
		}
		// Dependencies an agent asked for, that a person decides on (D99).
		for (const d of deps.data ?? []) {
			out.push({
				kind: 'dependencies',
				id: d.id,
				item: d,
				at: d.createdAt,
				role: d.role,
				repo: d.repo,
				title: d.command,
				sub: `Dependencies for ${d.repo} · ${d.paths.join(', ')}`
			});
		}
		for (const m of memory.data ?? []) {
			out.push({
				kind: 'memory',
				id: m.id,
				item: m,
				at: m.createdAt,
				role: memoryRole(m),
				repo: m.scope === 'repo' ? m.scopeRef : '',
				title: m.content,
				sub: `${scopeLabel(m)} memory · proposed by ${m.proposedBy.name}`
			});
		}
		for (const c of consults.data ?? []) {
			if (c.status !== 'waiting' && c.status !== 'approved') continue;
			out.push({
				kind: 'question',
				id: c.id,
				item: c,
				at: c.createdAt,
				role: '',
				repo: '',
				title: c.question,
				sub: `Consult · ${draftedBy(c)}`
			});
		}
		for (const f of facts.data ?? []) {
			out.push({
				kind: 'catalog',
				id: f.id,
				item: f,
				at: f.createdAt,
				role: 'indexer',
				repo: f.repo,
				title: factSentence(f),
				sub: f.repo || 'Catalog'
			});
		}
		for (const h of handled.data ?? []) {
			out.push({
				kind: 'handled',
				id: h.judgement.id,
				item: h,
				at: h.judgement.createdAt,
				role: 'compactor',
				repo: h.finding.repo,
				title: h.finding.title,
				sub: `Probably handled in ${h.judgement.evidence?.repo ?? 'a related repository'}`
			});
		}
		for (const f of findings.data ?? []) {
			// One with a "handled elsewhere" waiting shows as that, one with a fix waiting as the fix.
			if (f.judgement?.status === 'pending' || f.task?.changeWaits) continue;
			out.push({
				kind: 'finding',
				id: f.id,
				item: f,
				at: f.firstSeen,
				role: f.detector.startsWith('auditor') ? 'auditor' : '',
				repo: f.repo,
				title: f.title,
				sub: [f.repo, f.evidence?.[0]?.path].filter(Boolean).join(' · ')
			});
		}
		// Decisions that hold something up first, newest first; findings after them.
		return out.sort(
			(a, b) =>
				Number(a.kind === 'finding') - Number(b.kind === 'finding') || b.at.localeCompare(a.at)
		);
	});

	return {
		get entries() {
			return entries;
		},
		get pending() {
			return (
				outbox.isPending ||
				memory.isPending ||
				facts.isPending ||
				consults.isPending ||
				deps.isPending ||
				asks.isPending ||
				findings.isPending ||
				handled.isPending
			);
		}
	};
}

/** How many things wait in the Inbox, for the menu. */
export function inboxCount() {
	const summary = createQuery(() => approvalsSummaryQuery());
	const findings = createQuery(() => newFindingsQuery());
	const handled = createQuery(() => pendingJudgementsQuery());
	return {
		get total() {
			const alone = (findings.data ?? []).filter(
				(f) => f.judgement?.status !== 'pending' && !f.task?.changeWaits
			);
			return (summary.data?.total ?? 0) + alone.length + (handled.data?.length ?? 0);
		}
	};
}
