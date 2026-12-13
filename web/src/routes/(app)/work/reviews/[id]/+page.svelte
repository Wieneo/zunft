<script lang="ts">
	import { createQuery } from '@tanstack/svelte-query';
	import { page } from '$app/state';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import type { ResolvedPathname } from '$app/types';
	import { Skeleton } from '#lib/components/ui/skeleton/index.js';
	import Head from '#lib/components/Head.svelte';
	import BackLink from '#lib/components/BackLink.svelte';
	import { reviewRequestQuery } from '#lib/queries.js';

	// A review has no page of its own: it is a section of its case's page. This address, which
	// older links and everything that only knows the review use, leads there.
	const id = $derived(page.params.id ?? '');
	const rr = createQuery(() => reviewRequestQuery(id));
	$effect(() => {
		if (!rr.data) return;
		void goto(
			`${resolve('/(app)/work/cases/[id]', { id: rr.data.caseId })}#review-${id}` as ResolvedPathname,
			{ replace: true }
		);
	});
</script>

<svelte:head><title>Review · Zunft</title></svelte:head>

{#if rr.isError}
	<div class="mx-auto max-w-[76rem]">
		<Head title="Review" standing={{ text: "This review doesn't exist.", state: 'failed' }}>
			{#snippet kicker()}
				<BackLink href={resolve('/(app)/work')} label="Back to Work" />
			{/snippet}
		</Head>
	</div>
{:else}
	<div
		class="mx-auto flex max-w-[76rem] flex-col gap-4"
		aria-busy="true"
		aria-label="Opening the review's case"
	>
		<Skeleton class="h-5 w-32" />
		<Skeleton class="h-10 w-2/3" />
		<Skeleton class="h-14 w-full" />
	</div>
{/if}
