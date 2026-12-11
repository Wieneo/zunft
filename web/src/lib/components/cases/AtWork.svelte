<script lang="ts">
	import { createQuery } from '@tanstack/svelte-query';
	import { resolve } from '$app/paths';
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import { agentOf } from '#lib/agents.js';
	import { capacityQuery, runsQuery } from '#lib/queries.js';
	import { runActive } from '#lib/queries.js';
	import { timeAgo } from '#lib/format.js';

	// What the agents are doing right now, above the cases: the runs that are on, and how busy the
	// model is.
	const runs = createQuery(() => runsQuery());
	const capacity = createQuery(() => capacityQuery());
	const on = $derived((runs.data ?? []).filter((r) => runActive(r.status)));
	const gate = $derived(capacity.data?.gate);

	function what(r: (typeof on)[number]): string {
		return r.workItemTitle || r.reviewRequestTitle || r.repo;
	}
</script>

<section
	aria-label="Agents at work"
	class="flex flex-wrap items-center gap-x-2.5 gap-y-2 rounded-2xl bg-muted px-4 py-2.5"
>
	<span class="text-xs font-semibold tracking-wider text-muted-foreground uppercase">
		At work now
	</span>
	{#each on.slice(0, 8) as r (r.id)}
		<a
			href={resolve('/(app)/guild/runs/[id]', { id: r.id })}
			class="flex max-w-80 min-w-0 items-center gap-2 rounded-full border bg-card py-1 pr-3 pl-1 text-sm hover:border-primary/40"
		>
			<AgentBadge role={r.role} size="sm" />
			<span class="truncate">
				<span class="font-semibold">{agentOf(r.role).name}</span>
				<span class="text-muted-foreground">
					· {what(r)} · {r.status === 'queued'
						? 'waits for a slot'
						: timeAgo(r.startedAt ?? r.createdAt)}
				</span>
			</span>
		</a>
	{:else}
		<span class="text-sm text-muted-foreground">No agent is working right now.</span>
	{/each}
	{#if on.length > 8}
		<a href={resolve('/(app)/guild/runs')} class="text-sm text-primary hover:underline">
			{on.length - 8} more
		</a>
	{/if}
	<span class="flex-1"></span>
	{#if gate}
		<a
			href={resolve('/(app)/guild/capacity')}
			class="text-sm text-muted-foreground hover:underline"
		>
			Model: {gate.inFlight} of {gate.limit} slots in use{gate.queued
				? `, ${gate.queued} waiting`
				: ''}
		</a>
	{/if}
</section>
