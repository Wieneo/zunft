<script lang="ts">
	import { createQuery } from '@tanstack/svelte-query';
	import * as Empty from '#lib/components/ui/empty/index.js';
	import * as Tabs from '#lib/components/ui/tabs/index.js';
	import MessageSquare from '@lucide/svelte/icons/message-square';
	import PageHeader from '#lib/components/PageHeader.svelte';
	import SplitView from '#lib/components/SplitView.svelte';
	import ConsultDetail from '#lib/components/ConsultDetail.svelte';
	import { consultStatsQuery, consultsQuery } from '#lib/queries.js';
	import { consultStatus, draftedBy } from '#lib/consults.js';
	import { rowClass } from '#lib/split.js';
	import { timeAgo } from '#lib/format.js';
	import { cn } from '#lib/utils.js';

	// Consults (egress.md): generic questions agents want to ask an external model, and everything
	// that left. Agents draft them; engineers check, approve and send them, or answer them.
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
	let detailEl: HTMLElement | undefined = $state();

	const labels: Record<Tab, string> = {
		open: 'Open',
		approved: 'Approved',
		answered: 'Answered',
		closed: 'Closed'
	};
	const empty: Record<Tab, string> = {
		open: 'No consults wait for an engineer.',
		approved: 'No approved consults wait for their answer.',
		answered: 'No answered consults yet.',
		closed: 'No rejected or withdrawn consults.'
	};
</script>

<PageHeader
	title="Consults"
	description="Generic questions agents want to ask an external model. Checked automatically, then approved and sent by an engineer; or answered by the team, and nothing leaves."
/>

{#if stats.data}
	<p class="mb-3 text-sm text-muted-foreground">
		{stats.data.last24h} of {stats.data.dailyLimit} consults approved in the last 24 hours;
		{stats.data.days.reduce((n, d) => n + d.approved, 0)} in the last 30 days.
	</p>
{/if}

{#if all.isPending}
	<p class="text-muted-foreground">Loading…</p>
{:else if (all.data ?? []).length === 0}
	<Empty.Root class="rounded-xl border border-dashed">
		<Empty.Header>
			<Empty.Media variant="icon"><MessageSquare /></Empty.Media>
			<Empty.Title>No consults yet</Empty.Title>
			<Empty.Description>
				Agents draft consults when they need a generic answer from outside: engineers' laptop agents
				with draft_consult. Each one waits here until an engineer approves and sends it, or answers
				it.
			</Empty.Description>
		</Empty.Header>
	</Empty.Root>
{:else}
	<Tabs.Root value={tab} onValueChange={(v) => (tab = v as Tab)} class="mb-3">
		<Tabs.List>
			{#each Object.keys(labels) as Tab[] as t (t)}
				<Tabs.Trigger value={t}>
					{labels[t]}
					<span class="ml-1.5 text-muted-foreground tabular-nums">{byTab[t].length}</span>
				</Tabs.Trigger>
			{/each}
		</Tabs.List>
	</Tabs.Root>

	<SplitView label="Consults" bind:detailElement={detailEl}>
		{#snippet list()}
			{#each items as c (c.id)}
				<button
					type="button"
					class={rowClass(selected?.id === c.id)}
					onclick={() => {
						selectedId = c.id;
						detailEl?.scrollTo({ top: 0 });
					}}
				>
					<span class="line-clamp-2 text-sm font-medium">{c.question}</span>
					<span
						class={cn(
							'truncate text-xs',
							c.status === 'blocked' ? 'text-destructive' : 'text-muted-foreground'
						)}
					>
						{consultStatus[c.status].label} · {draftedBy(c)} · {timeAgo(c.createdAt)}
					</span>
				</button>
			{:else}
				<p class="p-4 text-sm text-muted-foreground">{empty[tab]}</p>
			{/each}
		{/snippet}
		{#snippet detail()}
			{#if selected}
				{#key selected.id}
					<ConsultDetail item={selected} />
				{/key}
			{/if}
		{/snippet}
	</SplitView>
{/if}
