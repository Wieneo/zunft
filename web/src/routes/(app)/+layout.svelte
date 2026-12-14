<script lang="ts">
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import type { ResolvedPathname } from '$app/types';
	import { createQuery, useQueryClient } from '@tanstack/svelte-query';
	import { toast } from 'svelte-sonner';
	import Logo from '#lib/components/Logo.svelte';
	import TopNav from '#lib/components/TopNav.svelte';
	import NewCaseDialog from '#lib/components/NewCaseDialog.svelte';
	import FirstRunDialog from '#lib/components/FirstRunDialog.svelte';
	import { meQuery } from '#lib/queries.js';
	import { ApiError, api, unwrap } from '#lib/api/client.js';
	import { connect } from '#lib/live.js';
	import { openNewCase } from '#lib/new-case.svelte.js';
	import type { LayoutProps } from './$types';

	let { children }: LayoutProps = $props();

	const me = createQuery(() => meQuery());

	$effect(() => {
		if (me.error instanceof ApiError && me.error.status === 401) void goto(resolve('/login'));
	});

	// Live updates while signed in: pages show changes without a reload.
	const qc = useQueryClient();
	$effect(() => {
		if (!me.data) return;
		return connect(qc);
	});

	// A case the model suggested while someone talked with it (D116) comes as a link with the
	// suggestion in its address. It opens the New case dialog filled in: the person opens the
	// case, or edits it first, or closes the dialog. The address loses the suggestion at once, so
	// going back doesn't open the dialog again.
	$effect(() => {
		const id = page.url.searchParams.get('suggestion');
		if (!id || !me.data) return;
		const q = new URLSearchParams(page.url.search);
		q.delete('suggestion');
		const qs = q.toString();
		void goto(`${page.url.pathname}${qs ? `?${qs}` : ''}` as ResolvedPathname, {
			replace: true,
			reset: false
		});
		unwrap(api.GET('/api/case-suggestions/{id}', { params: { path: { id } } })).then(
			(s) => openNewCase({ repoId: s.repoId, title: s.title, description: s.description }),
			() => toast.error("This suggestion is gone, or it isn't yours.")
		);
	});
</script>

{#if me.data}
	<TopNav me={me.data} />
	<main class="w-full min-w-0 px-(--gx) pt-7 pb-16">
		{@render children()}
	</main>
	<NewCaseDialog />
	<FirstRunDialog />
{:else if me.isError && !(me.error instanceof ApiError && me.error.status === 401)}
	<div class="p-8 text-destructive">{me.error.message}</div>
{:else}
	<div class="grid min-h-svh place-items-center" aria-busy="true">
		<Logo class="size-12 animate-pulse" />
	</div>
{/if}
