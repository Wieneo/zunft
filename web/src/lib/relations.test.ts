import { describe, expect, it } from 'vitest';
import type { CatalogRepo, LinkEvidence } from '#lib/api/client.js';
import { groupOf, how, kindColor, marked, shortName, verb } from '#lib/relations.js';

describe('shortName', () => {
	it('drops the group from a repository name', () => {
		expect(shortName('payments/billing-api')).toBe('billing-api');
		expect(shortName('a/b/c')).toBe('c');
		expect(shortName('solo')).toBe('solo');
	});
});

describe('groupOf', () => {
	const repo = (name: string, source?: string) => ({ name, source }) as CatalogRepo;

	it('joins the git server and the path above the repository', () => {
		expect(groupOf(repo('platform/payments/billing', 'GitLab · platform'))).toBe(
			'GitLab · platform/payments'
		);
	});

	it('is just the server for a repository at the top', () => {
		expect(groupOf(repo('billing', 'GitHub · acme'))).toBe('GitHub');
	});

	it('names repositories added by hand', () => {
		expect(groupOf(repo('billing'))).toBe('Added by hand');
		expect(groupOf(repo('team/billing'))).toBe('Added by hand · team');
	});
});

describe('verb and kindColor', () => {
	it('reads a link from either end', () => {
		expect(verb('calls', true)).toBe('calls');
		expect(verb('calls', false)).toBe('is called by');
		expect(verb('deploys', false)).toBe('is deployed by');
	});

	it('has a fallback colour for an unknown kind', () => {
		expect(kindColor('nope' as never)).toBe('#6e6b8c');
	});
});

describe('how', () => {
	const evidence = (e: object) =>
		({ note: 'Reads its URL.', origin: 'agent', ...e }) as LinkEvidence;

	it('names who found it, where and at which commit', () => {
		expect(how(evidence({ repo: 'acme/web', commit: 'abcdef0123456789' }))).toBe(
			'Reads its URL, by the Indexer, in web at abcdef01'
		);
	});

	it('leaves out the origin for a person', () => {
		expect(how(evidence({ origin: 'human', note: 'Confirmed...' }))).toBe('Confirmed');
	});
});

describe('marked', () => {
	it('splits a line around the quote, ignoring case and quote marks', () => {
		expect(marked('call http://Ledger/api now', '"http://ledger/api"')).toEqual([
			'call ',
			'http://Ledger/api',
			' now'
		]);
	});

	it('returns the line whole when the quote is empty or absent', () => {
		expect(marked('some line')).toEqual(['some line', '', '']);
		expect(marked('some line', 'other')).toEqual(['some line', '', '']);
		expect(marked('some line', '  ')).toEqual(['some line', '', '']);
	});
});
