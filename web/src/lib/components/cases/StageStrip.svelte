<script lang="ts">
	import type { CaseStage } from '#lib/api/client.js';
	import { stageColor, stateLabels } from '#lib/cases.js';
	import { cn } from '#lib/utils.js';

	// A case's stages as thin bars, for a row in a list. A case's own page and the case in Work
	// show them as a rail with names (StageRail).
	let { stages, class: className = '' }: { stages: CaseStage[]; class?: string } = $props();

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
</script>

<span class={cn('flex items-center gap-[3px]', className)} role="img" aria-label={summary}>
	{#each stages as s (s.name)}
		<span
			class="block h-1.5 w-6 rounded-full"
			style={barStyle(s)}
			title="{s.label}: {stateLabels[s.state]}"
		></span>
	{/each}
</span>
