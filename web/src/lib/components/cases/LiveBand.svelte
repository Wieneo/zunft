<script lang="ts">
	import { createQuery } from '@tanstack/svelte-query';
	import { resolve } from '$app/paths';
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import { agentOf } from '#lib/agents.js';
	import { capacityQuery, runActive, runsQuery } from '#lib/queries.js';
	import { runTitle } from '#lib/runs.js';
	import { formatDuration, timeAgo } from '#lib/format.js';
	import { cn } from '#lib/utils.js';

	// What the agents do right now, on a dark band of its own above the cases: every run that is
	// on, with what it works on, in which repository and for how long, and how busy the model is.
	// Not the command an agent runs: that is the run's page.
	const runs = createQuery(() => runsQuery());
	const capacity = createQuery(() => capacityQuery());
	const on = $derived((runs.data ?? []).filter((r) => runActive(r.status)));
	const last = $derived((runs.data ?? []).find((r) => r.finishedAt));
	const gate = $derived(capacity.data?.gate);

	// The clock for "for how long", ticking only while something runs.
	let now = $state(Date.now());
	$effect(() => {
		if (!on.length) return;
		const t = setInterval(() => (now = Date.now()), 1000);
		return () => clearInterval(t);
	});
</script>

<section
	aria-label="Agents at work"
	class={cn(
		'dark flex shrink-0 flex-wrap gap-y-3 bg-band px-(--gx) text-foreground',
		on.length ? 'items-stretch py-3.5' : 'items-center gap-x-5 py-2.5'
	)}
>
	<div
		class={cn(
			'flex shrink-0',
			on.length ? 'w-44 flex-col justify-center gap-1' : 'items-center gap-4'
		)}
	>
		<span
			class="text-[11px] leading-[14px] font-semibold tracking-[0.08em] text-muted-foreground uppercase"
		>
			At work now
		</span>
		{#if on.length}
			<span class="font-display text-xl leading-6 font-bold tracking-[-0.02em]">
				{on.length}
				{on.length === 1 ? 'agent' : 'agents'}
			</span>
		{/if}
		{#if gate}
			<a
				href={resolve('/(app)/guild/capacity')}
				class="flex items-center gap-2 text-xs leading-4 text-muted-foreground hover:text-foreground"
			>
				<span class="flex gap-[3px]" aria-hidden="true">
					{#each { length: gate.limit }, i (i)}
						<span
							class={cn('h-1 w-3.5 rounded-full', i < gate.inFlight ? 'bg-primary' : 'bg-input')}
						></span>
					{/each}
				</span>
				{gate.inFlight} of {gate.limit} model slots{gate.queued ? `, ${gate.queued} waiting` : ''}
			</a>
		{/if}
	</div>
	{#each on.slice(0, 4) as r (r.id)}
		{@const agent = agentOf(r.role)}
		<a
			href={resolve('/(app)/guild/runs/[id]', { id: r.id })}
			class="flex min-w-0 flex-[1_1_16rem] items-center gap-3 border-l px-5 py-0.5 transition-colors hover:bg-white/5"
		>
			<span class={cn('rounded-lg', agent.text, r.status === 'running' && 'live-dot')}>
				<AgentBadge role={r.role} size="sm" class="text-band" />
			</span>
			<span class="flex min-w-0 flex-col gap-0.5">
				<span class="flex min-w-0 items-baseline gap-2">
					<b class="text-sm leading-5 font-semibold">{agent.name}</b>
					<span class="truncate text-xs text-muted-foreground">
						{r.repo} ·
						{r.status === 'queued'
							? 'waits for a slot'
							: formatDuration(r.startedAt ?? r.createdAt, null, now)}
					</span>
				</span>
				<span class="truncate text-[13px] leading-[18px] text-secondary-foreground">
					{runTitle(r)}
				</span>
			</span>
		</a>
	{:else}
		<span class="text-[13px] text-muted-foreground">
			{last?.finishedAt
				? `No agent is working. The last run ended ${timeAgo(last.finishedAt)}.`
				: 'No agent is working.'}
		</span>
	{/each}
	{#if on.length > 4}
		<a
			href={resolve('/(app)/guild/runs')}
			class="flex items-center border-l px-5 text-[13px] font-semibold text-secondary-foreground hover:text-foreground"
		>
			{on.length - 4} more
		</a>
	{/if}
</section>
