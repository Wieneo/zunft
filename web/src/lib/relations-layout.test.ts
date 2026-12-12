import { describe, expect, it } from 'vitest';
import type { CatalogRepo, RepoLink } from '#lib/api/client.js';
import { hubMin, hubsOf } from '#lib/relations-layout.js';

const repos = (n: number) => Array.from({ length: n }, (_, i) => ({ id: `r${i}` }) as CatalogRepo);
const link = (from: string, to: string, status = 'confirmed') =>
	({ from, to, kind: 'calls', status }) as RepoLink;

// layoutMap needs ELK's web worker, which node has not; only hubsOf is tested here.
describe('hubsOf', () => {
	// r0 is linked with every other repository; the others only with r0.
	const star = (n: number) => Array.from({ length: n - 1 }, (_, i) => link('r0', `r${i + 1}`));

	it('marks a repository linked with many of the others', () => {
		expect([...hubsOf(repos(12), star(12))]).toEqual(['r0']);
	});

	it('needs more than hubMin neighbours', () => {
		expect(hubsOf(repos(hubMin), star(hubMin)).size).toBe(0);
		expect(hubsOf(repos(hubMin + 1), star(hubMin + 1)).has('r0')).toBe(true);
	});

	it('ignores hidden links, self links and links to repositories not on the map', () => {
		const links = [
			...star(12).map((l) => ({ ...l, status: 'hidden' })),
			link('r0', 'r0'),
			link('r0', 'elsewhere')
		] as RepoLink[];
		expect(hubsOf(repos(12), links).size).toBe(0);
	});

	it('counts a neighbour once however many links join them', () => {
		const doubled = [...star(12), ...star(12).map((l) => ({ ...l, kind: 'library' as const }))];
		expect(hubsOf(repos(12), doubled).has('r0')).toBe(true);
		const pair = [link('r0', 'r1'), link('r0', 'r1'), link('r1', 'r0')];
		expect(hubsOf(repos(2), pair).size).toBe(0);
	});

	it('is empty without links', () => {
		expect(hubsOf(repos(5), []).size).toBe(0);
	});
});
