// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/svelte';
import '@testing-library/jest-dom/vitest';
import SourcesCard from './SourcesCard.svelte';
import { queryState, resetQueryState } from '#lib/test/query.js';

// The queries resolve to queryState (test/query.js); the App (D128) makes the token optional.
const pageUrl = vi.hoisted(() => new URL('http://localhost/settings/sources'));
const methods = vi.hoisted(() => {
	const ok = () => Promise.resolve({ data: {}, response: { ok: true } });
	return { post: vi.fn(ok), patch: vi.fn(ok), del: vi.fn(ok), get: vi.fn(ok) };
});
vi.mock('@tanstack/svelte-query', async () => {
	const { createQuery } = await import('#lib/test/query.js');
	return { createQuery, useQueryClient: () => ({ invalidateQueries: vi.fn() }) };
});
vi.mock('#lib/api/client.js', () => ({
	api: { POST: methods.post, PATCH: methods.patch, DELETE: methods.del, GET: methods.get },
	unwrap: async (call: Promise<unknown>) => await call
}));
vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('$app/state', () => ({ page: { url: pageUrl } }));
vi.mock('svelte-sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

afterEach(() => {
	cleanup();
	resetQueryState();
	pageUrl.search = '';
	vi.clearAllMocks();
});

describe('SourcesCard', () => {
	const appSource = {
		id: '1',
		kind: 'github',
		url: 'https://github.com',
		scope: 'pluscontainer',
		hasToken: false,
		tokenHint: '',
		app: true,
		includes: [],
		excludes: [],
		repos: 26,
		archived: 0,
		syncedAt: new Date().toISOString(),
		syncError: '',
		createdAt: new Date().toISOString()
	};

	it('marks a source the GitHub App lists', async () => {
		queryState.sources = [appSource];
		render(SourcesCard);
		await screen.findByText(/26 repositories · listed by the GitHub App/);
	});

	it('lets a GitHub source be added without a token when the App covers it', async () => {
		queryState['github-app'] = {
			configured: true,
			server: 'https://github.com',
			syncedAt: null,
			error: '',
			installations: []
		};
		render(SourcesCard);
		await fireEvent.click(screen.getByRole('button', { name: 'Add a git server' }));
		await screen.findByText(/Leave it empty and the GitHub App lists this organisation/);
		await fireEvent.input(screen.getByLabelText('Organisation'), {
			target: { value: 'pluscontainer' }
		});
		const form = screen.getByRole('dialog').querySelector('form');
		if (!form) throw new Error('no add-source form');
		await fireEvent.submit(form);
		await vi.waitFor(() => expect(methods.post).toHaveBeenCalled());
		const [path, body] = methods.post.mock.calls[0] as unknown as [
			string,
			{ body: Record<string, unknown> }
		];
		expect(path).toBe('/api/sources');
		expect(body.body).toMatchObject({ kind: 'github', scope: 'pluscontainer', token: '' });
	});

	it('opens the add dialog from the address', async () => {
		pageUrl.search = '?add=1';
		render(SourcesCard);
		await screen.findByLabelText('Organisation');
	});

	it('lists a source on demand', async () => {
		queryState.sources = [appSource];
		render(SourcesCard);
		await screen.findByText(/26 repositories/);
		await fireEvent.click(screen.getAllByRole('button', { name: 'List now' })[0]);
		await vi.waitFor(() =>
			expect(methods.post).toHaveBeenCalledWith('/api/sources/{id}/sync', expect.anything())
		);
	});

	it("edits a source's token and filters", async () => {
		queryState.sources = [appSource];
		render(SourcesCard);
		await screen.findByText(/26 repositories/);
		await fireEvent.click(screen.getByRole('button', { name: 'Edit' }));
		await fireEvent.input(screen.getByLabelText('New token'), { target: { value: 'ghp_new' } });
		const form = screen.getByRole('dialog').querySelector('form');
		if (!form) throw new Error('no edit-source form');
		await fireEvent.submit(form);
		await vi.waitFor(() => expect(methods.patch).toHaveBeenCalled());
		const [path, body] = methods.patch.mock.calls[0] as unknown as [
			string,
			{ body: Record<string, unknown> }
		];
		expect(path).toBe('/api/sources/{id}');
		expect(body.body.token).toBe('ghp_new');
	});

	it('removes a source after confirming', async () => {
		queryState.sources = [appSource];
		render(SourcesCard);
		await screen.findByText(/26 repositories/);
		await fireEvent.click(screen.getAllByRole('button', { name: 'Remove' })[0]);
		const confirm = await screen.findByRole('dialog');
		await fireEvent.click(within(confirm).getByRole('button', { name: 'Remove' }));
		await vi.waitFor(() =>
			expect(methods.del).toHaveBeenCalledWith('/api/sources/{id}', expect.anything())
		);
	});
});
