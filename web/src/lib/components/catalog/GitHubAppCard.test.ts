// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/svelte';
import '@testing-library/jest-dom/vitest';
import GitHubAppCard from './GitHubAppCard.svelte';
import { queryState, resetQueryState } from '#lib/test/query.js';

// The App's state Settings shows (D128): configured or not, with its installations.
const methods = vi.hoisted(() => {
	const ok = () => Promise.resolve({ data: null, response: { ok: true } });
	return { post: vi.fn(ok) };
});
vi.mock('@tanstack/svelte-query', async () => {
	const { createQuery } = await import('#lib/test/query.js');
	return { createQuery, useQueryClient: () => ({ invalidateQueries: vi.fn() }) };
});
vi.mock('#lib/api/client.js', () => ({
	api: { POST: methods.post },
	unwrap: async (call: Promise<unknown>) => await call
}));
vi.mock('svelte-sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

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
		await vi.waitFor(() => expect(methods.post).toHaveBeenCalledWith('/api/sources/app/sync'));
	});

	it("waits for the first listing, and says the App isn't installed anywhere yet", async () => {
		queryState['github-app'] = {
			configured: true,
			server: 'https://github.com',
			syncedAt: null,
			error: '',
			installations: []
		};
		render(GitHubAppCard);
		await screen.findByText('Listing…');
		expect(screen.getByText(/isn't installed anywhere yet/)).toBeInTheDocument();
	});

	it('shows why a listing failed', async () => {
		queryState['github-app'] = {
			configured: true,
			server: 'https://github.com',
			syncedAt: null,
			error: 'rate limited',
			installations: []
		};
		render(GitHubAppCard);
		await screen.findByText('Listing failed: rate limited');
	});

	it('shows why one installation failed, and counts another', async () => {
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
				},
				{
					org: 'someone',
					kind: 'User',
					selection: 'selected',
					htmlURL: 'https://github.com/someone',
					repos: 0,
					error: 'permission denied'
				}
			]
		};
		render(GitHubAppCard);
		await screen.findByText('someone');
		expect(screen.getByText(/person · selected repositories/)).toBeInTheDocument();
		expect(screen.getByText(/Listing failed/)).toHaveAttribute('title', 'permission denied');
		expect(screen.getByText(/26 repositories/)).toBeInTheDocument();
	});
});
