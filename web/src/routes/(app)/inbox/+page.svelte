<script lang="ts">
	import { page } from '$app/state';
	import * as Empty from '#lib/components/ui/empty/index.js';
	import Inbox from '@lucide/svelte/icons/inbox';
	import MessageSquare from '@lucide/svelte/icons/message-square';
	import PageHeader from '#lib/components/PageHeader.svelte';
	import SplitView from '#lib/components/SplitView.svelte';
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import OutboxDetail from '#lib/components/OutboxDetail.svelte';
	import ReviewPost from '#lib/components/ReviewPost.svelte';
	import ConsultDetail from '#lib/components/ConsultDetail.svelte';
	import DependencyRequestDetail from '#lib/components/DependencyRequestDetail.svelte';
	import EngineerQuestionDetail from '#lib/components/EngineerQuestionDetail.svelte';
	import FactApproval from '#lib/components/catalog/FactApproval.svelte';
	import FindingDetail from '#lib/components/FindingDetail.svelte';
	import RepoFilter from '#lib/components/RepoFilter.svelte';
	import { filtering, showAll, shows } from '#lib/inbox-filter.svelte.js';
	import MemoryProposal from '#lib/components/MemoryProposal.svelte';
	import { inboxData, kindLabels, type InboxKind } from '#lib/inbox.svelte.js';
	import { rowClass } from '#lib/split.js';
	import { timeAgo } from '#lib/format.js';
	import { cn } from '#lib/utils.js';

	// The Inbox: everything that waits for a person, in one list; the selected item on the right.
	// j/k or the arrow keys move through the list.
	const inbox = inboxData();

	const filters: { value: InboxKind | 'all'; label: string }[] = [
		{ value: 'all', label: 'All' },
		{ value: 'change', label: 'Changes' },
		{ value: 'fix', label: 'Fixes' },
		{ value: 'review', label: 'Reviews' },
		{ value: 'dependencies', label: 'Dependencies' },
		{ value: 'memory', label: 'Knowledge' },
		{ value: 'handled', label: 'Handled elsewhere' },
		{ value: 'finding', label: 'Findings' },
		{ value: 'question', label: 'Questions' },
		{ value: 'catalog', label: 'Catalog' }
	];
	let filter = $state<InboxKind | 'all'>('all');
	let text = $state('');
	// Items per repository, for the repository filter.
	const repoCounts = $derived.by(() => {
		const m = new Map<string, number>();
		for (const e of inbox.entries) m.set(e.repo, (m.get(e.repo) ?? 0) + 1);
		return m;
	});
	// What the repository filter and the text leave; the kinds count within that.
	const matching = $derived.by(() => {
		const q = text.trim().toLowerCase();
		return inbox.entries.filter(
			(e) => shows(e.repo) && (!q || `${e.title} ${e.sub} ${e.repo}`.toLowerCase().includes(q))
		);
	});
	// A filter shows its own kind; Questions shows the Engineer's questions as well as consults.
	const inFilter = (kind: InboxKind, f: InboxKind | 'all') =>
		f === 'all' || kind === f || (f === 'question' && kind === 'ask');
	const count = (k: InboxKind | 'all') => matching.filter((e) => inFilter(e.kind, k)).length;
	const shown = $derived(matching.filter((e) => inFilter(e.kind, filter)));
	const narrowed = $derived(filtering() || text.trim() !== '');
	function clearFilters() {
		showAll();
		text = '';
		filter = 'all';
	}

	// A link from the home page selects its item.
	let selectedId = $state<string | null>(page.url.searchParams.get('item'));
	const current = $derived(shown.find((e) => e.id === selectedId) ?? shown[0] ?? null);
	let detailEl: HTMLElement | undefined = $state();

	function select(id: string) {
		selectedId = id;
		detailEl?.scrollTo({ top: 0 });
		document.getElementById('inbox-' + id)?.scrollIntoView({ block: 'nearest' });
	}

	function onkeydown(e: KeyboardEvent) {
		const t = e.target as HTMLElement;
		if (e.metaKey || e.ctrlKey || e.altKey) return;
		if (t.closest('input, textarea, select, [contenteditable], [role="dialog"]')) return;
		const step = ['j', 'ArrowDown'].includes(e.key) ? 1 : ['k', 'ArrowUp'].includes(e.key) ? -1 : 0;
		const ids = shown.map((x) => x.id);
		const next = ids[ids.indexOf(current?.id ?? '') + step];
		if (step && next) {
			e.preventDefault();
			select(next);
		}
	}
</script>

<svelte:window {onkeydown} />

<PageHeader
	title="Inbox"
	description="Agents don't push, remember or ask outside on their own. What they want to do waits here for a person, and so do their findings."
></PageHeader>

