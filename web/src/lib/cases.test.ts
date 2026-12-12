import { describe, expect, it } from 'vitest';
import type { Case, CaseEvent, CaseGate, CaseStage } from '#lib/api/client.js';
import {
	blocksAgent,
	byUrgency,
	caseOrigin,
	compress,
	gateFacts,
	itemSteps,
	reviewSteps,
	stageColor,
	stageStanding,
	taskSteps
} from '#lib/cases.js';

const make = (c: object) =>
	({ gates: [], updatedAt: '2026-01-01T00:00:00Z', ...c }) as unknown as Case;

describe('byUrgency', () => {
	it('puts cases that wait for people first, then failed ones, then the rest', () => {
		const waiting = make({ id: 'waiting', gates: [{ kind: 'ack' }] });
		const failed = make({ id: 'failed', state: 'failed' });
		const quiet = make({ id: 'quiet' });
		const sorted = [quiet, failed, waiting].sort(byUrgency).map((c) => c.id);
		expect(sorted).toEqual(['waiting', 'failed', 'quiet']);
	});

	it('orders cases of the same urgency by latest activity, newest first', () => {
		const old = make({ id: 'old', updatedAt: '2026-01-01T00:00:00Z' });
		const recent = make({ id: 'recent', updatedAt: '2026-02-01T00:00:00Z' });
		expect([old, recent].sort(byUrgency).map((c) => c.id)).toEqual(['recent', 'old']);
	});

	it('ranks a waiting case above a newer failed one', () => {
		const waiting = make({ gates: [{ kind: 'post' }], updatedAt: '2026-01-01T00:00:00Z' });
		const failed = make({ state: 'failed', updatedAt: '2026-03-01T00:00:00Z' });
		expect(byUrgency(waiting, failed)).toBeLessThan(0);
	});
});

describe('caseOrigin', () => {
	it('says who started a case from a finding', () => {
		expect(caseOrigin(make({ kind: 'finding', createdBy: 'Lena' }))).toBe(
			'from a finding, by Lena'
		);
		expect(caseOrigin(make({ kind: 'finding' }))).toBe('from a finding, on its own');
	});

	it('tells a review asked for from one that came from GitHub', () => {
		expect(caseOrigin(make({ kind: 'review', createdBy: 'Lena' }))).toBe('review asked by Lena');
		expect(caseOrigin(make({ kind: 'review' }))).toBe('pull request on GitHub');
	});

	it('falls back to Zunft for other kinds without an author', () => {
		expect(caseOrigin(make({ kind: 'task' }))).toBe('started by Zunft');
		expect(caseOrigin(make({ kind: 'task', createdBy: 'Jo' }))).toBe('started by Jo');
	});
});

describe('stageColor', () => {
	it('uses the agent colour for agent roles and ink for GitHub', () => {
		expect(stageColor('qa')).toBe('var(--agent-qa)');
		expect(stageColor('github')).toBe('var(--foreground)');
		expect(stageColor('')).toBe('var(--foreground)');
	});
});

describe('blocksAgent', () => {
	it('tells decisions an agent waits for from work that waits to leave', () => {
		const kinds = ['design', 'question', 'dependencies', 'holds', 'ack', 'fix', 'post'] as const;
		expect(kinds.filter((kind) => blocksAgent({ kind }))).toEqual([
			'design',
			'question',
			'dependencies',
			'holds'
		]);
	});
});

describe('gateFacts', () => {
	const gate = (g: object) => ({ ticketId: null, reviewId: null, ...g }) as unknown as CaseGate;

	it('adds up a change across its repositories, with the finding and QA', () => {
		const c = make({
			finding: { severity: 'high' },
			reviews: [],
			tickets: [
				{
					id: 't1',
					changeSet: {
						files: [{ path: 'a.go', added: 10, deleted: 2 }],
						repos: [{ files: [{ path: 'b.yaml', added: 6, deleted: 0 }] }],
						qa: { review: { verdict: 'approve' } }
					}
				}
			]
		});
		expect(gateFacts(c, gate({ ticketId: 't1' }))).toEqual({
			severity: 'high',
			files: 2,
			added: 16,
			deleted: 2,
			verdict: 'approve',
			comments: null
		});
	});

	it('takes the verdict and the comments of a review that waits to be posted', () => {
		const c = make({
			tickets: [],
			reviews: [{ id: 'r1', review: { verdict: 'request_changes', comments: [{}, {}, {}] } }]
		});
		const facts = gateFacts(c, gate({ reviewId: 'r1' }));
		expect(facts).toMatchObject({
			severity: null,
			files: 0,
			verdict: 'request_changes',
			comments: 3
		});
	});
});

