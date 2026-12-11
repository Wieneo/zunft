<script lang="ts">
	import type { Snippet } from 'svelte';
	import { cn } from '#lib/utils.js';

	// A list on the left and the selected item on the right, each scrolling on its own; stacked on
	// narrow screens. The Inbox and the findings share it.
	let {
		label,
		list,
		detail,
		detailElement = $bindable(),
		class: className = ''
	}: {
		label: string;
		list: Snippet;
		detail: Snippet;
		detailElement?: HTMLElement;
		class?: string;
	} = $props();
</script>

<div
	class={cn(
		'grid overflow-hidden rounded-2xl border bg-card shadow-[0_8px_30px_rgba(22,19,58,0.05)] lg:h-[calc(100dvh-17rem)] lg:min-h-[28rem] lg:grid-cols-[22rem_minmax(0,1fr)]',
		className
	)}
>
	<nav class="min-h-0 overflow-y-auto border-b lg:border-r lg:border-b-0" aria-label={label}>
		{@render list()}
	</nav>
	<section bind:this={detailElement} class="min-h-0 overflow-y-auto" aria-label="Selected item">
		{@render detail()}
	</section>
</div>
