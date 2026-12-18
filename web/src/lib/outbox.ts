import type { QueryClient } from '@tanstack/svelte-query';
import { toast } from 'svelte-sonner';
import { api, unwrap, type OutboxItem } from '#lib/api/client.js';

function refresh(qc: QueryClient) {
	for (const key of [
		'work-item',
		'work-items',
		'outbox',
		'approvals-summary',
		'findings',
		'case',
		'cases',
		'runs'
	]) {
		void qc.invalidateQueries({ queryKey: [key] });
	}
}

/** Acks an outbox item; true if it went through. */
export async function ackOutbox(qc: QueryClient, item: OutboxItem): Promise<boolean> {
	try {
		await unwrap(api.POST('/api/outbox/{id}/ack', { params: { path: { id: item.id } } }));
		const review = item.kind === 'post_review';
		toast.success(
			item.status === 'failed'
				? `Acked again. Zunft retries ${review ? 'posting the review' : 'the push'}.`
				: review
					? 'Acked. Zunft posts the review on the pull request now.'
					: 'Acked. Zunft pushes the branch now.'
		);
		refresh(qc);
		return true;
	} catch (err) {
		toast.error(err instanceof Error ? err.message : String(err));
		return false;
	}
}

/**
 * Rejects an outbox item with a reason; true if it went through. With sendBack, the push of a
 * task's change goes back to the Engineer, who goes on from its commits with the reason (D136).
 */
export async function rejectOutbox(
	qc: QueryClient,
	item: OutboxItem,
	reason: string,
	sendBack = false
): Promise<boolean> {
	try {
		await unwrap(
			api.POST('/api/outbox/{id}/reject', {
				params: { path: { id: item.id } },
				body: { reason, sendBack }
			})
		);
		toast.success(
			item.kind === 'post_review'
				? 'Rejected. Nothing was posted.'
				: sendBack
					? 'Sent back. Nothing was pushed, and the Engineer goes on with your reason.'
					: 'Rejected. Nothing was pushed.'
		);
		refresh(qc);
		return true;
	} catch (err) {
		toast.error(err instanceof Error ? err.message : String(err));
		return false;
	}
}
