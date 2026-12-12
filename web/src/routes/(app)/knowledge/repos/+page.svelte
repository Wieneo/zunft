<script lang="ts">
	import { createQuery } from '@tanstack/svelte-query';
	import { page } from '$app/state';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import type { ResolvedPathname } from '$app/types';
	import * as Empty from '#lib/components/ui/empty/index.js';
	import Boxes from '@lucide/svelte/icons/boxes';
	import PageHeader from '#lib/components/PageHeader.svelte';
	import Segmented from '#lib/components/Segmented.svelte';
	import ServicesView from '#lib/components/catalog/ServicesView.svelte';
	import { api, unwrap, type CatalogRepo } from '#lib/api/client.js';
	import { catalogReposQuery } from '#lib/queries.js';
	import { cn } from '#lib/utils.js';

	// The catalog's repositories (D77, design B): every repository from our git servers,
	// found by what it does. A card opens the repository's page. The services that run from them
	// are the page's second view (D106): `?view=services`, with `service=` naming the one to open.
	type View = 'repos' | 'services';
	const view = $derived<View>(
		page.url.searchParams.get('view') === 'services' ? 'services' : 'repos'
	);
	const views: { id: View; label: string }[] = [
		{ id: 'repos', label: 'Repositories' },
		{ id: 'services', label: 'Services' }
	];
	function show(v: View) {
		const path = resolve('/(app)/knowledge/repos');
		void goto(v === 'services' ? (`${path}?view=services` as ResolvedPathname) : path, {
			replace: true,
			reset: false
		});
	}

	const repos = createQuery(() => catalogReposQuery());
	const all = $derived(repos.data ?? []);

	// Search: by what the summaries say, and by name.
	let query = $state('');
	let hits = $state<string[] | null>(null);
	let timer: ReturnType<typeof setTimeout> | undefined;
	$effect(() => {
		const q = query.trim();
		clearTimeout(timer);
		if (!q) {
			hits = null;
			return;
		}
		timer = setTimeout(() => void search(q), 250);
	});

	async function search(q: string) {
		try {
			const found = await unwrap(api.GET('/api/repos/search', { params: { query: { q } } }));
			if (query.trim() === q) hits = found.map((h) => h.repoId);
		} catch {
			hits = [];
		}
	}

	// Filters: a server, a kind, or what needs attention.
	const handLabel = 'Added by hand';
	let server = $state<string | null>(null);
	let kind = $state<string | null>(null);
	let attention = $state(false);
	const servers = $derived([...new Set(all.map((r) => r.source || handLabel))].sort());
	const kinds = $derived([...new Set(all.map((r) => r.kind).filter(Boolean))].sort());
	const needing = $derived(all.filter((r) => r.needsAttention).length);

	const shown = $derived.by(() => {
		let list = all.filter(
			(r) =>
				(!server || (r.source || handLabel) === server) &&
				(!kind || r.kind === kind) &&
				(!attention || r.needsAttention)
		);
		if (hits) {
			const rank = new Map(hits.map((id, i) => [id, i]));
			list = list.filter((r) => rank.has(r.id)).sort((a, b) => rank.get(a.id)! - rank.get(b.id)!);
		}
		return list;
	});

	const kindNames: Record<string, string> = {
		service: 'Service',
		library: 'Library',
		tool: 'Tool',
		infrastructure: 'Infrastructure',
		docs: 'Documentation',
		other: 'Other'
	};
	const path = (name: string) =>
		name.includes('/') ? name.slice(0, name.lastIndexOf('/') + 1) : '';
	const base = (name: string) => name.slice(name.lastIndexOf('/') + 1);

	function runsAs(r: CatalogRepo) {
		const running = r.runsAs.filter((s) => s.workloads.length);
		if (running.length) {
			return `Runs as ${running[0].name}${running.length > 1 ? ` +${running.length - 1}` : ''}`;
		}
		const n = r.runsAs.length;
		return n ? `${n} ${n === 1 ? 'service' : 'services'}` : '';
	}

	function summaryLabel(r: CatalogRepo): { text: string; class: string } {
		switch (r.summaryState) {
			case 'queued':
				return { text: 'Summary queued', class: 'text-muted-foreground' };
			case 'running':
				return { text: 'Summary being written…', class: 'text-primary' };
			case 'failed':
				return { text: 'Summary failed', class: 'text-warning' };
			case 'done':
				return r.summaryCurrent
					? { text: 'Summary up to date', class: 'text-muted-foreground' }
					: { text: 'Summary of an older commit', class: 'text-muted-foreground' };
			default:
				return { text: 'No summary yet', class: 'text-muted-foreground' };
		}
	}

	const chip = 'rounded-full border px-3 py-1.5 text-sm transition-colors';
	const off = 'border-border bg-card hover:bg-muted/60';
	const on = 'border-foreground bg-foreground text-background';
</script>

