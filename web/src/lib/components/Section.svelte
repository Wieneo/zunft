<script lang="ts">
	import type { Snippet } from 'svelte';
	import { cn } from '#lib/utils.js';

	// One part of what a person reads to decide (why, what changed, QA's review, the diff): its
	// name in one dark line the eye finds when it scans a long decision, what there is to know
	// about it at a glance beside the name, and the part below. Every decision and a case's page
	// name their parts with it, so they read alike. `rule` draws a line above, between the parts
	// of a decision; a part of something smaller (a task on a case's page) goes without.
	let {
		title,
		lead,
		note,
		aside,
		rule = false,
		class: className = '',
		children
	}: {
		title: string;
		/** A mark before the name, such as the agent whose part it is. */
		lead?: Snippet;
		/** Beside the name: what the part amounts to, in a few words. */
		note?: Snippet;
		/** At the row's end: counts, or something to press. */
		aside?: Snippet;
		rule?: boolean;
		class?: string;
		children?: Snippet;
	} = $props();
</script>

<section aria-label={title} class={cn('flex flex-col gap-2', rule && 'border-t pt-4', className)}>
	<div class="flex flex-wrap items-center gap-x-3 gap-y-0.5">
		{#if lead}{@render lead()}{/if}
		<h3 class="text-sm leading-5 font-semibold">{title}</h3>
		{#if note}
			<span class="text-[13px] leading-5 text-muted-foreground">{@render note()}</span>
		{/if}
		{#if aside}
			<span class="flex-1"></span>
			<span class="text-[13px] leading-5 text-muted-foreground">{@render aside()}</span>
		{/if}
	</div>
	{@render children?.()}
</section>
