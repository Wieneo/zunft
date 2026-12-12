import type { Case, CaseEvent, CaseGate, CaseStage, CaseTicket } from '#lib/api/client.js';

// Cases (D101): a piece of work from its trigger to done. The server works out each case's stages,
// state and what it waits for; these helpers only say it in words and colours.

/** A stage's or task's state in words. */
export const stateLabels: Record<string, string> = {
	done: 'done',
	active: 'in progress',
	you: 'waits for you',
	ci: 'waits for CI or a merge',
	failed: 'failed',
	pending: 'not yet',
	closed: 'closed'
};

/**
 * Where a stage stands, in words. The server's note if it gave one; else what the task, review
 * or design that puts the stage in this state says of itself ("Pushing", "QA reviews the
 * change"): a stage of GitHub's has no agent at work, so the state's own words would mislead.
 */
export function stageStanding(
	c: Pick<Case, 'tickets' | 'reviews' | 'design' | 'check'>,
	s: CaseStage
): string {
	if (s.note) return s.note;
	if (s.state !== 'done' && s.state !== 'pending') {
		const item = [...(c.tickets ?? []), ...(c.reviews ?? [])].find(
			(x) => x.stage === s.name && x.state === s.state
		);
		if (item?.status) return item.status;
		if (s.name === 'design' && c.design?.note) return c.design.note;
		if (s.name === 'verify' && c.check?.status === 'checking') return 'The Auditor checks it again';
	}
	return stateLabels[s.state] ?? s.state;
}

/** The colour an agent's stage is drawn in; GitHub's stages in ink. */
export function stageColor(role: string): string {
	return ['indexer', 'auditor', 'architect', 'engineer', 'qa', 'compactor'].includes(role)
		? `var(--agent-${role})`
		: 'var(--foreground)';
}

/** The steps a task goes through, and a review of a pull request, in their case's words. */
export const taskSteps = [
	{ id: 'implement', label: 'Implement', role: 'engineer' },
	{ id: 'review', label: 'Review', role: 'qa' },
	{ id: 'ship', label: 'Ship', role: 'github' }
];
export const reviewSteps = [
	{ id: 'review', label: 'Review', role: 'qa' },
	{ id: 'post', label: 'Post', role: 'github' }
];

/**
 * One task's or one review's own steps, for the rail on its page, from the stage its case says
 * it is in: the steps before that are done, that one has the item's state and words, the ones
 * after it are still to come. An item that is done has every step done.
 */
export function itemSteps(
	item: { stage: string; state: CaseStage['state']; status: string },
	steps: { id: string; label: string; role: string }[]
) {
	const at = item.stage === 'done' ? steps.length : steps.findIndex((s) => s.id === item.stage);
	return steps.map((s, i) => {
		const state: CaseStage['state'] = i < at ? 'done' : i > at ? 'pending' : item.state;
		return {
			id: s.id,
			label: s.label,
			color: stageColor(s.role),
			state,
			words: i === at && item.status ? item.status : stateLabels[state]
		};
	});
}

/**
 * Whether a task's change is pushed as a branch and waits for someone to merge it (D111): no
 * pull request says when that happened, so Zunft looks for it after each fetch.
 */
export function waitsForMerge(
	t: Pick<CaseTicket, 'stage' | 'state' | 'outbox' | 'pullRequest' | 'pullRequests'>
): boolean {
	return (
		t.stage === 'ship' &&
		t.state === 'ci' &&
		t.outbox?.status === 'done' &&
		!t.pullRequest &&
		!t.pullRequests?.length
	);
}

/**
 * The task that sends a finding back to the Engineer after the Auditor still saw it (D104): what
 * the Auditor still sees and where, then the finding itself, so nobody has to write it. Null when
 * the case has no task yet whose repository it could go to.
 */
