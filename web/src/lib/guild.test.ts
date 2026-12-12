import { describe, expect, it } from 'vitest';
import type { RunItem } from '#lib/api/client.js';
import { agents } from '#lib/agents.js';
import { agentStates } from '#lib/guild.js';

const run = (r: object) => r as RunItem;

describe('agentStates', () => {
	const runs = [
		run({ id: '1', role: 'engineer', status: 'queued', createdAt: '2026-01-01' }),
		run({
			id: '2',
			role: 'engineer',
			status: 'running',
			createdAt: '2026-01-02',
			startedAt: '2026-01-03'
		}),
		run({
			id: '3',
			role: 'engineer',
			status: 'running',
			createdAt: '2026-01-01',
			startedAt: '2026-01-02'
		}),
		run({ id: '4', role: 'engineer', status: 'succeeded', createdAt: '2025-12-01' }),
		run({ id: '5', role: 'qa', status: 'failed', createdAt: '2025-12-01' })
	];

	it('has one entry per agent, even without runs', () => {
		const states = agentStates([]);
		expect(states.map((s) => s.role)).toEqual(agents.map((a) => a.role));
		expect(states.every((s) => s.active.length === 0 && !s.last)).toBe(true);
	});

	it('lists running runs by start, longest first, then the queued ones', () => {
		const eng = agentStates(runs).find((s) => s.role === 'engineer')!;
		expect(eng.active.map((r) => r.id)).toEqual(['3', '2', '1']);
		expect(eng).toMatchObject({ running: 2, queued: 1 });
		expect(eng.last?.id).toBe('4');
	});

	it('keeps an agent with only finished runs idle', () => {
		const qa = agentStates(runs).find((s) => s.role === 'qa')!;
		expect(qa).toMatchObject({ running: 0, queued: 0 });
		expect(qa.last?.id).toBe('5');
	});
});
