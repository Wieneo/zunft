import type { RunItem } from '#lib/api/client.js';

/** What a run works on, in a few words. */
export function runTitle(
	r: Pick<
		RunItem,
		'role' | 'repo' | 'workItemTitle' | 'reviewRequestTitle' | 'designTitle' | 'findingTitle'
	>
) {
	if (r.workItemTitle) return r.workItemTitle;
	if (r.reviewRequestTitle) return `Review: ${r.reviewRequestTitle}`;
	if (r.designTitle) return `Design: ${r.designTitle}`;
	if (r.findingTitle) return `Check: ${r.findingTitle}`;
	if (r.role === 'indexer') return `Summary of ${r.repo}`;
	if (r.role === 'auditor') return `Audit of ${r.repo}`;
	if (r.role === 'compactor') return `Findings of ${r.repo}, against related repositories`;
	return r.repo;
}

/** Where a run stands, from what Zunft records. The agent's work inside a run has no phases. */
export function runPhase(
	r: Pick<RunItem, 'status' | 'startedAt' | 'submittedAt'>
): 'queued' | 'starting' | 'working' | 'reporting' | 'done' {
	if (r.status === 'queued') return 'queued';
	if (r.status !== 'running') return 'done';
	if (!r.startedAt) return 'starting';
	return r.submittedAt ? 'reporting' : 'working';
}

export const phaseLabels = {
	queued: 'Waits for a slot',
	starting: 'Starting the sandbox',
	working: 'Agent at work',
	reporting: 'Zunft checks the report',
	done: 'Finished'
} as const;

/** A finished run's outcome in words. */
export const outcomeLabels: Record<string, string> = {
	succeeded: 'finished',
	failed: 'failed',
	cancelled: 'was stopped',
	timed_out: 'ran out of time'
};

/** Where a run stands, for a list: the sign, the words and their colour. */
export function runStanding(r: Pick<RunItem, 'status'>): {
	state: string;
	words: string;
	tone: string;
} {
	switch (r.status) {
		case 'queued':
			return { state: 'ci', words: 'Waits for a slot', tone: 'text-muted-foreground' };
		case 'running':
			return { state: 'active', words: 'At work', tone: 'font-medium text-primary' };
		case 'succeeded':
			return { state: 'done', words: 'Done', tone: 'text-success' };
		case 'timed_out':
			return { state: 'failed', words: 'Ran out of time', tone: 'text-destructive' };
		case 'cancelled':
			return { state: 'pending', words: 'Stopped', tone: 'text-muted-foreground' };
	}
	return { state: 'failed', words: 'Failed', tone: 'text-destructive' };
}