export function followUp(
	c: Pick<Case, 'finding' | 'check' | 'tickets'>
): { repoId: string; title: string; description: string } | null {
	const f = c.finding;
	const chk = c.check;
	const repo = (c.tickets.find((t) => t.repo.name === f?.repo) ?? c.tickets[0])?.repo;
	if (!f || !chk || !repo) return null;
	const where = chk.path ? `Where: ${chk.path}:${chk.line}\n${chk.quote}` : '';
	return {
		repoId: repo.id,
		title: `Fix what is left: ${f.title}`.slice(0, 200),
		description: [
			`An earlier fix for this finding is on ${repo.defaultBranch}, and the Auditor still sees the finding there.`,
			`What the Auditor still sees: ${chk.reason}`,
			where,
			`The finding: ${f.explanation}`,
			f.fix && `How to fix it: ${f.fix}`
		]
			.filter(Boolean)
			.join('\n\n')
	};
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

/** The lanes of the pipeline: the stages an open case can stand in, in order, and whose they
 *  are. New findings and what ended have tabs of their own. */
export const columns: { id: Case['column']; label: string; who: string; role: string }[] = [
	{ id: 'design', label: 'Design', who: 'Architect', role: 'architect' },
	{ id: 'implement', label: 'Implement', who: 'Engineer', role: 'engineer' },
	{ id: 'review', label: 'Review', who: 'QA', role: 'qa' },
	{ id: 'ship', label: 'Ship', who: 'GitHub', role: 'github' },
	{ id: 'verify', label: 'Verify', who: 'Auditor', role: 'auditor' }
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

/** Whether a decision keeps an agent from going on (a design, a question, dependencies, a finding
 *  that still holds), rather than finished work that waits to leave Zunft. */
export function blocksAgent(g: Pick<CaseGate, 'kind'>): boolean {
	return (
		g.kind === 'design' || g.kind === 'question' || g.kind === 'dependencies' || g.kind === 'holds'
	);
}

/** What tells one decision from the next in a list. */
export type GateFacts = {
	severity: 'low' | 'medium' | 'high' | null;
	/** Files, and lines added and deleted, across every repository of the change. */
	files: number;
	added: number;
	deleted: number;
	/** QA's verdict on the change, or the verdict of the review that waits to be posted. */
	verdict: 'approve' | 'comment' | 'request_changes' | null;
	/** Comments of the review that waits to be posted. */
	comments: number | null;
};

export function gateFacts(c: Case, g: CaseGate): GateFacts {
	const cs = c.tickets.find((t) => t.id === g.ticketId)?.changeSet;
	const review = c.reviews.find((r) => r.id === g.reviewId)?.review;
	const files = cs ? [...cs.files, ...(cs.repos ?? []).flatMap((r) => r.files)] : [];
	return {
		severity: c.finding?.severity ?? null,
		files: files.length,
		added: files.reduce((n, f) => n + f.added, 0),
		deleted: files.reduce((n, f) => n + f.deleted, 0),
		verdict: review?.verdict ?? cs?.qa?.review?.verdict ?? null,
		comments: review ? review.comments.length : null
	};
}

/** A line of a case's timeline: an event, or a whole run from its start to its end. */
export type CaseLine = CaseEvent & {
	/** When the run of this line started, if the line stands for its start and its end. */
	since?: string;
	/** How many runs in a row ended like this one. */
	times: number;
};

const runEnds = ['finished', 'failed', 'was stopped', 'ran out of time'];

/** The timeline (newest first) with one line per run instead of "started work" and "finished",
 *  and runs that failed the same way one after the other as one line. */
export function compress(events: CaseEvent[]): CaseLine[] {
	const started = new Map<string, string>();
	for (const e of events) if (e.runId && e.text === 'started work') started.set(e.runId, e.at);
	const ended = new Set<string>();
	for (const e of events) if (e.runId && runEnds.includes(e.text)) ended.add(e.runId);

	const out: CaseLine[] = [];
	for (const e of events) {
		if (e.runId && e.text === 'started work' && ended.has(e.runId)) continue;
		const line: CaseLine = { ...e, times: 1 };
		if (e.runId && runEnds.includes(e.text)) line.since = started.get(e.runId);
		const last = out.at(-1);
		if (
			last &&
			line.text === 'failed' &&
			last.text === 'failed' &&
			last.role === line.role &&
			last.detail === line.detail
		) {
			last.times++;
			continue;
		}
		out.push(line);
	}
	return out;
}
