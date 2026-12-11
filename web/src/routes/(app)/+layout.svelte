<script lang="ts">
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { createQuery, useQueryClient } from '@tanstack/svelte-query';
	import Logo from '#lib/components/Logo.svelte';
	import TopNav from '#lib/components/TopNav.svelte';
	import NewTaskDialog from '#lib/components/NewTaskDialog.svelte';
	import { meQuery } from '#lib/queries.js';
	import { ApiError } from '#lib/api/client.js';
	import { connect } from '#lib/live.js';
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
</script>

{#if me.data}
	<TopNav me={me.data} />
	<main class="mx-auto w-full max-w-[1240px] min-w-0 px-[max(5vw,16px)] pt-8 pb-16">
		{@render children()}
	</main>
	<NewTaskDialog />
{:else if me.isError && !(me.error instanceof ApiError && me.error.status === 401)}
	<div class="p-8 text-destructive">{me.error.message}</div>
{:else}
	<div class="grid min-h-svh place-items-center" aria-busy="true">
		<Logo class="size-12 animate-pulse" />
	</div>
{/if}
