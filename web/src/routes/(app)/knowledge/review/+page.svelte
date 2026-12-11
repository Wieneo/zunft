<script lang="ts">
	import { createQuery } from '@tanstack/svelte-query';
	import { page } from '$app/state';
	import * as Empty from '#lib/components/ui/empty/index.js';
	import BookCheck from '@lucide/svelte/icons/book-check';
	import SplitView from '#lib/components/SplitView.svelte';
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import MemoryProposal from '#lib/components/MemoryProposal.svelte';
	import FactApproval from '#lib/components/catalog/FactApproval.svelte';
	import type { MemoryEntry, ServiceFact } from '#lib/api/client.js';
	import { memoryQuery, unconfirmedFactsQuery } from '#lib/queries.js';
	import { factSentence } from '#lib/catalog.js';
	import { scopeLabel } from '#lib/memory.js';
	import { rowClass } from '#lib/split.js';
	import { timeAgo } from '#lib/format.js';
	import { cn } from '#lib/utils.js';

	// What waits for an engineer before agents may use it as knowledge: shared memories proposed
	// for the team, and the catalog's guesses about services (D101: everything else that waits for
	// people is in Work, inside its case).
	const memory = createQuery(() => memoryQuery('review'));
	const facts = createQuery(() => unconfirmedFactsQuery());

	type Entry =
		| {
				kind: 'memory';
				id: string;
				at: string;
				role: string;
				title: string;
				sub: string;
				item: MemoryEntry;
		  }
		| {
				kind: 'catalog';
				id: string;
				at: string;
				role: string;
				title: string;
				sub: string;
				item: ServiceFact;
		  };

	// The Indexer proposes memories it learns from Jira; people propose the others.
	const memoryRole = (m: MemoryEntry) =>
		/jira|indexer/i.test(`${m.source} ${m.proposedBy.name}`) ? 'indexer' : '';

	const entries = $derived<Entry[]>([
		...(memory.data ?? []).map((m) => ({
			kind: 'memory' as const,
			id: m.id,
			at: m.createdAt,
			role: memoryRole(m),
			title: m.content,
			sub: `${scopeLabel(m)} memory · proposed by ${m.proposedBy.name}`,
			item: m
		})),
		...(facts.data ?? []).map((f) => ({
			kind: 'catalog' as const,
			id: f.id,
			at: f.createdAt,
			role: 'indexer',
			title: factSentence(f),
			sub: f.repo || 'Catalog',
			item: f
		}))
	]);

	let selectedId = $state<string | null>(page.url.searchParams.get('item'));
	const current = $derived(entries.find((e) => e.id === selectedId) ?? entries[0] ?? null);
	let detailEl: HTMLElement | undefined = $state();

	function select(id: string) {
		selectedId = id;
		detailEl?.scrollTo({ top: 0 });
		document.getElementById('review-' + id)?.scrollIntoView({ block: 'nearest' });
	}

	function onkeydown(e: KeyboardEvent) {
		const t = e.target as HTMLElement;
		if (e.metaKey || e.ctrlKey || e.altKey) return;
		if (t.closest('input, textarea, select, [contenteditable], [role="dialog"]')) return;
		const step = ['j', 'ArrowDown'].includes(e.key) ? 1 : ['k', 'ArrowUp'].includes(e.key) ? -1 : 0;
		const ids = entries.map((x) => x.id);
		const next = ids[ids.indexOf(current?.id ?? '') + step];
		if (step && next) {
			e.preventDefault();
			select(next);
		}
	}
</script>

<svelte:window {onkeydown} />

{#if memory.isPending || facts.isPending}
	<p class="text-muted-foreground">Loading…</p>
{:else if entries.length === 0}
	<Empty.Root class="rounded-2xl border border-dashed">
		<Empty.Header>
			<Empty.Media variant="icon"><BookCheck /></Empty.Media>
			<Empty.Title>Nothing to review</Empty.Title>
			<Empty.Description>
				Shared memories wait here before agents use them, and the catalog's guesses about services
				before they count.
			</Empty.Description>
		</Empty.Header>
	</Empty.Root>
{:else}
	<SplitView label="To review" bind:detailElement={detailEl}>
		{#snippet list()}
			{#each entries as e (e.kind + e.id)}
				<button
					id="review-{e.id}"
					type="button"
					class={cn(rowClass(current?.id === e.id), 'flex-row items-start gap-3')}
					aria-current={current?.id === e.id}
					onclick={() => select(e.id)}
				>
					{#if e.role}
						<AgentBadge role={e.role} size="sm" class="mt-0.5" />
					{:else}
						<span class="mt-0.5 size-7 shrink-0 rounded-lg bg-muted" aria-hidden="true"></span>
					{/if}
					<span class="flex min-w-0 flex-1 flex-col gap-0.5">
						<span class="flex gap-2 text-xs text-muted-foreground">
							<span class="font-semibold text-foreground/80">
								{e.kind === 'memory' ? 'Memory' : 'Catalog'}
							</span>
							<span class="ml-auto shrink-0">{timeAgo(e.at)}</span>
						</span>
						<span class="line-clamp-2 text-sm leading-snug font-semibold">{e.title}</span>
						<span class="truncate text-xs text-muted-foreground">{e.sub}</span>
					</span>
				</button>
			{/each}
		{/snippet}
		{#snippet detail()}
			{#if current}
				{#key current.kind + current.id}
					{#if current.kind === 'memory'}
						<MemoryProposal entry={current.item} role={current.role} />
					{:else}
						<FactApproval fact={current.item} />
					{/if}
				{/key}
			{/if}
		{/snippet}
	</SplitView>
{/if}
