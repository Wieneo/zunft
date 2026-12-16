import { describe, expect, it } from 'vitest';
import type { ReviewComment } from '#lib/api/client.js';
import { bySeverity, fileMarks, parts, restWords, tally } from './reviews.js';

const c = (severity: string, path = 'a.go', line = 1): ReviewComment => ({
	path,
	line,
	severity,
	body: `${severity} at ${path}:${line}`
});

describe("QA's review, as a person reads it", () => {
	const comments = [
		c('minor', 'a.go', 1),
		c('nit', 'a.go', 2),
		c('blocker', 'chart.yaml', 3),
		c('major', 'a.go', 4),
		c('minor', 'b.go', 5),
		c('major', 'b_test.go', 6),
		c('nit', 'b_test.go', 7),
		c('minor', 'b.go', 8)
	];

	it('puts the gravest first and keeps the order within a severity', () => {
		expect(bySeverity(comments).map((x) => x.line)).toEqual([3, 4, 6, 1, 5, 8, 2, 7]);
	});

	it('counts each severity in words', () => {
		expect(tally(comments).map((t) => t.words)).toEqual([
			'1 blocker',
			'2 major',
			'3 minor',
			'2 nits'
		]);
		expect(tally([c('blocker'), c('blocker'), c('nit')]).map((t) => t.words)).toEqual([
			'2 blockers',
			'1 nit'
		]);
	});

	it('shows blockers and majors at once and keeps the rest behind a press', () => {
		const p = parts({ comments, missingTests: ['one', 'two'] });
		expect(p.first.map((x) => x.line)).toEqual([3, 4, 6]);
		expect(p.rest.map((x) => x.line)).toEqual([1, 5, 8, 2, 7]);
		expect(p.testsFold).toBe(true);
		expect(restWords(p.rest, 2)).toBe('3 minor, 2 nits, 2 missing tests');
	});

	it('shows the first three where nothing is grave', () => {
		const mild = [
			c('minor', 'a.go', 1),
			c('nit', 'a.go', 2),
			c('minor', 'a.go', 3),
			c('nit', 'a.go', 4),
			c('nit', 'a.go', 5),
			c('nit', 'a.go', 6)
		];
		const p = parts({ comments: mild, missingTests: [] });
		expect(p.first.map((x) => x.line)).toEqual([1, 3, 2]);
		expect(p.rest).toHaveLength(3);
	});

	it('keeps nothing back when little is left over', () => {
		const p = parts({ comments: [c('major'), c('minor'), c('nit')], missingTests: [] });
		expect(p.first).toHaveLength(3);
		expect(p.rest).toHaveLength(0);
		expect(parts({ comments: [c('major')], missingTests: ['one', 'two'] }).testsFold).toBe(false);
	});

	it('says at each file of the diff what QA found there', () => {
		const marks = fileMarks({ comments });
		expect(marks['chart.yaml']).toEqual({ words: 'QA · 1 blocker', severity: 'blocker' });
		expect(marks['a.go']).toEqual({ words: 'QA · 1 major and 2 more', severity: 'major' });
		expect(marks['b.go']).toEqual({ words: 'QA · 2 comments', severity: 'minor' });
	});
});
