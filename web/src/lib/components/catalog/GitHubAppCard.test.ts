// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/svelte';
import '@testing-library/jest-dom/vitest';
import GitHubAppCard from './GitHubAppCard.svelte';
import { queryState, resetQueryState } from '#lib/test/query.js';

// The App's state Settings shows (D128): configured or not, with its installations.
vi.mock('@tanstack/svelte-query', async () => {
	const { createQuery } = await import('#lib/test/query.js');
	return { createQuery, useQueryClient: () => ({ invalidateQueries: vi.fn() }) };
});
vi.mock('#lib/api/client.js', () => ({
	api: { POST: vi.fn(() => Promise.resolve({ data: null, response: { ok: true } })) },
	unwrap: async (call: Promise<unknown>) => await call
}));
vi.mock('svelte-sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

const { api } = vi.mocked(await import('#lib/api/client.js'));

afterEach(() => {
	cleanup();
	resetQueryState();
	vi.clearAllMocks();
});

describe('GitHubAppCard', () => {
	it('shows nothing to set up when no App is configured', async () => {
		render(GitHubAppCard);
		await screen.findByText(/No GitHub App yet/);
	});

	it('shows the App and where it is installed, and lists its installations on request', async () => {
		queryState['github-app'] = {
			configured: true,
			server: 'https://github.com',
			syncedAt: new Date().toISOString(),
			error: '',
			installations: [
				{
					org: 'pluscontainer',
					kind: 'Organization',
					selection: 'all',
					htmlURL: 'https://github.com/pluscontainer',
					repos: 26,
					error: ''
				}
			]
		};
		render(GitHubAppCard);
		await screen.findByText('pluscontainer');
		expect(screen.getByText(/organisation · all repositories/)).toBeInTheDocument();
		expect(screen.getByText(/26 repositories/)).toBeInTheDocument();
		await fireEvent.click(screen.getByRole('button', { name: 'List now' }));
		await vi.waitFor(() => expect(api.POST).toHaveBeenCalledWith('/api/sources/app/sync'));
	});
});
