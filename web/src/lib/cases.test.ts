import { describe, expect, it } from 'vitest';
import type { Case } from '#lib/api/client.js';
import { byUrgency, caseOrigin, stageColor } from '#lib/cases.js';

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
