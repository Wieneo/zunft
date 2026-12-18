// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/svelte';
import '@testing-library/jest-dom/vitest';
import OutboxDetail from './OutboxDetail.svelte';
import type { OutboxItem } from '#lib/api/client.js';

// Rejecting a push (D136): the reason goes back to the Engineer with the change, or the change
// is dropped. The button says which.
const methods = vi.hoisted(() => ({ post: vi.fn(() => Promise.resolve({})) }));
vi.mock('@tanstack/svelte-query', async () => {
	const { createQuery } = await import('#lib/test/query.js');
	return { createQuery, useQueryClient: () => ({ invalidateQueries: vi.fn() }) };
});
vi.mock('#lib/api/client.js', () => ({
	api: { POST: methods.post, GET: vi.fn() },
	unwrap: async (call: Promise<unknown>) => await call
}));
vi.mock('$app/paths', () => ({ resolve: (id: string) => id }));
vi.mock('$app/state', () => ({ page: { params: {}, url: new URL('http://localhost/') } }));
vi.mock('svelte-sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

afterEach(() => {
	cleanup();
	vi.clearAllMocks();
});

const item = {
	id: 'item-1',
	kind: 'push_change_set',
	status: 'pending',
	target: 'payments-api',
	createdAt: '2026-12-18T10:00:00Z'
} as unknown as OutboxItem;

async function rejectWith(button: string) {
	render(OutboxDetail, { item });
	await fireEvent.click(screen.getByRole('button', { name: 'Reject' }));
	await fireEvent.input(screen.getByLabelText('Why not?'), {
		target: { value: 'The fix belongs in the caller.' }
	});
	await fireEvent.click(screen.getByRole('button', { name: button }));
}

describe('OutboxDetail', () => {
	it('sends a rejected change back to the Engineer with the reason', async () => {
		await rejectWith('Send back to the Engineer');
		await vi.waitFor(() =>
			expect(methods.post).toHaveBeenCalledWith('/api/outbox/{id}/reject', {
				params: { path: { id: 'item-1' } },
				body: { reason: 'The fix belongs in the caller.', sendBack: true }
			})
		);
	});

	it('drops a rejected change when asked to', async () => {
		await rejectWith('Drop the change');
		await vi.waitFor(() =>
			expect(methods.post).toHaveBeenCalledWith('/api/outbox/{id}/reject', {
				params: { path: { id: 'item-1' } },
				body: { reason: 'The fix belongs in the caller.', sendBack: false }
			})
		);
	});
});
