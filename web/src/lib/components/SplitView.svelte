<script lang="ts">
	import type { Snippet } from 'svelte';
	import { cn } from '#lib/utils.js';

	// A list beside the selected item, each scrolling on its own, for a page that fills the window
	// (the `fill-window` utility): the split takes the room that is left. On a narrow window the
	// two stack and the page scrolls; `reveal` in split.ts then brings the item into view. The item's
	// side is a column with `--pad` as its gutter, so what it shows can keep a bar at its bottom.
	let {
		label,
		list,
		detail,
		listElement = $bindable(),
		detailElement = $bindable(),
		listWidth = '30rem',
		listClass = '',
		class: className = ''
	}: {
		label: string;
		list: Snippet;
		detail: Snippet;
		listElement?: HTMLElement;
		detailElement?: HTMLElement;
		/** The list's width beside the item, as a CSS length. */
		listWidth?: string;
		/** Classes for the list's side, e.g. to hide it on a narrow window while an item is open. */
		listClass?: string;
		class?: string;
	} = $props();
</script>

<div
	class={cn(
		'grid min-h-0 flex-1 lg:grid-cols-[minmax(0,var(--list))_minmax(0,1fr)] lg:grid-rows-[minmax(0,1fr)]',
		className
	)}
	style="--list: {listWidth}; --pad: 1.75rem"
>
	<nav
		bind:this={listElement}
		class={cn('min-h-0 min-w-0 overflow-y-auto pb-6 max-lg:border-b lg:border-r', listClass)}
		aria-label={label}
	>
		{@render list()}
	</nav>
	<section
		bind:this={detailElement}
		class="flex min-h-0 min-w-0 scroll-mt-16 flex-col overflow-y-auto"
		aria-label="Selected item"
	>
		{@render detail()}
	</section>
</div>
