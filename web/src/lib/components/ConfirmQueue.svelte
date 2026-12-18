<script lang="ts">
	import { tick, untrack } from 'svelte';
	import { createQuery } from '@tanstack/svelte-query';
	import * as Empty from '#lib/components/ui/empty/index.js';
	import { Skeleton } from '#lib/components/ui/skeleton/index.js';
	import BookCheck from '@lucide/svelte/icons/book-check';
	import SplitView from '#lib/components/SplitView.svelte';
	import CappedList from '#lib/components/CappedList.svelte';
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import MemoryProposal from '#lib/components/MemoryProposal.svelte';
	import RefusalApproval from '#lib/components/RefusalApproval.svelte';
	import FactApproval from '#lib/components/catalog/FactApproval.svelte';
	import type { MemoryEntry, Refusal, ServiceFact } from '#lib/api/client.js';
	import { memoryQuery, refusalsQuery, unconfirmedFactsQuery } from '#lib/queries.js';
	import { factSentence } from '#lib/catalog.js';
	import { scopeLabel } from '#lib/memory.js';
	import { reveal, rowClass } from '#lib/split.js';
	import { formatDateTime, shortAge } from '#lib/format.js';

	// What waits for an engineer before agents may use it as knowledge: shared memories proposed
	// for the team, refuted memories an agent believes wrong, and the catalog's guesses about
	// services. One of Work's tabs (D106): it waits where everything else that waits for a person
	// does. `selected` is the entry the address names; `onselect` tells the page which one is
	// selected now. The page's search text and the repository it narrowed Work to filter the
	// entries; a memory names no repository, so it matches only when no repository is picked.
	let {
		selected = null,
		onselect,
		q = '',
		repository = ''
	}: {
		selected?: string | null;
		onselect?: (id: string) => void;
		q?: string;
		repository?: string;
	} = $props();

	const memory = createQuery(() => memoryQuery('review'));
	const refusals = createQuery(() => refusalsQuery());
	const facts = createQuery(() => unconfirmedFactsQuery());

	type Entry = { id: string; at: string; role: string; title: string; sub: string } & (
		| { kind: 'memory'; item: MemoryEntry }
		| { kind: 'refusal'; item: Refusal }
		| { kind: 'catalog'; item: ServiceFact }
	);

	// The Indexer proposes memories it learns from Jira; people propose the others.
	const memoryRole = (m: MemoryEntry) =>
		/jira|indexer/i.test(`${m.source} ${m.proposedBy.name}`) ? 'indexer' : '';

	const entries = $derived<Entry[]>(
		[
			...(memory.data ?? []).map((m) => ({
				kind: 'memory' as const,
				id: m.id,
				at: m.createdAt,
				role: memoryRole(m),
				title: m.content,
				sub: `${scopeLabel(m)} memory · proposed by ${m.proposedBy.name}`,
				item: m
			})),
			...(refusals.data ?? []).map((r) => ({
				kind: 'refusal' as const,
				id: r.id,
				at: r.createdAt,
				role: '',
				title: `Disputes: ${r.memory?.content ?? 'a memory'}`,
				sub: `${r.refuter} says: ${r.claim}`,
				item: r
			})),
			...(facts.data ?? []).map((f) => ({
				kind: 'catalog' as const,
				id: f.id,
				at: f.createdAt,
				role: 'indexer',
				title: factSentence(f),
				sub: `A guess about a service${f.repo ? ` · ${f.repo}` : ''}`,
				item: f
			}))
		].filter((e) => {
			const t = q.trim().toLowerCase();
			const textOk = !t || `${e.title} ${e.sub}`.toLowerCase().includes(t);
			const repoOk = !repository || (e.kind === 'catalog' && e.item.repo === repository);
			return textOk && repoOk;
		})
	);

	// The selection changes at once; when the selected entry leaves the list (confirmed or
	// rejected), the one that takes its place is selected.
	let picked = $state<string | null>(untrack(() => selected));
	let lastIndex = $state(0);
	const current = $derived(
		entries.find((e) => e.id === picked) ?? entries[Math.min(lastIndex, entries.length - 1)] ?? null
	);
	$effect(() => {
		const i = entries.findIndex((e) => e.id === picked);
		if (i >= 0) lastIndex = i;
		else if (picked && current) select(current.id);
	});

	let listEl = $state<HTMLElement>();
	let detailEl = $state<HTMLElement>();
	function select(id: string) {
		picked = id;
		onselect?.(id);
		void tick().then(() => {
			listEl
				?.querySelector(`[data-item="${CSS.escape(id)}"]`)
				?.scrollIntoView({ block: 'nearest' });
			reveal(detailEl);
		});
	}

	function onkeydown(e: KeyboardEvent) {
		if (e.metaKey || e.ctrlKey || e.altKey) return;
		const t = e.target as HTMLElement;
		if (t.closest('input, textarea, select, [contenteditable], [role="dialog"]')) return;
		const step = ['j', 'ArrowDown'].includes(e.key) ? 1 : ['k', 'ArrowUp'].includes(e.key) ? -1 : 0;
		const next = step && current ? entries[entries.indexOf(current) + step] : null;
		if (next) {
			e.preventDefault();
			select(next.id);
		}
	}
