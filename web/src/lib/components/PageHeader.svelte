<script lang="ts">
	import type { Snippet } from 'svelte';
	import { cn } from '#lib/utils.js';

	// A page's title. `band` puts it on a tinted band across the window, for pages about one thing
	// (a repository, a task, a run); `crumbs` goes above the title, `meta` below the description.
	let {
		title,
		description,
		actions,
		crumbs,
		meta,
		lead,
		band = false
	}: {
		title: string;
		description?: string;
		actions?: Snippet;
		crumbs?: Snippet;
		meta?: Snippet;
		/** Something before the title, such as an agent's badge. */
		lead?: Snippet;
		band?: boolean;
	} = $props();
</script>

<svelte:head><title>{title} · Zunft</title></svelte:head>

<div
	class={cn(
		'mb-7 flex flex-wrap items-end justify-between gap-x-6 gap-y-4',
		band && '-mt-8 mb-8 bg-muted pt-6 pb-7 bleed'
	)}
>
	<div class="flex min-w-0 flex-[999_1_480px] flex-col gap-2">
		{#if crumbs}
			<p class="text-sm text-muted-foreground">{@render crumbs()}</p>
		{/if}
		<div class="flex min-w-0 items-center gap-3.5">
			{#if lead}{@render lead()}{/if}
			<h1 class="min-w-0 text-[2.5rem] leading-[1.05] font-bold [overflow-wrap:anywhere]">
				{title}
			</h1>
		</div>
		{#if description}
			<p class="max-w-3xl text-base text-muted-foreground">{description}</p>
		{/if}
		{#if meta}<div class="mt-1 flex flex-wrap items-center gap-2 text-sm">
				{@render meta()}
			</div>{/if}
	</div>
	{#if actions}<div class="flex flex-wrap items-center gap-2">{@render actions()}</div>{/if}
</div>