{#if inbox.entries.length}
	<div class="-mt-2 mb-4 flex flex-wrap items-center gap-2">
		<div role="group" aria-label="Show" class="flex flex-wrap gap-1.5">
			{#each filters as f (f.value)}
				<button
					type="button"
					aria-pressed={filter === f.value}
					onclick={() => (filter = f.value)}
					class={cn(
						'h-9 rounded-full px-3.5 text-sm transition-colors',
						filter === f.value
							? 'bg-foreground font-medium text-background'
							: 'border bg-background hover:bg-muted',
						f.value !== 'all' &&
							count(f.value) === 0 &&
							filter !== f.value &&
							'text-muted-foreground'
					)}
				>
					{f.label} <span class="tabular-nums">{count(f.value)}</span>
				</button>
			{/each}
		</div>
		<span class="flex-1"></span>
		<RepoFilter counts={repoCounts} />
		<label class="sr-only" for="inbox-text">Filter by text</label>
		<input
			id="inbox-text"
			type="search"
			bind:value={text}
			placeholder="Filter by text"
			class="h-9 w-52 rounded-full border border-input bg-background px-3.5 text-sm outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50"
		/>
	</div>
{/if}

{#if inbox.pending}
	<p class="text-muted-foreground">Loading…</p>
{:else if inbox.entries.length === 0}
	<Empty.Root class="rounded-2xl border border-dashed">
		<Empty.Header>
			<Empty.Media variant="icon"><Inbox /></Empty.Media>
			<Empty.Title>Nothing waits for you</Empty.Title>
			<Empty.Description>
				Branches wait here before Zunft pushes them, reviews before Zunft posts them on pull
				requests, the Engineer's questions until someone answers them, dependencies agents ask for
				before Zunft fetches them, proposed shared memories before agents use them, consults before
				anything goes to an external model, catalog guesses before they count, and new findings
				until someone looks at them.
			</Empty.Description>
		</Empty.Header>
	</Empty.Root>
{:else}
	<SplitView label="Waiting items" bind:detailElement={detailEl}>
		{#snippet list()}
			{#each shown as e (e.kind + e.id)}
				<button
					id="inbox-{e.id}"
					type="button"
					class={cn(rowClass(current?.id === e.id), 'flex-row items-start gap-3')}
					aria-current={current?.id === e.id}
					onclick={() => select(e.id)}
				>
					{#if e.role}
						<AgentBadge role={e.role} size="sm" class="mt-0.5" />
					{:else}
						<span
							class="mt-0.5 grid size-7 shrink-0 place-items-center rounded-lg bg-foreground text-background"
						>
							<MessageSquare class="size-4" />
						</span>
					{/if}
					<span class="flex min-w-0 flex-1 flex-col gap-0.5">
						<span class="flex gap-2 text-xs text-muted-foreground">
							<span class="font-semibold text-foreground/80">{kindLabels[e.kind]}</span>
							<span class="ml-auto shrink-0">{timeAgo(e.at)}</span>
						</span>
						<span class="line-clamp-2 text-sm leading-snug font-semibold">{e.title}</span>
						<span class="truncate text-xs text-muted-foreground">{e.sub}</span>
					</span>
				</button>
			{:else}
				<p class="p-4 text-sm text-muted-foreground">
					{narrowed ? 'Nothing matches the filters.' : 'Nothing of this kind waits.'}
					{#if narrowed}
						<button type="button" class="text-primary hover:underline" onclick={clearFilters}>
							Show everything
						</button>
					{/if}
				</p>
			{/each}
		{/snippet}
		{#snippet detail()}
			{#if current}
				{#key current.kind + current.id}
					{#if current.kind === 'change'}
						<OutboxDetail item={current.item} />
					{:else if current.kind === 'fix'}
						<OutboxDetail item={current.item} finding={current.finding} />
					{:else if current.kind === 'review'}
						<ReviewPost item={current.item} />
					{:else if current.kind === 'ask'}
						<EngineerQuestionDetail item={current.item} />
					{:else if current.kind === 'dependencies'}
						<DependencyRequestDetail item={current.item} />
					{:else if current.kind === 'memory'}
						<MemoryProposal entry={current.item} role={current.role} />
					{:else if current.kind === 'question'}
						<ConsultDetail item={current.item} />
					{:else if current.kind === 'catalog'}
						<FactApproval fact={current.item} />
					{:else if current.kind === 'handled'}
						<FindingDetail finding={current.item.finding} />
					{:else}
						<FindingDetail finding={current.item} />
					{/if}
				{/key}
			{/if}
		{/snippet}
	</SplitView>
	<p class="mt-2 flex flex-wrap gap-x-4 text-xs text-muted-foreground">
		{#if narrowed}
			<span>
				Showing {matching.length} of {inbox.entries.length}.
				<button type="button" class="text-primary hover:underline" onclick={clearFilters}>
					Show everything
				</button>
			</span>
		{/if}
		<span class="hidden lg:inline">
			<kbd class="rounded border px-1 font-mono">j</kbd> /
			<kbd class="rounded border px-1 font-mono">k</kbd> move through the list.
		</span>
	</p>
{/if}
