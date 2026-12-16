import { describe, expect, it } from 'vitest';
import type { Consult } from '#lib/api/client.js';
import { draftedBy } from '#lib/consults.js';

const consult = (c: object) => c as Consult;

describe('draftedBy', () => {
	it('names the agent and the engineer it drafted for', () => {
		expect(draftedBy(consult({ source: 'opencode', draftedBy: 'Lena' }))).toBe('opencode for Lena');
	});

	it('names the agent alone, or "an agent" when even that is unknown', () => {
		expect(draftedBy(consult({ source: 'opencode' }))).toBe('opencode');
		expect(draftedBy(consult({ source: '' }))).toBe('an agent');
		expect(draftedBy(consult({ source: '', draftedBy: 'Lena' }))).toBe('an agent for Lena');
	});
});
