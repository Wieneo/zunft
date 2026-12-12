import { describe, expect, it } from 'vitest';
import { agentOf } from '#lib/agents.js';

describe('agentOf', () => {
	it('finds a known role', () => {
		expect(agentOf('qa').name).toBe('QA');
	});

	it('gives an unknown role the Engineer look under its own name', () => {
		const a = agentOf('mystery');
		expect(a.name).toBe('mystery');
		expect(a.icon).toBe(agentOf('engineer').icon);
	});
});
