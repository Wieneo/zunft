<script lang="ts">
	import type { Snippet } from 'svelte';
	import type { Case } from '#lib/api/client.js';
	import { caseOrigin } from '#lib/cases.js';
	import { formatDateTime, timeAgo } from '#lib/format.js';
	import { cn } from '#lib/utils.js';

	// The head of a case: a line above the title, the title, then where the case stands and where
	// it comes from. A case's page and the case in Work both open with it; only the title's size
	// differs (`as`: h1 on the page, h2 in a pane).
	let {
		c,
		as = 'h1',
		kicker,
		actions
	}: { c: Case; as?: 'h1' | 'h2'; kicker?: Snippet; actions?: Snippet } = $props();

	const standing = $derived(
		c.status === 'closed' ? 'Closed' : c.state === 'done' ? 'Done' : c.summary
	);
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
</script>

<header class="flex flex-col gap-2">
	{#if kicker}
		<div class="flex min-h-6 flex-wrap items-center gap-2 text-[13px] text-muted-foreground">
			{@render kicker()}
		</div>
	{/if}
	<svelte:element
		this={as}
		style="view-transition-name: case-title"
		class={cn(
			'font-bold [overflow-wrap:anywhere]',
			as === 'h1'
				? 'text-[clamp(1.5rem,1.05rem+1.5vw,2.125rem)] leading-[1.18]'
				: 'text-[1.625rem] leading-8'
		)}
	>
		{c.title}
	</svelte:element>
	<div class="flex flex-wrap items-start gap-x-4 gap-y-2 text-[13px] leading-5">
		<div class="flex min-w-0 flex-[1_1_20rem] flex-col gap-0.5">
			<span
				class={cn(
					'flex items-center gap-2 font-semibold',
					tone[c.state] ?? 'text-muted-foreground'
				)}
			>
				<span
					class={cn('size-1.5 shrink-0 rounded-full', dot[c.state] ?? 'bg-muted-foreground/50')}
					aria-hidden="true"
				></span>
				{standing}
			</span>
			<span class="text-muted-foreground">
				{c.repos.join(', ') || 'no repository yet'} · {caseOrigin(c)} · opened
				<time datetime={c.createdAt} title={formatDateTime(c.createdAt)}>
					{timeAgo(c.createdAt)}
				</time>
			</span>
		</div>
		{#if actions}
			<div class="flex flex-wrap items-center gap-2">{@render actions()}</div>
		{/if}
	</div>
</header>
