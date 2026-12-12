<script lang="ts" generics="T extends string">
	import { cn } from '#lib/utils.js';

	// One control with a segment per choice, the chosen one raised: tabs that read as things to
	// press. A segment may carry a count; `attention` draws it as what waits for a person, `bad`
	// as what went wrong.
	let {
		label,
		items,
		value,
		onchange
	}: {
		label: string;
		items: { id: T; label: string; count?: number; tone?: 'attention' | 'bad' }[];
		value: T;
		onchange: (id: T) => void;
	} = $props();
</script>

<div role="tablist" aria-label={label} class="flex flex-wrap gap-1 rounded-xl bg-muted p-1">
	{#each items as t (t.id)}
		<button
			type="button"
			role="tab"
			aria-selected={value === t.id}
			onclick={() => onchange(t.id)}
			class={cn(
				'flex h-8 items-center gap-1.5 rounded-lg px-3 text-sm transition-colors',
				value === t.id
					? 'bg-background font-semibold shadow-[0_1px_2px_rgb(22_19_58/0.12)]'
					: 'font-medium text-foreground/70 hover:bg-background/70 hover:text-foreground'
			)}
		>
			{t.label}
			{#if t.count !== undefined}
				{#if t.tone === 'attention' && t.count}
					<span
						class="rounded-full bg-attention px-1.5 text-xs leading-[18px] font-semibold text-attention-foreground tabular-nums"
					>
						{t.count}
					</span>
				{:else}
					<span
						class={cn(
							'text-xs font-semibold tabular-nums',
							t.tone === 'bad' && t.count && 'text-destructive'
						)}
					>
						{t.count}
					</span>
				{/if}
			{/if}
		</button>
	{/each}
</div>
