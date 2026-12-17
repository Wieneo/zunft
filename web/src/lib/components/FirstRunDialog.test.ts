// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import '@testing-library/jest-dom/vitest';
import FirstRunDialog from './FirstRunDialog.svelte';
import { queryState, resetQueryState } from '#lib/test/query.js';

// @tanstack/svelte-query is mocked (test/query.js): the queries resolve to queryState, with the
// GitHub App on or off per test (D128).
vi.mock('@tanstack/svelte-query', async () => {
	const { createQuery } = await import('#lib/test/query.js');
	return { createQuery, useQueryClient: () => ({ invalidateQueries: vi.fn() }) };
});
vi.mock('$app/paths', () => ({ resolve: (id: string) => id }));
vi.mock('svelte-sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

afterEach(() => {
	cleanup();
	resetQueryState();
});

describe('FirstRunDialog', () => {
	it('welcomes on a fresh instance, and "Add a git server" closes it before Settings', async () => {
		render(FirstRunDialog);
		await screen.findByText('Welcome to Zunft');
		await fireEvent.click(screen.getByRole('link', { name: 'Add a git server' }));
		await waitFor(() =>
			expect(screen.getByText('Welcome to Zunft')).toHaveAttribute('data-state', 'closed')
		);
	});

	it('"Add a repository by hand" closes it too', async () => {
		render(FirstRunDialog);
		await screen.findByText('Welcome to Zunft');
		await fireEvent.click(screen.getByRole('link', { name: 'Add a repository by hand' }));
		await waitFor(() =>
			expect(screen.getByText('Welcome to Zunft')).toHaveAttribute('data-state', 'closed')
		);
	});

	it('does not greet once a source exists', () => {
		queryState.sources = [{ id: '1', scope: 'pluscontainer' }];
		render(FirstRunDialog);
		expect(screen.queryByText('Welcome to Zunft')).not.toBeInTheDocument();
	});

	it('does not greet once a repository exists', () => {
		queryState.repos = [{ id: '1' }];
		render(FirstRunDialog);
		expect(screen.queryByText('Welcome to Zunft')).not.toBeInTheDocument();
	});

	it('says GitHub sources are listed through the App when one is configured', async () => {
		queryState['github-app'] = {
			configured: true,
			server: 'https://github.com',
			syncedAt: null,
			error: '',
			installations: []
		};
		render(FirstRunDialog);
		await screen.findByText(/through your GitHub App/);
	});
});
