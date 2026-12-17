// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/svelte';
import '@testing-library/jest-dom/vitest';
import SourcesCard from './SourcesCard.svelte';
import { queryState, resetQueryState } from '#lib/test/query.js';

// The queries resolve to queryState (test/query.js); the App (D128) makes the token optional.
vi.mock('@tanstack/svelte-query', async () => {
	const { createQuery } = await import('#lib/test/query.js');
	return { createQuery, useQueryClient: () => ({ invalidateQueries: vi.fn() }) };
});
vi.mock('#lib/api/client.js', () => ({
	api: {
		POST: vi.fn(() => Promise.resolve({ data: {}, response: { ok: true } })),
		PATCH: vi.fn(),
		DELETE: vi.fn(),
		GET: vi.fn()
	},
	unwrap: async (call: Promise<unknown>) => await call
}));
vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('$app/state', () => ({ page: { url: new URL('http://localhost/settings/sources') } }));
vi.mock('svelte-sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

// The mocked api, so the handler calls can be asserted.
const { api } = vi.mocked(await import('#lib/api/client.js'));

afterEach(() => {
	cleanup();
	resetQueryState();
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
		await vi.waitFor(() => expect(api.POST).toHaveBeenCalled());
		const [path, body] = (api.POST as ReturnType<typeof vi.fn>).mock.calls[0] as [
			string,
			{ body: Record<string, unknown> }
		];
		expect(path).toBe('/api/sources');
		expect(body.body).toMatchObject({ kind: 'github', scope: 'pluscontainer', token: '' });
	});
});
