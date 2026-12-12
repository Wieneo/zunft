import { describe, expect, it } from 'vitest';
import type { Finding } from '#lib/api/client.js';
import { findingChoices, findingStanding } from '#lib/findings.js';

const f = (status: string, task = false) =>
	({ status, task: task ? { id: 't' } : undefined }) as unknown as Finding;

describe('findingStanding', () => {
	it('tells a finding a case took on from one set aside, though both are acknowledged', () => {
		expect(findingStanding(f('acknowledged', true))).toBe('in a case');
		expect(findingStanding(f('acknowledged'))).toBe('not for now');
	});

	it('says a new one has no case yet, unless Zunft already started a fix', () => {
		expect(findingStanding(f('new'))).toBe('no case yet');
		expect(findingStanding(f('new', true))).toBe('in a case');
	});

	it('names a decided one by its status, whatever task it had', () => {
		expect(findingStanding(f('resolved', true))).toBe('resolved');
		expect(findingStanding(f('dismissed'))).toBe('dismissed');
	});
});

describe('findingChoices', () => {
	it('asks for a note where one is needed, and sets the status the API knows', () => {
		expect(findingChoices.later).toMatchObject({ status: 'acknowledged', required: true });
		expect(findingChoices.dismissed).toMatchObject({ status: 'dismissed', required: true });
		expect(findingChoices.resolved).toMatchObject({ status: 'resolved', required: false });
	});
});
