<script lang="ts">
	import { untrack } from 'svelte';
	import { createQuery } from '@tanstack/svelte-query';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import type { ResolvedPathname } from '$app/types';
	import * as Empty from '#lib/components/ui/empty/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import Waypoints from '@lucide/svelte/icons/waypoints';
	import ArrowLeft from '@lucide/svelte/icons/arrow-left';
	import RelationMap from '#lib/components/relations/RelationMap.svelte';
	import RelationMatrix from '#lib/components/relations/RelationMatrix.svelte';
	import RepoExplorer from '#lib/components/relations/RepoExplorer.svelte';
	import RepoPicker from '#lib/components/relations/RepoPicker.svelte';
	import { catalogReposQuery, relationsQuery } from '#lib/queries.js';
	import { groupOf, linkKinds, shortName, type LinkKind } from '#lib/relations.js';
	import { cn } from '#lib/utils.js';

	// Knowledge's front page (D87): the map of how the repositories of every git server hang
	// together, filling the screen. Clicking a repository opens it with its neighbours around it;
	// from there, each neighbour is a click away. Which one is open lives in the address, so the
	// browser's Back works too.
	const repos = createQuery(() => catalogReposQuery());
	const graph = createQuery(() => relationsQuery());
	const all = $derived(repos.data ?? []);
	const allLinks = $derived(graph.data?.links ?? []);

	const openId = $derived(page.url.searchParams.get('repo'));
	// The map or the matrix (D87); in the address, like the open repository.
	const view = $derived(page.url.searchParams.get('view') === 'matrix' ? 'matrix' : 'map');
	const mapPath = resolve('/(app)/knowledge');
	function open(id: string) {
		void goto(`${mapPath}?repo=${id}` as ResolvedPathname);
	}
	function toMap() {
		void goto(mapPath);
	}
	function show(v: 'map' | 'matrix') {
		if (v === 'matrix')
			void goto(`${mapPath}?view=matrix` as ResolvedPathname, { replaceState: true });
		else void goto(mapPath, { replaceState: true });
	}

	// The canvas takes the window's height below the toolbar, however the toolbar wraps.
	let canvas: HTMLDivElement | undefined = $state();
	let canvasHeight = $state(600);
	$effect(() => {
		const el = canvas;
		if (!el) return;
		const fit = () => {
			const top = el.getBoundingClientRect().top + window.scrollY;
			canvasHeight = Math.max(420, Math.floor(window.innerHeight - top));
		};
		fit();
		const ro = new ResizeObserver(fit);
		ro.observe(document.body);
		window.addEventListener('resize', fit);
		return () => {
			ro.disconnect();
			window.removeEventListener('resize', fit);
		};
	});

	// Where you've been since leaving the map: going back to one cuts the trail there.
	let trail = $state<string[]>([]);
	$effect(() => {
		const id = openId;
		untrack(() => {
			if (!id) {
				trail = [];
				return;
			}
			const i = trail.indexOf(id);
			trail = i >= 0 ? trail.slice(0, i + 1) : [...trail, id];
		});
	});
	const byId = $derived(new Map(all.map((r) => [r.id, r])));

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
	const shown = $derived(all.filter((r) => lonely || linked.has(r.id)));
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
			'flex h-9 items-center gap-2 rounded-full border px-3.5 text-sm transition-colors',
			on ? 'bg-background font-medium' : 'text-muted-foreground'
		);
</script>

<h1 class="sr-only">Map</h1>

