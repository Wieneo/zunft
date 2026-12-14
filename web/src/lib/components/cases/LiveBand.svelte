<script lang="ts">
	import { createQuery } from '@tanstack/svelte-query';
	import { resolve } from '$app/paths';
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import { agentOf } from '#lib/agents.js';
	import { capacityQuery, runActive, runsQuery } from '#lib/queries.js';
	import { runTitle } from '#lib/runs.js';
	import { shortName } from '#lib/relations.js';
	import { formatDuration, timeAgo } from '#lib/format.js';
	import { cn } from '#lib/utils.js';

	// What the agents do right now, on a dark band above the cases that is always one line tall:
	// how many of them are at work against the model's capacity, then every run that is on, with
	// its agent, the repository and for how long; what it works on shows when pointed at, and a
	// run that doesn't fit is cut short rather than wrapped. Not the command an agent runs: that
	// is the run's page. The meter counts the runs shown, not the model's momentary calls; the
	// capacity page holds the call-level view.
	const runs = createQuery(() => runsQuery());
	const capacity = createQuery(() => capacityQuery());
	const on = $derived((runs.data ?? []).filter((r) => runActive(r.status)));
	const last = $derived((runs.data ?? []).find((r) => r.finishedAt));
	const gate = $derived(capacity.data?.gate);

	// As many runs as fit on the line in full at a laptop's width; the rest is a count.
	const shown = 3;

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
	class="dark flex h-10 shrink-0 items-center gap-x-5 overflow-hidden bg-band px-(--gx) text-foreground"
>
	<span
		class="shrink-0 text-[11px] leading-[14px] font-semibold tracking-[0.08em] text-muted-foreground uppercase"
	>
		At work now
	</span>
	{#if gate}
		<a
			href={resolve('/(app)/guild/capacity')}
			class="flex shrink-0 items-center gap-2 text-xs leading-4 text-muted-foreground hover:text-foreground"
		>
			<span class="flex gap-[3px]" aria-hidden="true">
				{#each { length: gate.limit }, i (i)}
					<span class={cn('h-1 w-3.5 rounded-full', i < on.length ? 'bg-primary' : 'bg-input')}
					></span>
				{/each}
			</span>
			{Math.min(on.length, gate.limit)} of {gate.limit}
			<span class="max-sm:hidden">model slots</span>
		</a>
	{/if}
	{#each on.slice(0, shown) as r (r.id)}
		{@const agent = agentOf(r.role)}
		<a
			href={resolve('/(app)/guild/runs/[id]', { id: r.id })}
			title="{runTitle(r)} · {r.repo}"
			class="flex min-w-0 shrink items-center gap-2 text-[13px] leading-5 hover:underline"
		>
			<span class={cn('rounded-md', agent.text, r.status === 'running' && 'live-dot')}>
				<AgentBadge role={r.role} size="sm" class="size-5 rounded-md text-band [&_svg]:size-3" />
			</span>
			<span class="truncate">
				<b class="font-semibold">{agent.name}</b>
				<span class="text-muted-foreground">
					· {shortName(r.repo)} ·
					{r.status === 'queued'
						? 'waits for a slot'
						: formatDuration(r.startedAt ?? r.createdAt, null, now)}
				</span>
			</span>
		</a>
	{:else}
		<span class="truncate text-[13px] leading-5 text-muted-foreground">
			{last?.finishedAt
				? `No agent is working. The last run ended ${timeAgo(last.finishedAt)}.`
				: 'No agent is working.'}
		</span>
	{/each}
	{#if on.length > shown}
		<a
			href={resolve('/(app)/guild/runs')}
			class="shrink-0 text-[13px] leading-5 font-semibold text-secondary-foreground hover:text-foreground"
		>
			{on.length - shown} more
		</a>
	{/if}
</section>
