<script lang="ts">
	import './layout.css';
	import { QueryClient, QueryClientProvider } from '@tanstack/svelte-query';
	import { Toaster } from '#lib/components/ui/sonner/index.js';
	import * as Tooltip from '#lib/components/ui/tooltip/index.js';
	import { ApiError } from '#lib/api/client.js';
	import { afterNavigate, onNavigate } from '$app/navigation';
	import { cameFrom } from '#lib/came-from.svelte.js';
	import type { LayoutProps } from './$types';

	let { children }: LayoutProps = $props();

	// Where each page was reached from, for its way back (BackLink).
	afterNavigate(({ from, to }) => {
		// A page reached through a redirect, such as an old address, comes without a URL to come from.
		const before = from?.url?.pathname ?? null;
		if (before && before === to?.url?.pathname) return;
		cameFrom.path = before;
	});

	// Going from one page to another, the browser fades between them instead of swapping the
	// window at once. A change of the address within a page, such as a tab or a selection, is not
	// a page change and fades nothing.
	onNavigate((navigation) => {
		if (!document.startViewTransition) return;
		if (navigation.from?.url?.pathname === navigation.to?.url?.pathname) return;
		return new Promise((resolve) => {
			document.startViewTransition(async () => {
				resolve();
				await navigation.complete;
			});
		});
	});

	const queryClient = new QueryClient({
		defaultOptions: {
			queries: {
				staleTime: 30_000,
				refetchOnWindowFocus: true,
				// Don't retry client errors (401/403/404/422).
				retry: (count, err) => !(err instanceof ApiError && err.status < 500) && count < 2
			}
		}
	});
</script>

<QueryClientProvider client={queryClient}>
	<Tooltip.Provider>
		{@render children()}
	</Tooltip.Provider>
</QueryClientProvider>
<Toaster richColors position="top-right" />
