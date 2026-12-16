<script lang="ts" generics="T">
	import type { Snippet } from 'svelte';
	import { cn } from '#lib/utils.js';

	// One list, capped to `shown` rows with a press to show the rest: the pipeline's lanes and
	// every queue in Work (the queues render all their rows into the DOM otherwise, and a long
	// list is both heavy and, in one Chromium quirk, adds the hidden rows to the document's scroll
	// height). `selectedIndex` keeps the chosen row visible: when it lands past the cap the list
	// unfolds by itself, so the selection never hides behind the fold.
	let {
		items,
		rows,
		shown = 50,
		selectedIndex = -1,
		buttonClass = ''
	}: {
		items: T[];
		/** The visible rows, laid out like the containing list expects (a table, a block). */
		rows: Snippet<[visible: T[]]>;
		/** Rows shown before the "more" press. */
		shown?: number;
		/** The selected row's index; past the cap the list shows everything. */
		selectedIndex?: number;
		/** The "more" button's classes, for the container's look (a lane's card, a list's row). */
		buttonClass?: string;
	} = $props();

	let all = $state(false);
	const visible = $derived(all || selectedIndex >= shown ? items : items.slice(0, shown));
	const more = $derived(items.length > shown);
</script>

{@render rows(visible)}

{#if more}
	<button
		type="button"
		onclick={() => (all = !all)}
		class={cn(
			'flex w-full items-center gap-1.5 py-2 pr-5 pl-(--gx) text-left text-xs leading-4 font-semibold text-primary hover:underline',
			buttonClass
		)}
	>
		{all ? 'Show fewer' : `${items.length - shown} more`}
	</button>
{/if}
