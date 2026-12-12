import { describe, expect, it } from 'vitest';
import type { RunItem } from '#lib/api/client.js';
import { runPhase, runTitle } from '#lib/runs.js';

const run = (r: object) => r as RunItem;

describe('runTitle', () => {
	it('prefers the task, then the review, then the role', () => {
		expect(runTitle(run({ role: 'engineer', repo: 'a/b', workItemTitle: 'Fix it' }))).toBe(
			'Fix it'
		);
		expect(runTitle(run({ role: 'qa', repo: 'a/b', reviewRequestTitle: 'Add x' }))).toBe(
			'Review: Add x'
		);
		expect(runTitle(run({ role: 'indexer', repo: 'a/b' }))).toBe('Summary of a/b');
		expect(runTitle(run({ role: 'auditor', repo: 'a/b' }))).toBe('Audit of a/b');
		expect(runTitle(run({ role: 'architect', repo: 'a/b' }))).toBe('a/b');
		expect(runTitle(run({ role: 'architect', repo: 'a/b', designTitle: 'Greet by name' }))).toBe(
			'Design: Greet by name'
		);
		// The Auditor checking one finding again isn't an audit of the repository.
		expect(runTitle(run({ role: 'auditor', repo: 'a/b', findingTitle: 'No probes' }))).toBe(
			'Check: No probes'
		);
	});
});

describe('runPhase', () => {
	it('walks from queued through starting and working to reporting', () => {
		expect(runPhase(run({ status: 'queued' }))).toBe('queued');
		expect(runPhase(run({ status: 'running' }))).toBe('starting');
		expect(runPhase(run({ status: 'running', startedAt: 't' }))).toBe('working');
		expect(runPhase(run({ status: 'running', startedAt: 't', submittedAt: 't' }))).toBe(
			'reporting'
		);
	});

	it('is done for any other status', () => {
		expect(runPhase(run({ status: 'failed' }))).toBe('done');
	});
});
