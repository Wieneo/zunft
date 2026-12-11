<script lang="ts">
	import { createQuery } from '@tanstack/svelte-query';
	import { resolve } from '$app/paths';
	import PageHeader from '#lib/components/PageHeader.svelte';
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import RunStatus from '#lib/components/runs/RunStatus.svelte';
	import RunLine from '#lib/components/RunLine.svelte';
	import { capacityQuery, runsQuery, statusQuery } from '#lib/queries.js';
	import { agentStates } from '#lib/guild.js';
	import { phaseLabels, runPhase, runTitle } from '#lib/runs.js';
	import { agentOf } from '#lib/agents.js';
	import { openNewTask } from '#lib/new-task.svelte.js';
	import { formatDuration, timeAgo } from '#lib/format.js';

	// The guild: the agents and their runs, the model they share, and the workers that run them.
	// An agent can work on several tasks at once; capacity sets the limit.
	const runs = createQuery(() => runsQuery());
	const capacity = createQuery(() => capacityQuery());
	const status = createQuery(() => statusQuery());

	const guild = $derived(agentStates(runs.data ?? []));
	const busy = $derived(guild.reduce((n, a) => n + a.running, 0));
	const weekAgo = Date.now() - 7 * 86_400_000;
	const weekRuns = (role: string) =>
		(runs.data ?? []).filter((r) => r.role === role && new Date(r.createdAt).getTime() > weekAgo)
			.length;
	const gate = $derived(capacity.data?.gate);
	const worker = $derived(status.data?.worker);
	const queued = $derived((runs.data ?? []).filter((r) => r.status === 'queued').reverse());
	// Every run at work, agent by agent: running ones first.
	const active = $derived(guild.flatMap((a) => a.active));

	// While runs are active, their durations count up.
	let now = $state(Date.now());
	$effect(() => {
		if (!active.length) return;
		const t = setInterval(() => (now = Date.now()), 1000);
		return () => clearInterval(t);
	});
</script>

<PageHeader
	title="The guild"
	description="The agents that work on your systems with the model Zunft runs. Each task is its own run, so an agent can work on several at once; model capacity sets the limit."
/>

