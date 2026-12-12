<script lang="ts">
	import type { Snippet } from 'svelte';
	import { cn } from '#lib/utils.js';

	// A page's title. `band` is for pages about one thing (a case, a repository, a task, a run): a
	// larger title that follows the window's width. `crumbs` goes above the title, `meta` below the
	// description.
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

<div class="mb-6 flex flex-wrap items-end justify-between gap-x-6 gap-y-3">
	<div class="flex min-w-0 flex-[999_1_480px] flex-col gap-1.5">
		{#if crumbs}
			<p class="text-[13px] text-muted-foreground">{@render crumbs()}</p>
		{/if}
		<div class="flex min-w-0 items-center gap-3">
			{#if lead}{@render lead()}{/if}
			<h1
				class={cn(
					'min-w-0 font-bold [overflow-wrap:anywhere]',
					band
						? 'text-[clamp(1.5rem,1.05rem+1.5vw,2.125rem)] leading-[1.18]'
						: 'text-[1.75rem] leading-9'
				)}
			>
				{title}
			</h1>
		</div>
		{#if description}
			<p class="max-w-3xl text-[15px] leading-6 text-muted-foreground">{description}</p>
		{/if}
		{#if meta}<div class="mt-0.5 flex flex-wrap items-center gap-x-3 gap-y-1.5 text-sm">
				{@render meta()}
			</div>{/if}
	</div>
	{#if actions}<div class="flex flex-wrap items-center gap-2">{@render actions()}</div>{/if}
</div>
