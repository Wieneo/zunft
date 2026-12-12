import type { Finding } from '#lib/api/client.js';

/**
 * Where a finding stands, in a few words. An open one says whether a case took it on or someone
 * set it aside for now; the API calls both of those `acknowledged`.
 */
export function findingStanding(f: Pick<Finding, 'status' | 'task'>): string {
	if (f.status === 'dismissed' || f.status === 'resolved') return f.status;
	if (f.task) return 'in a case';
	return f.status === 'acknowledged' ? 'not for now' : 'no case yet';
}

/** What a person can decide about an open finding, apart from opening a case for it. */
export type FindingChoice = 'later' | 'resolved' | 'dismissed';

/**
 * Each choice: the status it sets, what it does in a sentence a person reads before choosing,
 * and the note it asks for. Dismissing and setting aside need the note; the next audit reads a
 * dismissal's, and a finding set aside without a reason is one nobody comes back to.
 */
export const findingChoices: Record<
	FindingChoice,
	{
		status: Finding['status'];
		label: string;
		does: string;
		ask: string;
		example: string;
		required: boolean;
		submit: string;
		done: string;
	}
> = {
	later: {
		status: 'acknowledged',
		label: 'Not now',
		does: 'It is real, but not for now. It stays open and keeps counting for its repository, Zunft doesn’t start a fix on its own, and it closes by itself once an audit no longer sees it.',
		ask: 'Why not now?',
		example: 'e.g. Planned with the chart upgrade in January.',
		required: true,
		submit: 'Not now',
		done: 'Set aside for now.'
	},
	resolved: {
		status: 'resolved',
		label: 'Resolved',
		does: 'It is fixed. It closes on your word; nothing checks it. If an audit sees it again, it comes back as new.',
		ask: 'How was it fixed?',
		example: 'Optional, e.g. Fixed by hand in #214.',
		required: false,
		submit: 'Mark resolved',
		done: 'Marked resolved.'
	},
	dismissed: {
		status: 'dismissed',
		label: 'Dismiss',
		does: 'It isn’t a problem here. It stays dismissed when the Auditor reports it again, and the next audits of the repository read your reason.',
		ask: 'Why dismiss it?',
		example: 'e.g. The platform team owns this service.',
		required: true,
		submit: 'Dismiss',
		done: 'Dismissed.'
	}
};

/** What the other two buttons on a finding do. */
export const findingDoes = {
	case: 'The Engineer fixes it: a case opens with a task you can change before it starts.',
	reopen: 'It goes back among the new findings, without the note it was decided with.'
};