{#if repos.isPending || graph.isPending}
	<p class="text-muted-foreground">Loading…</p>
{:else if openId}
	<div class="mb-8 flex flex-wrap items-center gap-x-3 gap-y-2">
		<Button variant="outline" size="sm" onclick={toMap}><ArrowLeft /> Map</Button>
		{#if trail.length > 1}
			<Button variant="ghost" size="sm" onclick={() => history.back()}>Back</Button>
		{/if}
		<nav aria-label="Where you've been" class="flex min-w-0 flex-wrap items-center gap-1 text-sm">
			{#each trail as t, i (t)}
				{#if i > 0}<span class="text-muted-foreground" aria-hidden="true">›</span>{/if}
				{#if t === openId}
					<span class="font-semibold" aria-current="page">
						{shortName(byId.get(t)?.name ?? '')}
					</span>
				{:else}
					<button type="button" class="text-primary hover:underline" onclick={() => open(t)}>
						{shortName(byId.get(t)?.name ?? '')}
					</button>
				{/if}
			{/each}
		</nav>
		<div class="flex-1"></div>
		<RepoPicker
			repos={all}
			label="Go to a repository"
			placeholder="Go to a repository"
			onpick={open}
			class="w-64"
		/>
	</div>
	<RepoExplorer id={openId} repos={all} links={allLinks} onpick={open} />
{:else}
	<div class="mb-3 flex flex-wrap items-center gap-2">
		<div role="group" aria-label="View" class="flex rounded-full border p-0.5">
			{#each [{ v: 'map', label: 'Map' }, { v: 'matrix', label: 'Matrix' }] as const as o (o.v)}
				<button
					type="button"
					aria-pressed={view === o.v}
					class={cn(
						'h-8 rounded-full px-3.5 text-sm transition-colors',
						view === o.v
							? 'bg-primary font-medium text-primary-foreground'
							: 'text-muted-foreground hover:text-foreground'
					)}
					onclick={() => show(o.v)}
				>
					{o.label}
				</button>
			{/each}
		</div>
		<RepoPicker
			repos={all}
			label="Go to a repository"
			placeholder="Go to a repository"
			onpick={open}
			class="w-60"
		/>
		<div role="group" aria-label="Links to show" class="flex flex-wrap gap-1.5">
			{#each linkKinds as k (k.kind)}
				<button
					type="button"
					aria-pressed={kinds[k.kind]}
					class={chip(kinds[k.kind])}
					style:border-color={kinds[k.kind] ? k.color : undefined}
					onclick={() => (kinds[k.kind] = !kinds[k.kind])}
				>
					<span class="h-0.5 w-4 rounded" style:background={k.color} aria-hidden="true"></span>
					{k.label}
					<span class="text-muted-foreground tabular-nums">{count(k.kind)}</span>
				</button>
			{/each}
			<button
				type="button"
				aria-pressed={unconfirmed}
				class={cn(chip(unconfirmed), 'border-dotted')}
				onclick={() => (unconfirmed = !unconfirmed)}
			>
				Unconfirmed <span class="text-muted-foreground tabular-nums">{unconfirmedCount}</span>
			</button>
			{#if view === 'map'}
				<button
					type="button"
					aria-pressed={lonely}
					class={chip(lonely)}
					onclick={() => (lonely = !lonely)}
				>
					Without links <span class="text-muted-foreground tabular-nums">{withoutLinks}</span>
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
	</div>
	<!-- The map fills the window below the toolbar, edge to edge. -->
	<div
		bind:this={canvas}
		class="relative -mb-16 ml-[calc(50%-50vw)] w-screen border-t bg-[#fbfaff]"
		style:height="{canvasHeight}px"
	>
		<span
			class="pointer-events-none absolute right-4 bottom-3 z-10 hidden text-xs text-muted-foreground md:block"
			title="Repositories {origins}"
		>
			{all.length} repositories · {allLinks.length} links, {origins}
		</span>
		{#if view === 'matrix'}
			<RelationMatrix repos={all} {links} {grouped} onpick={open} />
		{:else if shown.length}
			<RelationMap repos={shown} {links} {allLinks} {grouped} onpick={open} />
		{:else}
			<Empty.Root class="h-full">
				<Empty.Header>
					<Empty.Media variant="icon"><Waypoints /></Empty.Media>
					<Empty.Title>No links yet</Empty.Title>
					<Empty.Description>
						Links come from what the Indexer reads in each repository (what it deploys, calls and
						uses, with the file and line), and from engineers on a repository's page.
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
{/if}
