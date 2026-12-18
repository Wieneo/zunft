import type { QueryClient } from '@tanstack/svelte-query';
import { toast } from 'svelte-sonner';
import { api, unwrap } from '#lib/api/client.js';

// A person's input on a task (D136): it sends the task back to the Engineer wherever it stands.
// A run that is working on the task is stopped, a push that waits for an ack is taken back, and
// a new run goes on from the task's commits with the text.

/** Sends a task back to the Engineer with what a person asks for; true if it went through. */
export async function giveInput(qc: QueryClient, taskId: string, text: string): Promise<boolean> {
	try {
		const run = await unwrap(
			api.POST('/api/work-items/{id}/input', { params: { path: { id: taskId } }, body: { text } })
		);
		toast.success(
			run.reason === 'answer'
				? 'Answered. The Engineer continues the task in a new run.'
				: 'Sent back. The Engineer goes on with your input in a new run.'
		);
		for (const key of [
			'case',
			'cases',
			'runs',
			'outbox',
			'approvals-summary',
			'engineer-questions',
			'work-item',
			'work-items',
			'change-set'
		]) {
			void qc.invalidateQueries({ queryKey: [key] });
		}
		return true;
	} catch (err) {
		toast.error(err instanceof Error ? err.message : String(err));
		return false;
	}
}