{#if active.length}
	<section class="mb-8 rounded-[1.25rem] border p-5" aria-labelledby="at-work">
		<h2 id="at-work" class="mb-2.5 text-[1.4rem] font-bold">
			At work now · {active.length}
			<span class="font-sans text-sm font-normal tracking-normal text-muted-foreground">
				{busy} running{queued.length ? `, ${queued.length} waiting for a slot` : ''}
			</span>
		</h2>
		<div class="grid gap-x-6 gap-y-1.5 md:grid-cols-2">
			{#each active as r (r.id)}
				<RunLine run={r} {now} agent class="p-1.5" />
			{/each}
		</div>
	</section>
{/if}

<div class="mb-9 grid gap-3.5 sm:grid-cols-2 xl:grid-cols-4">
	{#each guild as a (a.role)}
		<article class="flex min-w-0 flex-col gap-3 rounded-[1.25rem] border p-5">
			<div class="flex items-center gap-3">
				<AgentBadge role={a.role} size="lg" />
				<div class="min-w-0">
					<h2 class="text-[1.4rem] leading-tight font-bold">{a.name}</h2>
					<span class="flex items-center gap-1.5 text-[13px] font-semibold">
						{#if a.running}
							<span class="size-2 live-dot rounded-full bg-success text-success"></span>
							<span class="text-success">{a.running} {a.running === 1 ? 'run' : 'runs'}</span>
						{:else if a.queued}
							<span class="size-2 rounded-full bg-chart-3"></span>
							<span class="text-muted-foreground">{a.queued} waiting</span>
						{:else}
							<span class="size-2 rounded-full bg-border"></span>
							<span class="text-muted-foreground">Idle</span>
						{/if}
					</span>
				</div>
			</div>
			<p class="text-sm text-foreground/80">{a.does}</p>
			<div class="rounded-xl bg-muted px-3 py-2.5 text-[13px]">
				<div class="text-muted-foreground">Now</div>
				{#each a.active as r (r.id)}
					<RunLine run={r} {now} class="-mx-1 px-1 py-0.5" />
				{:else}
					<div class="font-medium">
						{a.last ? `No run. The last one ${timeAgo(a.last.createdAt)}.` : 'No runs yet.'}
					</div>
				{/each}
			</div>
			<p class="text-[13px] text-muted-foreground">Starts {a.starts}.</p>
			<div class="mt-auto flex items-center justify-between border-t pt-3 text-[13px]">
				<span>{weekRuns(a.role)} runs in 7 days</span>
				<button
					type="button"
					class="font-medium text-primary hover:underline"
					onclick={() => openNewTask({ role: a.role })}
				>
					Give it a task
				</button>
			</div>
		</article>
	{/each}
</div>

<div class="flex flex-wrap items-start gap-7">
	<section
		class="flex min-w-0 flex-[1_1_360px] flex-col gap-3.5 rounded-[1.25rem] bg-muted p-5"
		aria-labelledby="capacity"
	>
		<div class="flex items-baseline justify-between">
			<h2 id="capacity" class="text-[1.4rem] font-bold">Model capacity</h2>
			<a
				href={resolve('/(app)/guild/capacity')}
				class="text-sm font-medium text-primary hover:underline"
			>
				Details →
			</a>
		</div>
		{#if gate}
			<div>
				<div class="flex justify-between text-sm">
					<span>{gate.inFlight} of {gate.limit} model calls in flight</span>
					<span class="text-muted-foreground">{gate.queued} waiting</span>
				</div>
				<div class="mt-2 flex gap-1" aria-hidden="true">
					{#each Array.from({ length: Math.max(gate.limit, 1) }, (_, i) => i) as i (i)}
						<span class="h-2.5 flex-1 rounded {i < gate.inFlight ? 'bg-primary' : 'bg-chart-5'}"
						></span>
					{/each}
				</div>
				<p class="mt-1.5 text-[13px] text-muted-foreground">
					The limit adapts: it grows while calls are fast and every slot is busy, and halves when a
					call is slow or fails, up to the hard cap of {gate.hardCap}.
				</p>
			</div>
		{/if}
		<div>
			<div class="mb-1.5 text-[13px] font-semibold text-muted-foreground">
				Runs waiting to start
			</div>
			{#each queued.slice(0, 5) as r (r.id)}
				<a
					href={resolve('/(app)/guild/runs/[id]', { id: r.id })}
					class="flex items-center gap-2 py-1 text-sm hover:underline"
				>
					<AgentBadge role={r.role} size="sm" class="size-5 rounded-md [&_svg]:size-3" />
					{agentOf(r.role).name} · {runTitle(r)}
				</a>
			{:else}
				<p class="text-sm text-muted-foreground">None.</p>
			{/each}
		</div>
		<p class="text-[13px] text-muted-foreground">
			{#if worker?.alive}
				{worker.count}
				{worker.count === 1 ? 'worker' : 'workers'} online{worker.lastSeen
					? `, last heartbeat ${timeAgo(worker.lastSeen)}`
					: ''}. {busy}
				{busy === 1 ? 'run' : 'runs'} at work.
			{:else if worker}
				<span class="font-medium text-warning">No worker is running; agents can't start.</span>
			{/if}
		</p>
	</section>

	<section class="min-w-0 flex-[999_1_560px]" aria-labelledby="recent">
		<div class="mb-2.5 flex items-baseline justify-between">
			<h2 id="recent" class="text-[1.4rem] font-bold">Recent runs</h2>
			<a
				href={resolve('/(app)/guild/runs')}
				class="text-sm font-medium text-primary hover:underline"
			>
				All runs →
			</a>
		</div>
		<div class="flex flex-col">
			{#each (runs.data ?? []).slice(0, 8) as r (r.id)}
				<a
					href={resolve('/(app)/guild/runs/[id]', { id: r.id })}
					class="flex flex-wrap items-center gap-x-4 gap-y-1 border-t py-2.5 text-sm hover:bg-muted/40"
				>
					<span class="flex min-w-0 flex-[1_1_260px] items-center gap-2.5">
						<AgentBadge role={r.role} size="sm" />
						<span class="min-w-0">
							<span class="block truncate font-medium">{runTitle(r)}</span>
							<span class="block text-xs text-muted-foreground">
								{agentOf(r.role).name} · {r.repo}
							</span>
						</span>
					</span>
					{#if r.status === 'running'}
						<span class="text-[13px] font-semibold text-success">{phaseLabels[runPhase(r)]}</span>
					{:else}
						<RunStatus status={r.status} />
					{/if}
					<span class="w-20 text-right text-muted-foreground tabular-nums">
						{r.startedAt ? formatDuration(r.startedAt, r.finishedAt) : '–'}
					</span>
					<span class="w-28 text-right text-muted-foreground">{timeAgo(r.createdAt)}</span>
				</a>
			{:else}
				<p class="py-4 text-sm text-muted-foreground">
					{runs.isPending ? 'Loading…' : 'No runs yet.'}
				</p>
			{/each}
		</div>
	</section>
</div>
