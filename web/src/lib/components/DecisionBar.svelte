<script lang="ts">
	import type { Snippet } from 'svelte';

	// The bar a decision is taken on. It stays at the bottom of whatever scrolls (a pane in Work,
	// a case's page), so the buttons are in reach while someone reads the change above. `--pad` of
	// the surrounding pane, if set, lets its line run from edge to edge.
	let { note, children }: { note?: Snippet; children: Snippet } = $props();
</script>

<div
	class="sticky bottom-0 z-10 mx-[calc(var(--pad,0px)*-1)] mt-auto flex flex-wrap items-center gap-x-3 gap-y-2 border-t bg-background px-(--pad,0px) py-3"
>
	{#if note}
		<p class="flex-[1_1_15rem] text-xs leading-4 text-muted-foreground">{@render note()}</p>
	{:else}
		<span class="flex-1"></span>
	{/if}
	{@render children()}
</div>
