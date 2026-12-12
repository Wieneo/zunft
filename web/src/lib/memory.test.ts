import { describe, expect, it } from 'vitest';
import type { MemoryEntry } from '#lib/api/client.js';
import { scopeLabel, sourceLinks } from '#lib/memory.js';

const entry = (e: object) => e as MemoryEntry;

describe('scopeLabel', () => {
	it('names the repo of a repo-scoped entry', () => {
		expect(scopeLabel(entry({ scope: 'repo', scopeRef: 'acme/web' }))).toBe('Repo · acme/web');
		expect(scopeLabel(entry({ scope: 'team' }))).toBe('Team');
		expect(scopeLabel(entry({ scope: 'global' }))).toBe('Global');
	});

	it('treats anything else as personal', () => {
		expect(scopeLabel(entry({ scope: 'personal' }))).toBe('Personal');
		expect(scopeLabel(entry({ scope: 'mystery' }))).toBe('Personal');
	});
});

describe('sourceLinks', () => {
	it('labels a link by the last part of its path', () => {
		const href = 'https://acme.atlassian.net/browse/PAY-12';
		expect(sourceLinks(entry({ sourceLinks: [href] }))).toEqual([{ href, label: 'PAY-12' }]);
	});

	it('falls back to the host when the path is empty', () => {
		expect(sourceLinks(entry({ sourceLinks: ['https://example.com/'] }))[0].label).toBe(
			'example.com'
		);
	});

	it('drops anything that is not an http link, and copes with no links', () => {
		expect(
			sourceLinks(entry({ sourceLinks: ['javascript:alert(1)', 'file:///etc/passwd'] }))
		).toEqual([]);
		expect(sourceLinks(entry({}))).toEqual([]);
	});
});
