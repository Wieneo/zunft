import { describe, expect, it } from 'vitest';
import type { ReviewRequest, WorkItem } from '#lib/api/client.js';
import { reviewState, taskState } from '#lib/work.js';

const run = (status: string) => ({ id: 'r1', status });
const cs = (status: string) => ({ id: 'c1', runId: 'r1', status });
const ob = (status: string) => ({ changeSetId: 'c1', status });

const task = (w: { latestRun?: object; changeSet?: object; outbox?: object }) =>
	taskState(w as unknown as WorkItem);

describe('taskState', () => {
	it('is not started without a run', () => {
		expect(task({}).group).toBe('queued');
	});

	it('follows the run while it waits or works', () => {
		expect(task({ latestRun: run('queued') }).label).toBe('Waits for a slot');
		expect(task({ latestRun: run('running') })).toMatchObject({ group: 'progress', tone: 'live' });
	});

	it('asks the person when the change set has a question or is paused', () => {
		const latestRun = run('succeeded');
		expect(task({ latestRun, changeSet: cs('question') }).group).toBe('you');
		expect(task({ latestRun, changeSet: cs('paused') }).group).toBe('you');
	});

	it('fails a task whose change set failed its checks, or whose run failed', () => {
		expect(task({ latestRun: run('succeeded'), changeSet: cs('rejected') }).group).toBe('failed');
		expect(task({ latestRun: run('failed') }).label).toBe('Run failed');
		expect(task({ latestRun: run('cancelled') }).label).toBe('Stopped');
	});

	it('lets the outbox item win once the change set is submitted', () => {
		const base = { latestRun: run('succeeded'), changeSet: cs('ready') };
		expect(task({ ...base, outbox: ob('pending') }).group).toBe('you');
		expect(task({ ...base, outbox: ob('running') }).label).toBe('Pushing');
		expect(task({ ...base, outbox: ob('done') }).tone).toBe('good');
		expect(task({ ...base, outbox: ob('failed') }).group).toBe('failed');
	});

	it('ignores a change set and outbox item that belong to an older run', () => {
		const stale = task({
			latestRun: run('succeeded'),
			changeSet: { id: 'c0', runId: 'older', status: 'question' },
			outbox: { changeSetId: 'c0', status: 'pending' }
		});
		expect(stale).toMatchObject({ group: 'done', label: 'Finished' });
	});
});

describe('reviewState', () => {
	const review = (rr: object) => reviewState(rr as ReviewRequest);

	it('is planning before there is a run', () => {
		expect(review({})).toMatchObject({ group: 'progress', label: 'Planning' });
	});

	it('reads the verdict of a finished review', () => {
		const done = (verdict: string) =>
			review({ latestRun: { status: 'succeeded' }, review: { verdict } }).label;
		expect(done('approve')).toBe('Review ready: Approved');
		expect(done('request_changes')).toBe('Review ready: Changes requested');
		expect(done('comment')).toBe('Review ready: Comments');
	});

	it('fails a review whose run failed and calls a cancelled one stopped', () => {
		expect(review({ latestRun: { status: 'failed' } }).label).toBe('Review failed');
		expect(review({ latestRun: { status: 'cancelled' } }).label).toBe('Stopped');
	});
});
