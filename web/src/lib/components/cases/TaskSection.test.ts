// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/svelte';
import '@testing-library/jest-dom/vitest';
import TaskSection from './TaskSection.svelte';
import type { CaseGate, CaseTicket } from '#lib/api/client.js';

// A person's input on a task (D136): the form on the task, when it shows, and what it sends.
const methods = vi.hoisted(() => ({
	post: vi.fn(() => Promise.resolve({ reason: 'input' }))
}));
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

const run = { id: 'run-1', status: 'succeeded', reason: 'start', role: 'engineer' };
function task(over: Record<string, unknown> = {}): CaseTicket {
	return {
		id: 'task-1',
		title: 'Show cents',
		description: '',
		base: 'main',
		repo: { name: 'payments-api' },
		automatic: false,
		latestRun: run,
		changeSet: null,
		pullRequest: null,
		pullRequests: [],
		inputs: [],
		outbox: null,
		stage: 'ship',
		state: 'you',
		status: 'The change waits for your ack',
		...over
	} as unknown as CaseTicket;
}
const ack = [{ kind: 'ack', ticketId: 'task-1', id: 'item-1' }] as unknown as CaseGate[];

describe('TaskSection', () => {
	it('sends the task back to the Engineer with what a person writes', async () => {
		render(TaskSection, { t: task(), gates: ack, open: true });
		// What sending it back does to what is going on, said before it is sent.
		expect(screen.getByText(/The push that waits for your ack is taken back/)).toBeInTheDocument();
		const send = screen.getByRole('button', { name: 'Send back' });
		expect(send).toBeDisabled();
		await fireEvent.input(screen.getByLabelText('Send it back to the Engineer'), {
			target: { value: 'Round to cents, not to euros.' }
		});
		expect(send).toBeEnabled();
		await fireEvent.click(send);
		await vi.waitFor(() =>
			expect(methods.post).toHaveBeenCalledWith('/api/work-items/{id}/input', {
				params: { path: { id: 'task-1' } },
				body: { text: 'Round to cents, not to euros.' }
			})
		);
	});

	it('says that a run at work is stopped', () => {
		render(TaskSection, {
			t: task({ latestRun: { ...run, status: 'running' }, state: 'active' }),
			gates: [],
			open: true
		});
		expect(screen.getByText(/The run that is working on it now is stopped/)).toBeInTheDocument();
	});

	it('lists what people asked for, newest first', () => {
		const inputs = [
			{
				id: 'i1',
				runId: 'r2',
				by: 'Lena',
				text: 'Round to cents.',
				rejectedPush: false,
				createdAt: '2026-12-18T10:00:00Z'
			},
			{
				id: 'i2',
				runId: 'r3',
				by: '',
				text: 'The fix belongs in the caller.',
				rejectedPush: true,
				createdAt: '2026-12-18T11:00:00Z'
			}
		];
		render(TaskSection, { t: task({ inputs }), gates: [], open: true });
		const items = screen.getAllByRole('listitem').map((li) => li.textContent ?? '');
		const first = items.findIndex((x) => x.includes('The fix belongs in the caller.'));
		const second = items.findIndex((x) => x.includes('Round to cents.'));
		expect(first).toBeGreaterThanOrEqual(0);
		expect(second).toBeGreaterThan(first);
		expect(items[first]).toMatch(/Someone\s+rejected the push and sent it back/);
		expect(items[second]).toMatch(/Lena\s+sent the task back/);
	});

	it('offers no input before the Engineer started, once the change is merged, or while the Engineer asks', () => {
		const none = () => expect(screen.queryByRole('button', { name: 'Send back' })).toBeNull();
		render(TaskSection, { t: task({ latestRun: null }), gates: [], open: true });
		none();
		cleanup();
		const merged = { id: 'pr-1', number: 12, state: 'merged', url: '', title: '', conflicts: [] };
		render(TaskSection, {
			t: task({ pullRequest: merged, pullRequests: [merged] }),
			gates: [],
			open: true
		});
		none();
		cleanup();
		// The answer to the question is the way then, on the decision below.
		const asks = [{ kind: 'question', ticketId: 'task-1', id: 'cs-1' }] as unknown as CaseGate[];
		render(TaskSection, { t: task(), gates: asks, open: true });
		none();
	});
});
