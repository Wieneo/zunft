import type { QueryClient } from '@tanstack/svelte-query';
import { toast } from 'svelte-sonner';
import { api, unwrap } from '#lib/api/client.js';

// The Engineer's questions (D100): answering one starts a run that continues the task from the
// commits of the run that asked, with the question and the answer in its briefing.

/** Answers the question a change set asks; true if it went through. */
export async function answerQuestion(
	qc: QueryClient,
	changeSetId: string,
	answer: string
): Promise<boolean> {
	try {
		await unwrap(
			api.POST('/api/change-sets/{id}/answer', {
				params: { path: { id: changeSetId } },
				body: { answer }
			})
		);
		toast.success('Answered. The Engineer continues the task in a new run.');
		for (const key of [
			'engineer-questions',
			'approvals-summary',
			'work-item',
			'work-items',
			'change-set',
			'runs'
		]) {
			void qc.invalidateQueries({ queryKey: [key] });
		}
		return true;
	} catch (err) {
		toast.error(err instanceof Error ? err.message : String(err));
		return false;
	}
}
