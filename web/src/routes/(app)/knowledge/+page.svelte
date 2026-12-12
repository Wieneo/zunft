<script lang="ts">
	import { createQuery } from '@tanstack/svelte-query';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import type { ResolvedPathname } from '$app/types';
	import * as Empty from '#lib/components/ui/empty/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import Waypoints from '@lucide/svelte/icons/waypoints';
	import Segmented from '#lib/components/Segmented.svelte';
	import RelationMap from '#lib/components/relations/RelationMap.svelte';
	import RelationMatrix from '#lib/components/relations/RelationMatrix.svelte';
	import RepoPanel from '#lib/components/relations/RepoPanel.svelte';
	import RepoPicker from '#lib/components/relations/RepoPicker.svelte';
	import { catalogReposQuery, relationsQuery, runActive, runsQuery } from '#lib/queries.js';
	import { groupOf, linkKinds, type LinkKind } from '#lib/relations.js';
	import { cn } from '#lib/utils.js';

	// Knowledge's front page (D87): the map of how the repositories of every git server hang
	// together, filling the window. A repository shows how many findings are open in it and which
	// agents work in it right now; picking one opens what Zunft knows about it beside the map, and
	// the map stays. Which one is picked lives in the address, so the browser's Back works too.
	const repos = createQuery(() => catalogReposQuery());
	const graph = createQuery(() => relationsQuery());
	const runs = createQuery(() => runsQuery());
	const all = $derived(repos.data ?? []);
	const allLinks = $derived(graph.data?.links ?? []);

	const openId = $derived(page.url.searchParams.get('repo'));
	const picked = $derived(all.find((r) => r.id === openId) ?? null);
	// The map or the matrix (D87); in the address, like the picked repository.
	type View = 'map' | 'matrix';
	const view = $derived<View>(page.url.searchParams.get('view') === 'matrix' ? 'matrix' : 'map');
	function to(changes: Record<string, string | null>, replace = false) {
		const q = new URLSearchParams(page.url.search);
		for (const [k, v] of Object.entries(changes)) {
			if (v === null) q.delete(k);
			else q.set(k, v);
		}
		const qs = q.toString();
		void goto(`${resolve('/(app)/knowledge')}${qs ? `?${qs}` : ''}` as ResolvedPathname, {
			replace,
			reset: false
		});
	}
	const open = (id: string) => to({ repo: id });
	const close = () => to({ repo: null });

	// The agents at work, by the repository they work in.
	const active = $derived((runs.data ?? []).filter((r) => runActive(r.status)));
	const agents = $derived.by(() => {
		const m = new Map<string, string[]>();
		for (const r of active) m.set(r.repoId, [...(m.get(r.repoId) ?? []), r.role]);
		return m;
	});

	// The map's filters: each kind of link, unconfirmed ones, repositories without links.
	let kinds = $state<Record<LinkKind, boolean>>({ calls: true, library: true, deploys: true });
	let unconfirmed = $state(true);
	let lonely = $state(false);
	let grouped = $state(true);
	const links = $derived(
		allLinks.filter((l) => kinds[l.kind] && (unconfirmed || l.status !== 'unconfirmed'))
	);
	const linked = $derived(new Set(allLinks.flatMap((l) => [l.from, l.to])));
	// Which repositories the map holds doesn't change with the link filters, so the layout stays.
	// The picked one is on it even without links.
	const shown = $derived(all.filter((r) => lonely || linked.has(r.id) || r.id === openId));
	const withoutLinks = $derived(all.filter((r) => !linked.has(r.id)).length);
	const count = (k: LinkKind) => allLinks.filter((l) => l.kind === k).length;
	const unconfirmedCount = $derived(allLinks.filter((l) => l.status === 'unconfirmed').length);
	const origins = $derived.by(() => {
		const servers = new Set(all.map((r) => groupOf(r).split(' · ')[0]));
		const hand = servers.delete('Added by hand');
		const named = [...servers].sort().join(' and ');
		if (!named) return hand ? 'added by hand' : 'no git server yet';
		return `from ${named}${hand ? ', and added by hand' : ''}`;
	});

	const chip = (on: boolean) =>
		cn(
			'flex h-8 items-center gap-2 rounded-lg border px-2.5 text-[13px] transition-colors',
			on ? 'bg-background font-medium' : 'border-transparent text-muted-foreground hover:bg-muted'
		);
