<script lang="ts">
	import { tick } from 'svelte';
	import { createQuery } from '@tanstack/svelte-query';
	import { resolve } from '$app/paths';
	import * as Empty from '#lib/components/ui/empty/index.js';
	import { Skeleton } from '#lib/components/ui/skeleton/index.js';
	import MessageSquare from '@lucide/svelte/icons/message-square';
	import Segmented from '#lib/components/Segmented.svelte';
	import SplitView from '#lib/components/SplitView.svelte';
	import ConsultDetail from '#lib/components/ConsultDetail.svelte';
	import type { Consult } from '#lib/api/client.js';
	import { consultStatsQuery, consultsQuery } from '#lib/queries.js';
	import { consultStatus, draftedBy } from '#lib/consults.js';
	import { reveal, rowClass } from '#lib/split.js';
	import { formatDateTime, shortAge } from '#lib/format.js';
	import { cn } from '#lib/utils.js';

	// The record of consults (egress.md, D106): every generic question an agent wanted to ask an
	// external model, with its checks, who let it go and the answer. The ones that wait for a
	// person are also in Work; this page is where one looks a consult or its answer up.
	const all = createQuery(() => consultsQuery());
	const stats = createQuery(() => consultStatsQuery());

	type Tab = 'open' | 'approved' | 'answered' | 'closed';
	let tab = $state<Tab>('open');
	const byTab = $derived({
		open: (all.data ?? []).filter((c) => c.status === 'blocked' || c.status === 'waiting'),
		approved: (all.data ?? []).filter((c) => c.status === 'approved'),
		answered: (all.data ?? []).filter((c) => c.status === 'answered'),
		closed: (all.data ?? []).filter((c) => c.status === 'rejected' || c.status === 'withdrawn')
	});
	const items = $derived(byTab[tab]);
	let selectedId = $state<string | null>(null);
	const selected = $derived(items.find((c) => c.id === selectedId) ?? items[0] ?? null);
	let detailEl = $state<HTMLElement>();

	function select(c: Consult) {
		selectedId = c.id;
		void tick().then(() => reveal(detailEl));
	}
	const empty: Record<Tab, string> = {
		open: 'No consults wait for an engineer.',
		approved: 'No approved consults wait for their answer.',
		answered: 'No answered consults yet.',
		closed: 'No rejected or withdrawn consults.'
	};
</script>

<svelte:head><title>Consults · Zunft</title></svelte:head>

<div class="fill-window">
	<div class="flex shrink-0 flex-wrap items-center gap-x-4 gap-y-2 border-b px-(--gx) py-2.5">
		<h1 class="text-xl leading-8 font-bold">Consults</h1>
		<Segmented
			label="Show"
			value={tab}
			onchange={(t) => (tab = t)}
			items={[
				{ id: 'open', label: 'Open', count: byTab.open.length },
				{ id: 'approved', label: 'Approved', count: byTab.approved.length },
				{ id: 'answered', label: 'Answered', count: byTab.answered.length },
				{ id: 'closed', label: 'Closed', count: byTab.closed.length }
			]}
		/>
		<span class="flex-1"></span>
		{#if stats.data}
			<p class="text-[13px] leading-5 text-muted-foreground">
				{stats.data.last24h} of {stats.data.dailyLimit} approved in the last 24 hours,
				{stats.data.days.reduce((n, d) => n + d.approved, 0)} in the last 30 days
			</p>
		{/if}
	</div>

	{#if all.isPending}
		<div
			class="flex flex-col gap-3 px-(--gx) py-5"
			aria-busy="true"
			aria-label="Loading the consults"
		>
			{#each { length: 4 }, i (i)}
				<Skeleton class="h-11 w-full max-w-3xl rounded-lg" />
			{/each}
		</div>
	{:else if (all.data ?? []).length === 0}
		<div class="grid flex-1 place-items-center p-8">
			<Empty.Root>
				<Empty.Header>
					<Empty.Media variant="icon"><MessageSquare /></Empty.Media>
					<Empty.Title>No consults yet</Empty.Title>
					<Empty.Description>
						Agents draft a consult when they need a generic answer from outside: engineers' laptop
						agents with draft_consult. Each waits until an engineer approves and sends it, or
						answers it.
					</Empty.Description>
				</Empty.Header>
			</Empty.Root>
		</div>
	{:else}
		<SplitView label="Consults" bind:detailElement={detailEl} listWidth="34rem">
			{#snippet list()}
				<p class="border-b border-border/60 px-(--gx) py-2 text-xs leading-5 text-muted-foreground">
					Generic questions for an external model: checked automatically, then approved and sent by
					an engineer, or answered by the team. What waits for someone is also in
					<a href={resolve('/(app)/work')} class="font-medium text-primary hover:underline">
						Work
					</a>.
				</p>
				{#each items as c (c.id)}
					<button
						type="button"
						class={rowClass(selected?.id === c.id)}
						aria-current={selected?.id === c.id}
						onclick={() => select(c)}
					>
						<span class="flex items-center gap-3">
							<span class="flex min-w-0 flex-1 flex-col">
								<span class="truncate text-sm leading-5 font-medium">{c.question}</span>
								<span
									class={cn(
										'truncate text-xs leading-4',
										c.status === 'blocked' ? 'text-destructive' : 'text-muted-foreground'
									)}
								>
									{consultStatus[c.status].label} · {draftedBy(c)}
								</span>
							</span>
							<time
								datetime={c.createdAt}
								title={formatDateTime(c.createdAt)}
								class="shrink-0 text-[13px] text-muted-foreground tabular-nums"
							>
								{shortAge(c.createdAt)}
							</time>
						</span>
					</button>
				{:else}
					<p class="px-(--gx) py-4 text-sm text-muted-foreground">{empty[tab]}</p>
				{/each}
			{/snippet}
			{#snippet detail()}
				{#if selected}
					{#key selected.id}
						<div class="flex flex-1 animate-in flex-col duration-200 fade-in">
							<ConsultDetail item={selected} />
						</div>
					{/key}
				{/if}
			{/snippet}
		</SplitView>
	{/if}
</div>
