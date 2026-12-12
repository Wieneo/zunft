<script lang="ts">
	import { cn } from '#lib/utils.js';

	// What a task or a review was asked for, in the words it was asked in. A long one shows its
	// first lines and opens on request, so what waits below it stays in reach.
	let { text, label = 'What it asks for' }: { text: string; label?: string } = $props();

	const long = $derived(text.length > 320 || text.split('\n').length > 4);
	let whole = $state(false);
</script>

<section class="flex flex-col gap-1.5">
	<h2
		class="text-[11px] leading-[14px] font-semibold tracking-[0.08em] text-muted-foreground uppercase"
	>
		{label}
	</h2>
	<p
		class={cn(
			'max-w-[46rem] text-sm leading-6 [overflow-wrap:anywhere] whitespace-pre-wrap',
			long && !whole && 'line-clamp-3'
		)}
	>
		{text}
	</p>
	{#if long}
		<button
			type="button"
			class="self-start text-[13px] font-medium text-primary hover:underline"
			aria-expanded={whole}
			onclick={() => (whole = !whole)}
		>
			{whole ? 'Show less' : 'Show all of it'}
		</button>
	{/if}
</section>