</script>

<svelte:window {onkeydown} />

{#if memory.isPending || refusals.isPending || facts.isPending}
	<div class="flex flex-col gap-3 px-(--gx) py-5" aria-busy="true" aria-label="Loading">
		{#each { length: 4 }, i (i)}
			<Skeleton class="h-11 w-full max-w-3xl rounded-lg" />
		{/each}
	</div>
{:else if entries.length === 0}
	<div class="grid flex-1 place-items-center p-8">
		<Empty.Root>
			<Empty.Header>
				<Empty.Media variant="icon"><BookCheck /></Empty.Media>
				<Empty.Title>
					{q.trim() || repository ? 'Nothing matches' : 'Nothing to confirm'}
				</Empty.Title>
				<Empty.Description>
					{#if q.trim() || repository}
						No memory, refusal or catalog guess matches these filters.
					{:else}
						Shared memories and refusals wait here before agents use them, and the catalog's guesses
						about services before they count.
					{/if}
				</Empty.Description>
			</Empty.Header>
		</Empty.Root>
	</div>
{:else}
	<SplitView
		label="To confirm"
		bind:listElement={listEl}
		bind:detailElement={detailEl}
		listWidth="34rem"
	>
		{#snippet list()}
			<h2
				class="sticky top-0 z-10 flex items-center gap-2.5 border-b bg-muted px-(--gx) py-2 text-[15px] leading-6 font-bold"
			>
				Knowledge to confirm
				<span
					class="rounded-full bg-background px-2 font-sans text-xs leading-5 font-semibold tracking-normal tabular-nums"
				>
					{entries.length}
				</span>
				<span
					class="ml-auto truncate pr-1 pl-4 font-sans text-xs leading-5 font-normal tracking-normal text-muted-foreground"
				>
					Agents use it once a second engineer agrees
				</span>
			</h2>
			<CappedList
				items={entries}
				selectedIndex={current ? entries.indexOf(current) : -1}
				buttonClass="py-2 pr-5 pl-(--gx)"
			>
				{#snippet rows(visible)}
					{#each visible as e (e.kind + e.id)}
						<button
							type="button"
							data-item={e.id}
							class={rowClass(current?.id === e.id)}
							aria-current={current?.id === e.id}
							onclick={() => select(e.id)}
						>
							<span class="flex items-center gap-3">
								{#if e.role}
									<AgentBadge role={e.role} size="sm" />
								{:else}
									<span class="size-7 shrink-0 rounded-lg bg-muted" aria-hidden="true"></span>
								{/if}
								<span class="flex min-w-0 flex-1 flex-col">
									<span class="truncate text-sm leading-5 font-medium">{e.title}</span>
									<span class="truncate text-xs leading-4 text-muted-foreground">{e.sub}</span>
								</span>
								<time
									datetime={e.at}
									title={formatDateTime(e.at)}
									class="text-[13px] text-muted-foreground tabular-nums"
								>
									{shortAge(e.at)}
								</time>
							</span>
						</button>
					{/each}
				{/snippet}
			</CappedList>
		{/snippet}
		{#snippet detail()}
			{#if current}
				{#key current.kind + current.id}
					<div class="flex flex-1 animate-in flex-col duration-200 fade-in">
						{#if current.kind === 'memory'}
							<MemoryProposal entry={current.item} role={current.role} />
						{:else if current.kind === 'refusal'}
							<RefusalApproval refusal={current.item} role={current.role} />
						{:else}
							<FactApproval fact={current.item} />
						{/if}
					</div>
				{/key}
			{/if}
		{/snippet}
	</SplitView>
{/if}