</script>

<svelte:head><title>Map · Zunft</title></svelte:head>

<div class="fill-window">
	<h1 class="sr-only">Map</h1>
	<div class="flex shrink-0 flex-wrap items-center gap-x-3 gap-y-2 border-b px-(--gx) py-2.5">
		<Segmented
			label="View"
			value={view}
			onchange={(v) => to({ view: v === 'matrix' ? 'matrix' : null }, true)}
			items={[
				{ id: 'map', label: 'Map' },
				{ id: 'matrix', label: 'Matrix' }
			]}
		/>
		<RepoPicker
			repos={all}
			label="Go to a repository"
			placeholder="Go to a repository"
			onpick={open}
			class="w-60"
		/>
		<div role="group" aria-label="Links to show" class="flex flex-wrap gap-1">
			{#each linkKinds as k (k.kind)}
				<button
					type="button"
					aria-pressed={kinds[k.kind]}
					class={chip(kinds[k.kind])}
					onclick={() => (kinds[k.kind] = !kinds[k.kind])}
				>
					<span class="h-0.5 w-4 rounded" style:background={k.color} aria-hidden="true"></span>
					{k.label}
					<span class="text-xs text-muted-foreground tabular-nums">{count(k.kind)}</span>
				</button>
			{/each}
			<button
				type="button"
				aria-pressed={unconfirmed}
				class={chip(unconfirmed)}
				onclick={() => (unconfirmed = !unconfirmed)}
			>
				<span class="w-4 border-t-2 border-dotted border-muted-foreground" aria-hidden="true"
				></span>
				Unconfirmed
				<span class="text-xs text-muted-foreground tabular-nums">{unconfirmedCount}</span>
			</button>
			{#if view === 'map'}
				<button
					type="button"
					aria-pressed={lonely}
					class={chip(lonely)}
					onclick={() => (lonely = !lonely)}
				>
					Without links
					<span class="text-xs text-muted-foreground tabular-nums">{withoutLinks}</span>
				</button>
			{/if}
			<button
				type="button"
				aria-pressed={grouped}
				class={chip(grouped)}
				onclick={() => (grouped = !grouped)}
			>
				By group
			</button>
		</div>
		<span class="flex-1"></span>
		<p class="text-xs text-muted-foreground max-xl:hidden" title="Repositories {origins}">
			{all.length} repositories · {allLinks.length} links · {active.length}
			{active.length === 1 ? 'agent' : 'agents'} at work
		</p>
	</div>

	{#if repos.isPending || graph.isPending}
		<p class="px-(--gx) py-5 text-sm text-muted-foreground" aria-busy="true">Loading the map…</p>
	{:else}
		<div
			class={cn(
				'grid min-h-0 flex-1 lg:grid-rows-[minmax(0,1fr)]',
				picked && 'lg:grid-cols-[minmax(0,1fr)_25rem]'
			)}
		>
			<div
				class="relative min-h-[26rem] min-w-0 bg-muted/60 [background-image:radial-gradient(var(--input)_1px,transparent_1px)] [background-size:24px_24px]"
			>
				{#if view === 'matrix'}
					<RelationMatrix repos={all} {links} {grouped} onpick={open} />
				{:else if shown.length}
					<RelationMap
						repos={shown}
						{links}
						{allLinks}
						{grouped}
						selected={openId}
						{agents}
						onpick={open}
					/>
				{:else}
					<Empty.Root class="h-full">
						<Empty.Header>
							<Empty.Media variant="icon"><Waypoints /></Empty.Media>
							<Empty.Title>No links yet</Empty.Title>
							<Empty.Description>
								Links come from what the Indexer reads in each repository (what it deploys, calls
								and uses, with the file and line), and from engineers on a repository's page.
							</Empty.Description>
						</Empty.Header>
						{#if all.length}
							<Button variant="outline" onclick={() => (lonely = true)}>
								Show all {all.length} repositories
							</Button>
						{/if}
					</Empty.Root>
				{/if}
			</div>
			{#if picked}
				{#key picked.id}
					<RepoPanel
						repo={picked}
						repos={all}
						links={allLinks}
						running={active.filter((r) => r.repoId === picked.id)}
						onpick={open}
						onclose={close}
					/>
				{/key}
			{/if}
		</div>
	{/if}
</div>
