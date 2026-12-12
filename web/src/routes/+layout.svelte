<script lang="ts">
	import './layout.css';
	import { QueryClient, QueryClientProvider } from '@tanstack/svelte-query';
	import { Toaster } from '#lib/components/ui/sonner/index.js';
	import * as Tooltip from '#lib/components/ui/tooltip/index.js';
	import { ApiError } from '#lib/api/client.js';
	import { onNavigate } from '$app/navigation';
	import type { LayoutProps } from './$types';

	let { children }: LayoutProps = $props();

	// Going from one page to another is one movement: the browser fades between them, and a
	// case's rail of stages, which both Work and the case's page show, moves from its old place
	// to its new one. A change of the address within a page, such as a tab or a selection, is not
	// one.
	onNavigate((navigation) => {
		if (!document.startViewTransition) return;
		if (navigation.from?.url.pathname === navigation.to?.url.pathname) return;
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