describe('compress', () => {
	const ev = (e: object) => ({ role: 'engineer', who: 'Engineer', detail: '', ...e }) as CaseEvent;

	it('makes one line of a run that started and ended', () => {
		const lines = compress([
			ev({ at: '2026-01-01T10:05:00Z', text: 'finished', runId: 'r1' }),
			ev({ at: '2026-01-01T10:00:00Z', text: 'started work', runId: 'r1' }),
			ev({ at: '2026-01-01T09:59:00Z', text: 'opened the case', role: 'zunft' })
		]);
		expect(lines.map((l) => [l.text, l.since])).toEqual([
			['finished', '2026-01-01T10:00:00Z'],
			['opened the case', undefined]
		]);
	});

	it('keeps the start of a run that is still on', () => {
		const lines = compress([ev({ at: '2026-01-01T10:00:00Z', text: 'started work', runId: 'r1' })]);
		expect(lines.map((l) => l.text)).toEqual(['started work']);
	});

	it('counts runs that failed the same way one after the other', () => {
		const fail = (at: string, runId: string) => [
			ev({ at, text: 'failed', runId, detail: 'repo · clone failed' }),
			ev({ at, text: 'started work', runId, detail: 'repo' })
		];
		const lines = compress([
			...fail('2026-01-01T12:00:00Z', 'r3'),
			...fail('2026-01-01T11:00:00Z', 'r2'),
			...fail('2026-01-01T10:00:00Z', 'r1')
		]);
		expect(lines).toHaveLength(1);
		expect(lines[0]).toMatchObject({ text: 'failed', times: 3, at: '2026-01-01T12:00:00Z' });
	});
});

describe('stageStanding', () => {
	const stage = (s: object) => ({ note: '', role: 'github', ...s }) as unknown as CaseStage;

	it('says what the ticket in that stage does, not that agents are at work', () => {
		const c = make({
			reviews: [],
			tickets: [{ stage: 'ship', state: 'active', status: 'Pushing' }]
		});
		expect(stageStanding(c, stage({ name: 'ship', state: 'active' }))).toBe('Pushing');
	});

	it('prefers the note the server gave', () => {
		const c = make({
			reviews: [],
			tickets: [{ stage: 'ship', state: 'active', status: 'Pushing' }]
		});
		expect(stageStanding(c, stage({ name: 'ship', state: 'active', note: '1 of 2 done' }))).toBe(
			'1 of 2 done'
		);
	});

	it('falls back to the words of the state', () => {
		const c = make({ reviews: [], tickets: [] });
		expect(stageStanding(c, stage({ name: 'ship', state: 'active' }))).toBe('in progress');
		expect(stageStanding(c, stage({ name: 'verify', state: 'pending' }))).toBe('not yet');
	});
});

describe('itemSteps', () => {
	const of = (item: object, steps = taskSteps) =>
		itemSteps(item as Parameters<typeof itemSteps>[0], steps).map((s) => `${s.state}: ${s.words}`);

	it('has what is behind a task done, where it stands in its words, the rest still to come', () => {
		expect(of({ stage: 'ship', state: 'you', status: 'The change waits for your ack' })).toEqual([
			'done: done',
			'done: done',
			'you: The change waits for your ack'
		]);
		expect(
			of({ stage: 'implement', state: 'failed', status: 'The run ended without a result' })
		).toEqual(['failed: The run ended without a result', 'pending: not yet', 'pending: not yet']);
	});

	it('has every step done once the item is', () => {
		expect(of({ stage: 'done', state: 'done', status: 'Pushed' })).toEqual([
			'done: done',
			'done: done',
			'done: done'
		]);
	});

	it('falls back to the state when the case gives no words', () => {
		expect(of({ stage: 'review', state: 'active', status: '' }, reviewSteps)).toEqual([
			'active: in progress',
			'pending: not yet'
		]);
	});

	it('draws an agent’s step in the agent’s colour and GitHub’s in ink', () => {
		const steps = itemSteps({ stage: 'done', state: 'done', status: '' }, taskSteps);
		expect(steps.map((s) => s.color)).toEqual([
			'var(--agent-engineer)',
			'var(--agent-qa)',
			'var(--foreground)'
		]);
	});
});
