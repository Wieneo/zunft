<script lang="ts">
	import StateIcon from '#lib/components/cases/StateIcon.svelte';
	import { cn } from '#lib/utils.js';

	// Steps in a row as one rail: a coloured rule over each step, its name, and where it stands,
	// with a sign for done, at work, waiting for someone, waiting for CI, failed or not yet. A
	// case's stages and a run's steps are both drawn with it. With `anchors`, a step scrolls to the
	// part of the page that has its id; that adds nothing to the browser's history, so Back still
	// leaves the page.
	export type RailStep = {
		id: string;
		label: string;
		/** Where the step stands, in words. */
		words: string;
		state: 'done' | 'active' | 'you' | 'ci' | 'failed' | 'pending';
		/** The colour of its rule while it is done or at work. */
		color: string;
	};
	let {
		steps,
		label,
		anchors = false,
		class: className = ''
	}: { steps: RailStep[]; label: string; anchors?: boolean; class?: string } = $props();

	const rule = (s: RailStep) =>
		s.state === 'you'
			? 'var(--attention)'
			: s.state === 'failed'
				? 'var(--destructive)'
				: s.state === 'pending'
					? 'var(--border)'
					: s.color;
	const summary = $derived(`${label}: ` + steps.map((s) => `${s.label}: ${s.words}`).join(', '));

	function jump(e: MouseEvent, id: string) {
		const part = document.getElementById(id);
		if (!part) return;
		e.preventDefault();
		part.scrollIntoView({ block: 'start', behavior: 'smooth' });
	}
</script>

{#snippet text(s: RailStep)}
	<span
		class={cn(
			'truncate text-sm leading-5 font-semibold',
			s.state === 'you' && 'font-bold text-warning',
			s.state === 'failed' && 'text-destructive',
			s.state === 'pending' && 'text-muted-foreground'
		)}
	>
		{s.label}
	</span>
	<span
		class={cn(
			'flex min-w-0 items-center gap-1',
			s.state === 'you'
				? 'font-semibold text-warning'
				: s.state === 'failed'
					? 'text-destructive'
					: s.state === 'active'
						? 'font-medium text-primary'
						: s.state === 'done'
							? 'text-success'
							: 'text-muted-foreground'
		)}
	>
		<StateIcon state={s.state} />
		<span class="truncate capitalize-first">{s.words}</span>
	</span>
{/snippet}

<ol
	class={cn('grid gap-x-1 text-xs leading-4', className)}
	style="grid-template-columns: repeat({steps.length}, minmax(0, 1fr))"
	aria-label={summary}
>
	{#each steps as s (s.id)}
		{@const here = s.state === 'you' || s.state === 'active' ? 'step' : undefined}
		{@const box = cn(
			'flex flex-col gap-0.5 border-t-[3px] pt-2 pr-2 pb-2.5',
			s.state === 'active' && 'stage-live'
		)}
		<li class="min-w-0">
			{#if anchors}
				<a
					href={`#${s.id}`}
					onclick={(e) => jump(e, s.id)}
					aria-current={here}
					class={cn(box, 'transition-colors hover:bg-muted')}
					style="border-top-color: {rule(s)}"
				>
					{@render text(s)}
				</a>
			{:else}
				<div aria-current={here} class={box} style="border-top-color: {rule(s)}">
					{@render text(s)}
				</div>
			{/if}
		</li>
	{/each}
</ol>
