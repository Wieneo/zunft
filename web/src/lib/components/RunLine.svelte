<script lang="ts">
	import { resolve } from '$app/paths';
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import type { RunItem } from '#lib/api/client.js';
	import { agentOf } from '#lib/agents.js';
	import { phaseLabels, runPhase, runTitle } from '#lib/runs.js';
	import { formatDuration } from '#lib/format.js';
	import { cn } from '#lib/utils.js';

	// One run that's queued or running, as a line: what it works on, where it stands, for how long.
	let {
		run,
		now,
		agent = false,
		class: className = ''
	}: { run: RunItem; now: number; agent?: boolean; class?: string } = $props();

	const phase = $derived(runPhase(run));
</script>

<a
	href={resolve('/(app)/guild/runs/[id]', { id: run.id })}
	class={cn(
		'flex min-w-0 items-center gap-2.5 rounded-lg text-[13px] hover:bg-background/70',
		className
	)}
>
	{#if agent}
		<AgentBadge role={run.role} size="sm" />
	{:else}
		<span
			class={cn(
				'size-2 shrink-0 rounded-full',
				phase === 'queued' ? 'bg-chart-3' : 'live-dot bg-success text-success'
			)}
			aria-hidden="true"
		></span>
	{/if}
	<span class="min-w-0 flex-1">
		<span class="block truncate font-medium text-foreground" title={runTitle(run)}>
			{runTitle(run)}
		</span>
		{#if agent}
			<span class="block truncate text-xs text-muted-foreground">
				{agentOf(run.role).name} · {phaseLabels[phase]}
			</span>
		{/if}
	</span>
	<span class="shrink-0 text-muted-foreground tabular-nums">
		{phase === 'queued'
			? 'queued'
			: run.startedAt
				? formatDuration(run.startedAt, null, now)
				: 'starting'}
	</span>
</a>
