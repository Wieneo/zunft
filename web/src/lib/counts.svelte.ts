import { createQuery } from '@tanstack/svelte-query';
import { approvalsSummaryQuery, newFindingsQuery } from '#lib/queries.js';

// The numbers in the menu: decisions that wait in Work, and knowledge that waits for a review.
// Call it while a component initialises.
export function navCounts() {
	const summary = createQuery(() => approvalsSummaryQuery());
	const findings = createQuery(() => newFindingsQuery());
	return {
		/** Design, pushes, reviews, questions and dependencies that wait for a person: what
		 *  Work's Needs you shows. */
		get decisions() {
			const s = summary.data;
			return s ? s.outbox + s.dependencies + s.questions + s.designs : 0;
		},
		/** New findings no case covers yet. */
		get findings() {
			return (findings.data ?? []).filter((f) => !f.task).length;
		},
		/** Proposed memories, disputed memories and catalog guesses. */
		get review() {
			const s = summary.data;
			return s ? s.memory + s.refusals + s.catalog : 0;
		}
	};
}
