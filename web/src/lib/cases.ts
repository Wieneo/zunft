import type { Case, CaseGate } from '#lib/api/client.js';

// Cases (D101): a piece of work from its trigger to done. The server works out each case's stages,
// state and what it waits for; these helpers only say it in words and colours.

/** A stage's or ticket's state in words. */
export const stateLabels: Record<string, string> = {
	done: 'done',
	active: 'agents at work',
	you: 'waits for you',
	ci: 'waits for CI or a merge',
	failed: 'failed',
	pending: 'not yet',
	closed: 'closed'
};

/** The colour an agent's stage is drawn in; GitHub's stages in ink. */
export function stageColor(role: string): string {
	return ['indexer', 'auditor', 'architect', 'engineer', 'qa', 'compactor'].includes(role)
		? `var(--agent-${role})`
		: 'var(--foreground)';
}

/** What a decision is, in a few words, for the lists. */
export const gateLabels: Record<CaseGate['kind'], string> = {
	design: 'Approve a design',
	holds: 'A finding still holds',
	ack: 'Ack a push',
	fix: 'Ack a fix for failing checks',
	post: 'Post a review',
	question: 'Answer a question',
	dependencies: 'Approve dependencies'
};

/** The columns of the pipeline, in order, and whose they are. */
export const columns: {
	id: Case['column'] | 'findings';
	label: string;
	who: string;
	role: string;
}[] = [
	{ id: 'findings', label: 'New findings', who: 'no case yet', role: 'auditor' },
	{ id: 'design', label: 'Design', who: 'Architect', role: 'architect' },
	{ id: 'implement', label: 'Implement', who: 'Engineer', role: 'engineer' },
	{ id: 'review', label: 'Review', who: 'QA', role: 'qa' },
	{ id: 'ship', label: 'Ship', who: 'GitHub', role: 'github' },
	{ id: 'verify', label: 'Verify', who: 'Auditor', role: 'auditor' },
	{ id: 'done', label: 'Ended lately', who: 'last 2 days', role: 'done' }
];

/** Cases with what waits for people first, then by their latest activity. */
export function byUrgency(a: Case, b: Case): number {
	const w = (c: Case) => (c.gates.length ? 0 : c.state === 'failed' ? 1 : 2);
	return w(a) - w(b) || b.updatedAt.localeCompare(a.updatedAt);
}

/** Where a case was started from, in words. */
export function caseOrigin(c: Case): string {
	switch (c.kind) {
		case 'finding':
			return c.createdBy ? `from a finding, by ${c.createdBy}` : 'from a finding, on its own';
		case 'review':
			return c.createdBy ? `review asked by ${c.createdBy}` : 'pull request on GitHub';
	}
	return c.createdBy ? `started by ${c.createdBy}` : 'started by Zunft';
}
