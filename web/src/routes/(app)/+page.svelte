<script lang="ts">
	import { createQuery } from '@tanstack/svelte-query';
	import { resolve } from '$app/paths';
	import * as Alert from '#lib/components/ui/alert/index.js';
	import TriangleAlert from '@lucide/svelte/icons/triangle-alert';
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import InboxCard from '#lib/components/InboxCard.svelte';
	import RunLine from '#lib/components/RunLine.svelte';
	import { capacityQuery, runsQuery, statusQuery } from '#lib/queries.js';
	import { inboxData } from '#lib/inbox.svelte.js';
	import { agentStates } from '#lib/guild.js';
	import { outcomeLabels, runTitle } from '#lib/runs.js';
	import { agentOf } from '#lib/agents.js';
	import { formatTime, timeAgo } from '#lib/format.js';

	// Home: what waits for a person first, then what the agents do, then what happened lately.
	const inbox = inboxData();
	const runs = createQuery(() => runsQuery());
	const capacity = createQuery(() => capacityQuery());
	const status = createQuery(() => statusQuery());

	const waiting = $derived(inbox.entries.length);
	const guild = $derived(agentStates(runs.data ?? []));
	const busy = $derived(guild.reduce((n, a) => n + a.running, 0));
	const finished = $derived(
		(runs.data ?? [])
			.filter((r) => r.finishedAt && r.status !== 'queued' && r.status !== 'running')
			.sort((a, b) => b.finishedAt!.localeCompare(a.finishedAt!))
	);
	const lastDay = $derived(
		finished.filter((r) => Date.now() - new Date(r.finishedAt!).getTime() < 86_400_000)
	);
	const failedLastDay = $derived(lastDay.filter((r) => r.status !== 'succeeded').length);
	const gate = $derived(capacity.data?.gate);
	const today = new Intl.DateTimeFormat('en-GB', {
		weekday: 'long',
		day: 'numeric',
		month: 'long'
	}).format(new Date());
	const worker = $derived(status.data?.worker);

	// While runs are active, their durations count up.
	let now = $state(Date.now());
	$effect(() => {
		if (!busy && !guild.some((a) => a.queued)) return;
		const t = setInterval(() => (now = Date.now()), 1000);
		return () => clearInterval(t);
	});
</script>

<svelte:head><title>Home · Zunft</title></svelte:head>

