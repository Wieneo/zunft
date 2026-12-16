import type { Review, ReviewComment } from '#lib/api/client.js';

// QA's review, read the way a person decides on it: the gravest comments first, how many there
// are of each kind, and which of them to show before the rest.

export const severities = ['blocker', 'major', 'minor', 'nit'] as const;
export type Severity = (typeof severities)[number];

const rank = (c: ReviewComment) => {
	const i = severities.indexOf(c.severity as Severity);
	return i < 0 ? severities.length : i;
};

/** The comments, gravest first; within a severity in QA's order, which is by importance. */
export function bySeverity(comments: ReviewComment[]): ReviewComment[] {
	return comments
		.map((c, i) => ({ c, i }))
		.sort((a, b) => rank(a.c) - rank(b.c) || a.i - b.i)
		.map((x) => x.c);
}

const noun = (s: Severity, n: number) =>
	s === 'blocker'
		? n === 1
			? 'blocker'
			: 'blockers'
		: s === 'nit'
			? n === 1
				? 'nit'
				: 'nits'
			: s;

/** How many comments there are of each severity, gravest first: "1 blocker", "2 major", … */
export function tally(comments: ReviewComment[]): { severity: Severity; words: string }[] {
	return severities
		.map((s) => ({ severity: s, n: comments.filter((c) => c.severity === s).length }))
		.filter((x) => x.n > 0)
		.map((x) => ({ severity: x.severity, words: `${x.n} ${noun(x.severity, x.n)}` }));
}

/** What a review shows at once, and what it keeps behind a press: its blockers and majors come
 *  first, or its first three comments where it has neither. Where little is left over (two
 *  things or fewer, missing tests counted), nothing is kept back. */
export function parts(review: Pick<Review, 'comments' | 'missingTests'>): {
	first: ReviewComment[];
	rest: ReviewComment[];
	testsFold: boolean;
} {
	const sorted = bySeverity(review.comments);
	const grave = sorted.filter((c) => c.severity === 'blocker' || c.severity === 'major');
	const first = grave.length ? grave : sorted.slice(0, 3);
	const rest = sorted.slice(first.length);
	if (rest.length + review.missingTests.length <= 2)
		return { first: sorted, rest: [], testsFold: false };
	return { first, rest, testsFold: review.missingTests.length > 0 };
}

/** What the press for the rest of a review says is behind it: "3 minor, 2 nits, 2 missing tests". */
export function restWords(rest: ReviewComment[], missingTests: number): string {
	const words = tally(rest).map((t) => t.words);
	if (missingTests) words.push(`${missingTests} missing ${missingTests === 1 ? 'test' : 'tests'}`);
	return words.join(', ');
}

/** For each file QA commented on, what to say at its place in the diff: its gravest comments
 *  by name ("QA · 1 blocker and 2 more"), or just how many ("QA · 2 comments"). */
export function fileMarks(
	review: Pick<Review, 'comments'>
): Record<string, { words: string; severity: Severity }> {
	const out: Record<string, { words: string; severity: Severity }> = {};
	for (const path of new Set(review.comments.map((c) => c.path))) {
		const own = bySeverity(review.comments.filter((c) => c.path === path));
		const top = (own[0].severity as Severity) ?? 'minor';
		const same = own.filter((c) => c.severity === top).length;
		const more = own.length - same;
		const words =
			top === 'blocker' || top === 'major'
				? `QA · ${same} ${noun(top, same)}${more ? ` and ${more} more` : ''}`
				: `QA · ${own.length} ${own.length === 1 ? 'comment' : 'comments'}`;
		out[path] = { words, severity: top };
	}
	return out;
}