{#if view === 'services'}
	<div class="fill-window">
		<div class="flex shrink-0 flex-wrap items-center gap-x-4 gap-y-2 border-b px-(--gx) py-2.5">
			<h1 class="text-xl leading-8 font-bold">Services</h1>
			<Segmented label="Show" value={view} onchange={show} items={views} />
			<span class="flex-1"></span>
			<p class="text-[13px] leading-5 text-muted-foreground">
				As the Indexer reports them from each repository. Engineers correct what's wrong.
			</p>
		</div>
		<ServicesView initial={page.url.searchParams.get('service')} />
	</div>
{:else}
	<PageHeader
		title="Repositories"
		description="Every repository from your git servers, summarised by the Indexer, with the services in it and what Jira and the team taught it."
	>
		{#snippet actions()}
			<Segmented label="Show" value={view} onchange={show} items={views} />
		{/snippet}
	</PageHeader>

	{#if repos.isPending}
		<p class="text-muted-foreground">Loading…</p>
	{:else if all.length === 0}
		<Empty.Root class="rounded-2xl border border-dashed">
			<Empty.Header>
				<Empty.Media variant="icon"><Boxes /></Empty.Media>
				<Empty.Title>No repositories yet</Empty.Title>
				<Empty.Description>
					Add a GitHub organisation or a GitLab group under
					<a href={resolve('/(app)/settings/sources')} class="underline">Settings › Sources</a>:
					Zunft lists its repositories and the Indexer summarises each one.
				</Empty.Description>
			</Empty.Header>
		</Empty.Root>
	{:else}
		<div class="mb-5 flex flex-col gap-2.5">
			<label for="catalog-search" class="sr-only">Search the repositories</label>
			<input
				id="catalog-search"
				type="search"
				bind:value={query}
				placeholder="What are you looking for? e.g. invoices, payment retries, kubernetes deployment"
				class="h-14 max-w-3xl rounded-2xl border border-input bg-card px-5 text-base shadow-[0_4px_16px_rgba(22,19,58,0.06)] outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50"
			/>
			<div class="flex flex-wrap items-center gap-2" role="group" aria-label="Filters">
				<button
					type="button"
					class={cn(chip, !server ? on : off)}
					aria-pressed={!server}
					onclick={() => (server = null)}
				>
					All servers
				</button>
				{#each servers as s (s)}
					<button
						type="button"
						class={cn(chip, server === s ? on : off)}
						aria-pressed={server === s}
						onclick={() => (server = server === s ? null : s)}
					>
						{s}
					</button>
				{/each}
				{#if kinds.length}
					<span class="mx-1 h-6 w-px bg-border" aria-hidden="true"></span>
					{#each kinds as k (k)}
						<button
							type="button"
							class={cn(chip, kind === k ? on : off)}
							aria-pressed={kind === k}
							onclick={() => (kind = kind === k ? null : k)}
						>
							{kindNames[k] ?? k}
						</button>
					{/each}
				{/if}
				{#if needing}
					<span class="mx-1 h-6 w-px bg-border" aria-hidden="true"></span>
					<button
						type="button"
						class={cn(
							chip,
							attention
								? 'border-warning bg-warning/15 text-warning'
								: 'border-warning/40 bg-warning/5 text-warning hover:bg-warning/10'
						)}
						aria-pressed={attention}
						onclick={() => (attention = !attention)}
					>
						Needs attention · {needing}
					</button>
				{/if}
			</div>
		</div>

		{#if shown.length === 0}
			<p class="rounded-xl border border-dashed p-8 text-center text-muted-foreground">
				{hits
					? 'No repository matches. Try other words, or fewer filters.'
					: 'No repository matches these filters.'}
			</p>
		{:else}
			<div class="grid gap-3.5 sm:grid-cols-2 xl:grid-cols-3">
				{#each shown as r (r.id)}
					{@const st = summaryLabel(r)}
					{@const running = runsAs(r)}
					<a
						href={resolve('/(app)/knowledge/repos/[id]', { id: r.id })}
						class="flex flex-col gap-2.5 rounded-2xl border bg-card px-5 py-4.5 transition-colors hover:border-primary/40 hover:bg-muted/40"
					>
						<div class="min-w-0">
							<div class="min-h-4 truncate font-mono text-xs text-muted-foreground">
								{path(r.name)}
							</div>
							<div class="truncate text-[17px] font-semibold">{base(r.name)}</div>
						</div>
						{#if r.kind || r.languages.length}<div class="flex flex-wrap gap-1.5 text-xs">
								{#if r.kind}<span class="rounded-full border px-2.5 py-0.5">
										{kindNames[r.kind] ?? r.kind}
									</span>{/if}
								{#each r.languages as l (l)}<span
										class="rounded-full bg-secondary px-2.5 py-0.5 text-secondary-foreground"
									>
										{l}
									</span>{/each}
							</div>{/if}
						{#if r.purpose}
							<p class="line-clamp-3 text-sm leading-relaxed text-foreground/85">{r.purpose}</p>
						{:else}
							<p class="text-sm leading-relaxed text-muted-foreground">
								{r.summaryState === 'running'
									? 'The Indexer is reading it now.'
									: r.summaryState === 'queued'
										? 'Queued for the Indexer.'
										: r.summaryState === 'failed'
											? 'The last summary failed; the Indexer tries again later.'
											: 'Not summarised yet.'}
							</p>
						{/if}
						<div
							class="mt-auto flex flex-wrap items-center justify-between gap-x-3 gap-y-1 border-t pt-2.5 text-xs"
						>
							<span class="text-foreground/80">
								{running ? `${running} · ` : ''}<span
									class={cn(r.seriousFindings && 'font-medium text-warning')}
								>
									{r.findings}
									{r.findings === 1 ? 'finding' : 'findings'}
								</span>
							</span>
							<span class={st.class}>{st.text}</span>
						</div>
					</a>
				{/each}
			</div>
		{/if}
	{/if}
{/if}
