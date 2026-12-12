<script lang="ts">
	import type { Case, CaseStage } from '#lib/api/client.js';
	import StateIcon from '#lib/components/cases/StateIcon.svelte';
	import { stageColor, stageStanding } from '#lib/cases.js';
	import { cn } from '#lib/utils.js';

	// A case's stages as one rail: a coloured rule over each stage, its name, and where it stands,
	// with a sign for done, at work, waiting for someone, waiting for CI, failed or not yet.
	// The same rail tops a case's page and the case in Work, so the two read as one thing. With
	// `anchors`, each stage links to its part of the page.
	let {
		c,
		anchors = false,
		class: className = ''
	}: { c: Case; anchors?: boolean; class?: string } = $props();
	const stages = $derived(c.stages);

	// A stage scrolls to its part of the page; it adds nothing to the browser's history, so Back
	// still leaves the page.
	function jump(e: MouseEvent, name: string) {
		const part = document.getElementById(name);
		if (!part) return;
		e.preventDefault();
		part.scrollIntoView({ block: 'start', behavior: 'smooth' });
	}

	const rule = (s: CaseStage) =>
		s.state === 'you'
			? 'var(--attention)'
			: s.state === 'failed'
				? 'var(--destructive)'
				: s.state === 'pending'
					? 'var(--border)'
					: stageColor(s.role);
	const summary = $derived(
		'Stages: ' + stages.map((s) => `${s.label}: ${stageStanding(c, s)}`).join(', ')
	);
</script>

{#snippet text(s: CaseStage)}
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
		<span class="truncate capitalize-first">{stageStanding(c, s)}</span>
	</span>
{/snippet}

<ol
	class={cn('grid gap-x-1 text-xs leading-4', className)}
	style="grid-template-columns: repeat({stages.length}, minmax(0, 1fr))"
	aria-label={summary}
>
	{#each stages as s (s.name)}
		{@const here = s.state === 'you' || s.state === 'active' ? 'step' : undefined}
		{@const box = cn(
			'flex flex-col gap-0.5 border-t-[3px] pt-2 pr-2 pb-2.5',
			s.state === 'active' && 'stage-live'
		)}
		<li class="min-w-0">
			{#if anchors}
				<a
					href={`#${s.name}`}
					onclick={(e) => jump(e, s.name)}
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
