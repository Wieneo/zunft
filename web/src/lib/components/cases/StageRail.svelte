<script lang="ts">
	import type { CaseStage } from '#lib/api/client.js';
	import { stageColor, stateLabels } from '#lib/cases.js';
	import { cn } from '#lib/utils.js';

	// A case's stages as one rail: a coloured rule over each stage, its name, and where it stands.
	// The same rail tops a case's page and the case in Work, so the two read as one thing. With
	// `anchors`, each stage links to its part of the page.
	let {
		stages,
		anchors = false,
		class: className = ''
	}: { stages: CaseStage[]; anchors?: boolean; class?: string } = $props();

	const rule = (s: CaseStage) =>
		s.state === 'you'
			? 'var(--attention)'
			: s.state === 'failed'
				? 'var(--destructive)'
				: s.state === 'pending'
					? 'var(--border)'
					: stageColor(s.role);
	const summary = $derived(
		'Stages: ' + stages.map((s) => `${s.label} ${s.note || stateLabels[s.state]}`).join(', ')
	);
</script>

<ol
	class={cn('grid gap-x-1 text-xs leading-4', className)}
	style="grid-template-columns: repeat({stages.length}, minmax(0, 1fr)); view-transition-name: case-rail"
	aria-label={summary}
>
	{#each stages as s (s.name)}
		<li class="min-w-0">
			<svelte:element
				this={anchors ? 'a' : 'div'}
				href={anchors ? `#${s.name}` : undefined}
				aria-current={s.state === 'you' || s.state === 'active' ? 'step' : undefined}
				class={cn(
					'flex flex-col gap-0.5 border-t-[3px] pt-2 pr-2 pb-2.5',
					anchors && 'transition-colors hover:bg-muted',
					s.state === 'active' && 'stage-live'
				)}
				style="border-top-color: {rule(s)}"
			>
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
						'truncate',
						s.state === 'you'
							? 'font-semibold text-warning'
							: s.state === 'failed'
								? 'text-destructive'
								: 'text-muted-foreground'
					)}
				>
					{s.note || stateLabels[s.state]}
				</span>
			</svelte:element>
		</li>
	{/each}
</ol>
