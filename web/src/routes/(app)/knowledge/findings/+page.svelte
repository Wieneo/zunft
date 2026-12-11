<script lang="ts">
	import { createQuery } from '@tanstack/svelte-query';
	import { page } from '$app/state';
	import * as Empty from '#lib/components/ui/empty/index.js';
	import * as Tabs from '#lib/components/ui/tabs/index.js';
	import Flag from '@lucide/svelte/icons/flag';
	import PageHeader from '#lib/components/PageHeader.svelte';
	import SplitView from '#lib/components/SplitView.svelte';
	import FindingDetail from '#lib/components/FindingDetail.svelte';
	import type { Finding } from '#lib/api/client.js';
	import { findingStatsQuery, findingsQuery } from '#lib/queries.js';
	import { rowClass } from '#lib/split.js';
	import { timeAgo } from '#lib/format.js';
	import { cn } from '#lib/utils.js';

	// What the Auditor found (D81): an agent per repository, each finding with its file and line,
	// checked by Zunft. Engineers acknowledge, resolve or dismiss with a reason; a dismissed one
	// stays dismissed when the Auditor reports it again.
	const all = createQuery(() => findingsQuery());
	const stats = createQuery(() => findingStatsQuery());

	type Tab = 'open' | 'dismissed' | 'resolved';
	let tab = $state<Tab>('open');
	const byTab = $derived({
		open: (all.data ?? []).filter((f) => f.status === 'new' || f.status === 'acknowledged'),
		dismissed: (all.data ?? []).filter((f) => f.status === 'dismissed'),
		resolved: (all.data ?? []).filter((f) => f.status === 'resolved')
	});
	const items = $derived(byTab[tab]);
	let selectedId = $state<string | null>(null);
	const selected = $derived(items.find((f) => f.id === selectedId) ?? items[0] ?? null);
	let detailEl: HTMLElement | undefined = $state();

	// A link to one finding (?id=): once the list loaded, show it in the tab its status belongs to.
	const deepId = $derived(page.url.searchParams.get('id') ?? '');
	let deepLinked = $state(false);
	$effect(() => {
		if (deepLinked || !deepId || !all.data) return;
		const f = all.data.find((x) => x.id === deepId);
		if (f) {
			tab = f.status === 'dismissed' ? 'dismissed' : f.status === 'resolved' ? 'resolved' : 'open';
			selectedId = f.id;
		}
		deepLinked = true;
	});

	function select(f: Finding) {
		selectedId = f.id;
		detailEl?.scrollTo({ top: 0 });
	}

	const severityDot = {
		high: 'bg-destructive',
		medium: 'bg-warning',
		low: 'bg-muted-foreground/50'
	};
	// The kind of finding: the Auditor's category, or the rule of a finding from before (D81).
	const category = (detector: string) => detector.replace(/^auditor:/, '');
</script>

<PageHeader
	title="Findings"
	description="Every finding, open or decided. New ones also wait in the Inbox. The Auditor reads each repository, and Zunft checks every finding's file and line before it shows here."
/>

{#if all.isPending}
	<p class="text-muted-foreground">Loading…</p>
{:else if (all.data ?? []).length === 0}
	<Empty.Root class="rounded-xl border border-dashed">
		<Empty.Header>
			<Empty.Media variant="icon"><Flag /></Empty.Media>
			<Empty.Title>No findings</Empty.Title>
			<Empty.Description>
				The Auditor reads each repository once its default branch has moved, at most once a week, or
				when someone starts an audit on the repository's page.
			</Empty.Description>
		</Empty.Header>
	</Empty.Root>
{:else}
	<Tabs.Root value={tab} onValueChange={(v) => (tab = v as Tab)} class="mb-3">
		<Tabs.List>
			<Tabs.Trigger value="open">
				Open <span class="ml-1.5 text-muted-foreground tabular-nums">{byTab.open.length}</span>
			</Tabs.Trigger>
			<Tabs.Trigger value="dismissed">
				Dismissed
				<span class="ml-1.5 text-muted-foreground tabular-nums">{byTab.dismissed.length}</span>
			</Tabs.Trigger>
			<Tabs.Trigger value="resolved">
				Resolved
				<span class="ml-1.5 text-muted-foreground tabular-nums">{byTab.resolved.length}</span>
			</Tabs.Trigger>
		</Tabs.List>
	</Tabs.Root>

	<SplitView label="Findings" bind:detailElement={detailEl}>
		{#snippet list()}
			{#each items as f (f.id)}
				<button type="button" class={rowClass(selected?.id === f.id)} onclick={() => select(f)}>
					<span class="flex items-start gap-2">
						<span
							class={cn('mt-1.5 size-2 shrink-0 rounded-full', severityDot[f.severity])}
							aria-label={f.severity}
						></span>
						<span class="line-clamp-2 text-sm font-medium">{f.title}</span>
					</span>
					<span class="truncate pl-4 text-xs text-muted-foreground">
						{f.repo || f.services.join(', ')} · {timeAgo(f.lastSeen)}
					</span>
				</button>
			{:else}
				<p class="p-4 text-sm text-muted-foreground">Nothing here.</p>
			{/each}
		{/snippet}
		{#snippet detail()}
			{#if selected}
				{#key selected.id}
					<FindingDetail finding={selected} />
				{/key}
			{/if}
		{/snippet}
	</SplitView>

	{#if stats.data?.length}
		<details class="mt-4 rounded-xl border bg-card text-sm">
			<summary class="cursor-pointer px-4 py-2.5 text-muted-foreground hover:text-foreground">
				How each kind of finding fared
			</summary>
			<div class="overflow-x-auto border-t">
				<table class="w-full text-left">
					<thead class="text-xs text-muted-foreground">
						<tr>
							<th class="px-4 py-2 font-medium">Kind</th>
							<th class="px-4 py-2 text-right font-medium">Open</th>
							<th class="px-4 py-2 text-right font-medium">Resolved</th>
							<th class="px-4 py-2 text-right font-medium">Dismissed</th>
						</tr>
					</thead>
					<tbody>
						{#each stats.data as s (s.detector)}
							<tr class="border-t">
								<td class="px-4 py-2 text-xs">{category(s.detector)}</td>
								<td class="px-4 py-2 text-right tabular-nums">{s.open}</td>
								<td class="px-4 py-2 text-right tabular-nums">{s.resolved}</td>
								<td class="px-4 py-2 text-right tabular-nums">{s.dismissed}</td>
							</tr>
						{/each}
					</tbody>
				</table>
			</div>
		</details>
	{/if}
{/if}
