import { describe, expect, it } from 'vitest';
import { movedTo } from '#lib/moved.js';

describe('movedTo', () => {
	it('sends the old home and inbox to Work', () => {
		expect(movedTo('/')).toBe('/work');
		expect(movedTo('/inbox')).toBe('/work');
		expect(movedTo('/approvals/abc')).toBe('/work/abc');
	});

	it('keeps the rest of the path', () => {
		expect(movedTo('/runs/123')).toBe('/guild/runs/123');
		expect(movedTo('/catalog/sources/x')).toBe('/settings/sources/x');
	});

	it('tells a single work item from the list and the tickets', () => {
		expect(movedTo('/work-items/abc')).toBe('/work/reviews/abc');
		expect(movedTo('/work-items/tickets')).toBe('/work/tasks');
		expect(movedTo('/work-items')).toBe('/work');
	});

	it('sends the catalogue root to repos but its other pages to knowledge', () => {
		expect(movedTo('/catalog')).toBe('/knowledge/repos');
		expect(movedTo('/catalog/services')).toBe('/knowledge/services');
	});

	it('sends knowledge to confirm to its tab in Work', () => {
		expect(movedTo('/knowledge/review')).toBe('/work?tab=confirm');
	});

	it('sends the services to their view of the repositories', () => {
		expect(movedTo('/knowledge/services')).toBe('/knowledge/repos?view=services');
	});

	it('only matches whole path segments, and leaves current pages alone', () => {
		expect(movedTo('/runsheet')).toBeNull();
		expect(movedTo('/work')).toBeNull();
		expect(movedTo('/guild/runs')).toBeNull();
	});
});
