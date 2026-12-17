<script lang="ts">
	import { createQuery } from '@tanstack/svelte-query';
	import { page } from '$app/state';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { Skeleton } from '#lib/components/ui/skeleton/index.js';
	import Head from '#lib/components/Head.svelte';
	import BackLink from '#lib/components/BackLink.svelte';
	import LooseDependency from '#lib/components/LooseDependency.svelte';
	import { dependencyRequestsQuery } from '#lib/queries.js';

	// A dependency request that waits for a person and that no open case lists (D125), on a page
	// of its own: Work opens it where its window is too narrow to show a decision beside the
	// list. A request that a case lists leads to its case, which shows it with what it belongs to.
	const id = $derived(page.params.id ?? '');
	const waiting = createQuery(() => dependencyRequestsQuery());
	const item = $derived((waiting.data ?? []).find((d) => d.id === id));
	$effect(() => {
		if (!item?.caseId) return;
		void goto(resolve('/(app)/work/cases/[id]', { id: item.caseId }), { replace: true });
	});
</script>

<svelte:head><title>Dependencies · Zunft</title></svelte:head>

{#snippet back()}
	<BackLink href={resolve('/(app)/work')} label="Back to Work" />
{/snippet}

<div class="mx-auto flex max-w-[76rem] flex-col">
	{#if item && !item.caseId}
		<LooseDependency {item} as="h1" keys kicker={back} />
	{:else if waiting.isPending || item}
		<div class="flex flex-col gap-4" aria-busy="true" aria-label="Loading the request">
			<Skeleton class="h-5 w-32" />
			<Skeleton class="h-10 w-2/3" />
			<Skeleton class="h-14 w-full" />
		</div>
	{:else}
		<Head
			title="Dependencies"
			standing={waiting.isError
				? { text: "The requests couldn't be loaded.", state: 'failed' }
				: { text: "This request doesn't wait for a decision any more.", state: 'done' }}
			kicker={back}
		/>
	{/if}
</div>
