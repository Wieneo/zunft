import type { ReviewRequest, WorkItem } from '#lib/api/client.js';
import { changeSetBusy, outboxBusy, reviewMode, reviewStatus, runActive } from '#lib/queries.js';

// Where a task stands, from what Zunft records: its latest run, the change set that run
// submitted, and the outbox item that waits to push it.
export type Group = 'you' | 'progress' | 'queued' | 'failed' | 'done';
export type TaskState = {
	group: Group;
	label: string;
	tone: 'attention' | 'live' | 'quiet' | 'bad' | 'good';
};

export const groupLabels: Record<Group, string> = {
	you: 'Needs you',
	progress: 'In progress',
	queued: 'Waiting to start',
	failed: 'Failed',
	done: 'Done'
};

export function taskState(w: WorkItem): TaskState {
	const run = w.latestRun;
	const cs = w.changeSet && w.changeSet.runId === run?.id ? w.changeSet : null;
	const ob = w.outbox && cs && w.outbox.changeSetId === cs.id ? w.outbox : null;
	if (ob?.status === 'pending')
		return { group: 'you', label: 'Waits for your ack', tone: 'attention' };
	if (ob?.status === 'failed') return { group: 'failed', label: 'Push failed', tone: 'bad' };
	if (outboxBusy(ob?.status)) return { group: 'progress', label: 'Pushing', tone: 'live' };
	if (ob?.status === 'done') return { group: 'done', label: 'Pushed', tone: 'good' };
	if (ob?.status === 'rejected') return { group: 'done', label: 'Push rejected', tone: 'quiet' };
	if (!run) return { group: 'queued', label: 'Not started', tone: 'quiet' };
	if (run.status === 'queued') return { group: 'queued', label: 'Waits for a slot', tone: 'quiet' };
	if (runActive(run.status)) return { group: 'progress', label: 'Engineer at work', tone: 'live' };
	if (cs?.status === 'reviewing')
		return { group: 'progress', label: 'QA reviews the change', tone: 'live' };
	if (changeSetBusy(cs?.status))
		return { group: 'progress', label: 'Checking the change', tone: 'live' };
	if (cs?.status === 'question')
		return { group: 'you', label: 'The Engineer has a question', tone: 'attention' };
	if (cs?.status === 'paused')
		return { group: 'you', label: 'Waits for a dependency decision', tone: 'attention' };
	if (cs?.status === 'empty') return { group: 'done', label: 'No change needed', tone: 'quiet' };
	if (cs?.status === 'rejected' || cs?.status === 'missing')
		return { group: 'failed', label: 'Change failed its checks', tone: 'bad' };
	if (run.status !== 'succeeded')
		return {
			group: 'failed',
			label: run.status === 'cancelled' ? 'Stopped' : 'Run failed',
			tone: 'bad'
		};
	return { group: 'done', label: 'Finished', tone: 'quiet' };
}

export function reviewState(rr: ReviewRequest): TaskState {
	const status = reviewStatus(rr);
	if (reviewMode(rr) === 'planning') return { group: 'progress', label: 'Planning', tone: 'live' };
	if (status === 'queued') return { group: 'queued', label: 'Waits for a slot', tone: 'quiet' };
	if (status === 'running') return { group: 'progress', label: 'QA at work', tone: 'live' };
	if (status !== 'succeeded')
		return {
			group: 'failed',
			label: status === 'cancelled' ? 'Stopped' : 'Review failed',
			tone: 'bad'
		};
	if (!rr.review) return { group: 'done', label: 'Finished', tone: 'quiet' };
	const verdict =
		rr.review.verdict === 'request_changes'
			? 'Changes requested'
			: rr.review.verdict === 'approve'
				? 'Approved'
				: 'Comments';
	return { group: 'done', label: `Review ready: ${verdict}`, tone: 'good' };
}

export const toneClass: Record<TaskState['tone'], string> = {
	attention: 'text-warning',
	live: 'text-success',
	quiet: 'text-muted-foreground',
	bad: 'text-destructive',
	good: 'text-success'
};

export const toneDot: Record<TaskState['tone'], string> = {
	attention: 'bg-attention',
	live: 'bg-success live-dot text-success',
	quiet: 'bg-border',
	bad: 'bg-destructive',
	good: 'bg-success'
};
