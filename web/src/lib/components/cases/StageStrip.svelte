<script lang="ts">
	import type { CaseStage } from '#lib/api/client.js';
	import { stageColor, stateLabels } from '#lib/cases.js';
	import { cn } from '#lib/utils.js';

	// A case's stages and where each stands: as thin bars in lists, chips where there's a little
	// room, and boxes with a note on the case's own page.
	let {
		stages,
		variant = 'chips',
		class: className = ''
	}: { stages: CaseStage[]; variant?: 'bar' | 'chips' | 'full'; class?: string } = $props();

	const summary = $derived(
		'Stages: ' + stages.map((s) => `${s.label} ${stateLabels[s.state] ?? s.state}`).join(', ')
	);

	function barStyle(s: CaseStage): string {
		const c = stageColor(s.role);
		switch (s.state) {
			case 'done':
				return `background: ${c}`;
			case 'active':
				return `background: repeating-linear-gradient(90deg, ${c} 0 6px, var(--secondary) 6px 9px)`;
			case 'ci':
				return 'background: repeating-linear-gradient(90deg, var(--muted-foreground) 0 6px, var(--border) 6px 9px)';
			case 'you':
				return 'background: var(--attention)';
			case 'failed':
				return 'background: var(--destructive)';
		}
		return 'background: var(--border)';
	}
	const dot = (s: CaseStage) =>
		s.state === 'you'
			? 'var(--attention)'
			: s.state === 'failed'
				? 'var(--destructive)'
				: s.state === 'pending'
					? 'var(--border)'
					: stageColor(s.role);
</script>

{#if variant === 'bar'}
	<span class={cn('flex items-center gap-[3px]', className)} role="img" aria-label={summary}>
		{#each stages as s (s.name)}
			<span
				class="block h-1.5 w-6 rounded-full"
				style={barStyle(s)}
				title="{s.label}: {stateLabels[s.state]}"
			></span>
		{/each}
	</span>
{:else if variant === 'chips'}
	<ul class={cn('flex flex-wrap gap-1.5', className)} aria-label={summary}>
		{#each stages as s (s.name)}
			<li
				class={cn(
					'flex items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-xs font-semibold',
					s.state === 'you' && 'border-attention bg-attention-soft text-warning',
					s.state === 'active' && 'border-primary/40 bg-secondary',
					s.state === 'failed' && 'border-destructive/60 text-destructive',
					s.state === 'pending' && 'border-dashed bg-muted text-muted-foreground',
					(s.state === 'done' || s.state === 'ci') && 'bg-card'
				)}
			>
				<span class="size-2 rounded-full" style="background: {dot(s)}" aria-hidden="true"></span>
				{s.label}
			</li>
		{/each}
	</ul>
{:else}
	<ol class={cn('flex gap-2', className)} aria-label={summary}>
		{#each stages as s (s.name)}
			<li
				class={cn(
					'flex min-w-0 flex-1 flex-col gap-1 rounded-xl border px-3 py-2.5',
					s.state === 'you' && 'border-attention bg-attention-soft',
					s.state === 'active' && 'border-primary/40 bg-secondary',
					s.state === 'failed' && 'border-destructive/60',
					s.state === 'pending' && 'border-dashed bg-muted',
					(s.state === 'done' || s.state === 'ci') && 'bg-card'
				)}
				style={s.state === 'done' ? `box-shadow: inset 0 3px 0 ${stageColor(s.role)}` : ''}
			>
				<span
					class={cn(
						'flex items-center gap-1.5 text-sm font-semibold',
						s.state === 'you' && 'text-warning',
						s.state === 'pending' && 'text-muted-foreground'
					)}
				>
					<span class="size-2 shrink-0 rounded-full" style="background: {dot(s)}" aria-hidden="true"
					></span>
					{s.label}
				</span>
				<span class={cn('text-xs', s.state === 'you' ? 'text-warning' : 'text-muted-foreground')}>
					{s.note || stateLabels[s.state]}
				</span>
			</li>
		{/each}
	</ol>
{/if}
