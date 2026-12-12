import { createQuery } from '@tanstack/svelte-query';
import { approvalsSummaryQuery, consultsQuery, newFindingsQuery } from '#lib/queries.js';

// The numbers in the menu: decisions that wait in Work, and knowledge that waits for a review.
// Call it while a component initialises.
export function navCounts() {
	const summary = createQuery(() => approvalsSummaryQuery());
	const findings = createQuery(() => newFindingsQuery());
	const consults = createQuery(() => consultsQuery());
	return {
		/** Designs, pushes, reviews, questions, dependencies and consults that wait for a person,
		 *  and the viewer's own consult drafts that the checks blocked (D106): what Work's Needs you
		 *  shows. */
		get decisions() {
			const s = summary.data;
			const mine = (consults.data ?? []).filter((c) => c.status === 'blocked' && c.mine).length;
			return (s ? s.outbox + s.consults + s.dependencies + s.questions + s.designs : 0) + mine;
		},
		/** New findings no case covers yet. */
		get findings() {
			return (findings.data ?? []).filter((f) => !f.task).length;
		},
		/** Proposed memories and catalog guesses. */
		get review() {
			const s = summary.data;
			return s ? s.memory + s.catalog : 0;
		}
	};
}
