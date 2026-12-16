import { describe, expect, it } from 'vitest';
import type { DependencyRequest } from '#lib/api/client.js';
import { fileDiff, settledText, whyWaiting } from '#lib/dependencies.js';

const request = (r: object) => r as DependencyRequest;

describe('fileDiff', () => {
	it('headers a changed file against its old version', () => {
		expect(fileDiff('go.mod', 'changed', '@@ -1 +1 @@')).toBe(
			'--- a/go.mod\n+++ b/go.mod\n@@ -1 +1 @@'
		);
	});

	it('diffs a new file against /dev/null', () => {
		expect(fileDiff('go.sum', 'new', '+x')).toMatch(/^--- \/dev\/null\n\+\+\+ b\/go.sum\n/);
	});
});

describe('whyWaiting', () => {
	it('says both reasons, or the one that applies', () => {
		const changes = [{ change: 'changed' }];
		expect(whyWaiting(request({ changes, commandApproved: false }))).toMatch(/new.*files differ/);
		expect(whyWaiting(request({ changes, commandApproved: true }))).toBe(
			'The files differ from the base commit.'
		);
		expect(
			whyWaiting(request({ changes: [{ change: 'unchanged' }], commandApproved: false }))
		).toBe('The command is new for this repository.');
	});
});

describe('settledText', () => {
	it('tells a request that goes through from one that is not run', () => {
		const other = (outcome: string) => ({ outcome }) as DependencyRequest['settles'][number];
		expect(settledText(other('approved'))).toMatch(/^goes through with it/);
		expect(settledText(other('replaced'))).toMatch(/^isn't run/);
	});
});
