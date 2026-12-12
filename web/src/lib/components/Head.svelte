<script lang="ts">
	import type { Snippet } from 'svelte';
	import { cn } from '#lib/utils.js';

	// The head of a page or a pane about one thing (a case, a run): a line above the title, the
	// title, then where it stands, in the colour of its state, with what there is to know about it
	// below and what one can do on the right. One component, so these pages open alike; `as` is h1
	// on a page and h2 in a pane, which only changes the title's size.
	let {
		title,
		as = 'h1',
		standing,
		kicker,
		meta,
		actions
	}: {
		title: string;
		as?: 'h1' | 'h2';
		/** Where it stands, and the state that colours it: you, active, failed, done, or none. */
		standing?: { text: string; state?: string };
		kicker?: Snippet;
		meta?: Snippet;
		actions?: Snippet;
	} = $props();

	const tone: Record<string, string> = {
		you: 'text-warning',
		active: 'text-primary',
		failed: 'text-destructive',
		done: 'text-success'
	};
	const dot: Record<string, string> = {
		you: 'bg-attention shadow-[0_0_0_3px_var(--attention-soft)]',
		active: 'bg-primary live-dot',
		failed: 'bg-destructive',
		done: 'bg-success'
	};
	const state = $derived(standing?.state ?? '');
</script>

<header class="flex flex-col gap-2">
	{#if kicker}
		<div class="flex min-h-6 flex-wrap items-center gap-2 text-[13px] text-muted-foreground">
			{@render kicker()}
		</div>
	{/if}
	<svelte:element
		this={as}
		class={cn(
			'font-bold [overflow-wrap:anywhere]',
			as === 'h1'
				? 'text-[clamp(1.5rem,1.05rem+1.5vw,2.125rem)] leading-[1.18]'
				: 'text-[1.625rem] leading-8'
		)}
	>
		{title}
	</svelte:element>
	<div class="flex flex-wrap items-start gap-x-4 gap-y-2 text-[13px] leading-5">
		<div class="flex min-w-0 flex-[1_1_20rem] flex-col gap-0.5">
			{#if standing}
				<span
					class={cn(
						'flex items-center gap-2 font-semibold',
						tone[state] ?? 'text-muted-foreground'
					)}
				>
					<span
						class={cn('size-1.5 shrink-0 rounded-full', dot[state] ?? 'bg-muted-foreground/50')}
						aria-hidden="true"
					></span>
					{standing.text}
				</span>
			{/if}
			{#if meta}<span class="text-muted-foreground">{@render meta()}</span>{/if}
		</div>
		{#if actions}
			<div class="flex flex-wrap items-center gap-2">{@render actions()}</div>
		{/if}
	</div>
</header>