<div class="mb-8 flex flex-wrap items-end justify-between gap-5">
	<div class="flex min-w-0 flex-[1_1_520px] flex-col gap-2">
		<p class="text-sm text-muted-foreground">{today}</p>
		<h1 class="text-[2.75rem] leading-[1.05] font-bold">
			{#if inbox.pending}
				&nbsp;
			{:else if waiting}
				{waiting} {waiting === 1 ? 'thing waits' : 'things wait'} for you
			{:else}
				Nothing waits for you
			{/if}
		</h1>
		<p class="text-base text-muted-foreground">
			{#if !runs.data}
				&nbsp;
			{:else if lastDay.length}
				In the last 24 hours the agents finished {lastDay.length}
				{lastDay.length === 1 ? 'run' : 'runs'}{failedLastDay
					? `; ${failedLastDay} of them failed or stopped`
					: ', none failed'}.
			{:else}
				No runs ended in the last 24 hours.
			{/if}
		</p>
	</div>
</div>

{#if worker && !worker.alive}
	<Alert.Root class="mb-6 border-attention bg-attention-soft">
		<TriangleAlert />
		<Alert.Title>No worker is running</Alert.Title>
		<Alert.Description>
			Agents can't start. Start one with <code class="font-mono">zunft work</code>, or run
			<code class="font-mono">zunft dev</code> for server and worker together.
		</Alert.Description>
	</Alert.Root>
{/if}
{#if status.data && !status.data.memoryEngine}
	<Alert.Root class="mb-6 border-attention bg-attention-soft">
		<TriangleAlert />
		<Alert.Title>The memory engine is unreachable</Alert.Title>
		<Alert.Description>
			Memory can't be added or searched. Check <code class="font-mono">ZUNFT_MEM0_URL</code> and the Mem0
			service.
		</Alert.Description>
	</Alert.Root>
{/if}

<div class="flex flex-wrap items-start gap-7">
	<section class="flex min-w-0 flex-[999_1_560px] flex-col gap-3.5" aria-labelledby="needs-you">
		<div class="flex items-baseline justify-between">
			<h2 id="needs-you" class="text-[1.4rem] font-bold">Needs you</h2>
			{#if waiting > 3}
				<a href={resolve('/(app)/inbox')} class="font-medium text-primary hover:underline">
					All {waiting} in the Inbox →
				</a>
			{/if}
		</div>
		{#each inbox.entries.slice(0, 3) as entry (entry.kind + entry.id)}
			<InboxCard {entry} />
		{:else}
			<div class="rounded-2xl border border-dashed p-8 text-center text-muted-foreground">
				{inbox.pending
					? 'Loading…'
					: 'The Inbox is empty. Agents ask here before they push, remember or consult, and their findings wait here for someone to look at them.'}
			</div>
		{/each}
	</section>

	<aside class="flex min-w-0 flex-[1_1_340px] flex-col gap-5">
		<section class="flex flex-col gap-1.5 rounded-[1.25rem] bg-muted p-5" aria-labelledby="guild">
			<div class="mb-1.5 flex items-baseline justify-between">
				<h2 id="guild" class="text-[1.4rem] font-bold">
					<a href={resolve('/(app)/guild')} class="hover:underline">The guild</a>
				</h2>
				<span class="text-sm text-muted-foreground">
					{busy ? `${busy} ${busy === 1 ? 'run' : 'runs'}` : 'All idle'}
				</span>
			</div>
			{#each guild as a (a.role)}
				<div class="flex flex-col gap-1 py-2">
					<div class="flex items-center gap-3">
						<AgentBadge role={a.role} />
						<div class="min-w-0 flex-1">
							<div class="font-semibold">{a.name}</div>
							{#if !a.active.length}
								<div class="text-[13px] text-muted-foreground">
									{a.last ? `Last run ${timeAgo(a.last.createdAt)}` : 'No runs yet'}
								</div>
							{/if}
						</div>
						<span class="text-[13px] whitespace-nowrap text-muted-foreground">
							{#if a.running || a.queued}
								{[
									a.running && `${a.running} ${a.running === 1 ? 'run' : 'runs'}`,
									a.queued && `${a.queued} waiting`
								]
									.filter(Boolean)
									.join(' · ')}
							{:else}
								idle
							{/if}
						</span>
					</div>
					{#if a.active.length}
						<div class="ml-12 flex flex-col">
							{#each a.active.slice(0, 3) as r (r.id)}
								<RunLine run={r} {now} class="px-1 py-0.5" />
							{/each}
							{#if a.active.length > 3}
								<a
									href={resolve('/(app)/guild')}
									class="px-1 text-[13px] text-primary hover:underline"
								>
									and {a.active.length - 3} more
								</a>
							{/if}
						</div>
					{/if}
				</div>
			{/each}
			{#if gate}
				<div class="mt-2 border-t pt-3.5">
					<div class="flex justify-between text-[13px] text-foreground/80">
						<span>Model capacity</span>
						<span>
							{gate.inFlight} of {gate.limit} in use{gate.queued ? ` · ${gate.queued} waiting` : ''}
						</span>
					</div>
					<div class="mt-2 flex gap-1" aria-hidden="true">
						{#each Array.from({ length: Math.max(gate.limit, 1) }, (_, i) => i) as i (i)}
							<span class="h-2 flex-1 rounded {i < gate.inFlight ? 'bg-primary' : 'bg-chart-5'}"
							></span>
						{/each}
					</div>
					<p class="mt-1.5 text-xs text-muted-foreground">
						The limit adapts to how fast the model answers, up to {gate.hardCap}.
					</p>
				</div>
			{/if}
		</section>

		<section aria-labelledby="lately">
			<h2 id="lately" class="mb-2 text-[1.4rem] font-bold">Lately</h2>
			{#each finished.slice(0, 6) as r (r.id)}
				<a
					href={resolve('/(app)/guild/runs/[id]', { id: r.id })}
					class="flex gap-3.5 border-b py-2.5 text-sm hover:bg-muted/50"
				>
					<span class="w-11 shrink-0 text-[13px] text-muted-foreground tabular-nums">
						{formatTime(r.finishedAt!)}
					</span>
					<span class="min-w-0">
						<span class="font-semibold">{agentOf(r.role).name}</span>
						{outcomeLabels[r.status] ?? r.status}: {runTitle(r)}
					</span>
				</a>
			{:else}
				<p class="text-sm text-muted-foreground">{runs.isPending ? 'Loading…' : 'No runs yet.'}</p>
			{/each}
		</section>
	</aside>
</div>
