<script lang="ts">
	import { resolve } from '$app/paths';
	import ArrowRight from '@lucide/svelte/icons/arrow-right';
	import { buttonVariants } from '#lib/components/ui/button/index.js';
	import type { CatalogRepo, RepoLink } from '#lib/api/client.js';
	import { groupOf, kindColor, shortName, type LinkKind } from '#lib/relations.js';
	import { cn } from '#lib/utils.js';

	// One repository and what's around it (D87): what deploys it above, what calls or uses it on
	// the left, what it calls, uses or deploys on the right. Every neighbour is a button that moves
	// there; below, every group's repositories to start somewhere else.
	let {
		id,
		repos,
		links,
		onpick
	}: {
		id: string;
		repos: CatalogRepo[];
		links: RepoLink[];
		onpick: (id: string) => void;
	} = $props();

	type Side = { repo: CatalogRepo; kinds: LinkKind[]; unconfirmed: boolean };

	const byId = $derived(new Map(repos.map((r) => [r.id, r])));
	const self = $derived(byId.get(id));

	// Each neighbour once per side, with every kind of link it has there.
	function side(filter: (l: RepoLink) => boolean, other: (l: RepoLink) => string): Side[] {
		const out = new Map<string, Side>();
		for (const l of links.filter(filter)) {
			const r = byId.get(other(l));
			if (!r) continue;
			const s = out.get(r.id) ?? { repo: r, kinds: [], unconfirmed: true };
			if (!s.kinds.includes(l.kind)) s.kinds.push(l.kind);
			s.unconfirmed = s.unconfirmed && l.status === 'unconfirmed';
			out.set(r.id, s);
		}
		return [...out.values()].sort((a, b) => a.repo.name.localeCompare(b.repo.name));
	}
	const above = $derived(
		side(
			(l) => l.to === id && l.kind === 'deploys',
			(l) => l.from
		)
	);
	const left = $derived(
		side(
			(l) => l.to === id && l.kind !== 'deploys',
			(l) => l.from
		)
	);
	const right = $derived(
		side(
			(l) => l.from === id,
			(l) => l.to
		)
	);
	const rows = $derived(Math.max(left.length, right.length, 1));
	const top = $derived(above.length ? 3 : 1); // the row of the columns' headers
	const templateRows = $derived(
		(above.length ? 'auto auto ' : '') + `auto repeat(${rows}, minmax(6rem, auto))`
	);

	// How many links each repository has, for the list to start somewhere else.
	const counts = $derived.by(() => {
		const c = new Map<string, number>();
		for (const l of links) {
			c.set(l.from, (c.get(l.from) ?? 0) + 1);
			c.set(l.to, (c.get(l.to) ?? 0) + 1);
		}
		return c;
	});
	const groups = $derived.by(() => {
		const g = new Map<string, CatalogRepo[]>();
		for (const r of repos) g.set(groupOf(r), [...(g.get(groupOf(r)) ?? []), r]);
		return [...g.entries()]
			.sort((a, b) => a[0].localeCompare(b[0]))
			.map(([name, rs]) => ({
				name,
				repos: rs.sort(
					(a, b) =>
						(counts.get(b.id) ?? 0) - (counts.get(a.id) ?? 0) || a.name.localeCompare(b.name)
				)
			}));
	});
	const shown = 15;
</script>

{#snippet card(s: Side)}
	<button
		type="button"
		class={cn(
			'flex w-full min-w-0 items-center gap-3 rounded-2xl border-[1.5px] bg-background px-4 py-3 text-left transition-shadow hover:shadow-md',
			s.unconfirmed && 'border-dashed'
		)}
		style:border-color={kindColor(s.kinds[0])}
		onclick={() => onpick(s.repo.id)}
	>
		<span class="flex min-w-0 flex-1 flex-col leading-tight">
			<span class="truncate text-base font-semibold">{shortName(s.repo.name)}</span>
			<span class="truncate text-xs text-muted-foreground">{groupOf(s.repo)}</span>
			{#if s.repo.purpose}
				<span class="mt-1 line-clamp-2 text-[13px] text-foreground/80">{s.repo.purpose}</span>
			{/if}
		</span>
		<ArrowRight class="size-4 shrink-0 text-primary" aria-hidden="true" />
	</button>
{/snippet}

{#snippet arrow(s: Side)}
	<div class="flex flex-col items-center px-2" aria-hidden="true">
		<span class="text-xs text-muted-foreground">
			{s.kinds.join(', ')}{s.unconfirmed ? ', unconfirmed' : ''}
		</span>
		<svg width="100%" height="10" viewBox="0 0 100 10" preserveAspectRatio="none">
			<line
				x1="0"
				y1="5"
				x2="92"
				y2="5"
				stroke={kindColor(s.kinds[0])}
				stroke-width="2.2"
				stroke-dasharray={s.unconfirmed ? '6 5' : undefined}
				vector-effect="non-scaling-stroke"
			/>
			<path d="M90 1 L100 5 L90 9 Z" fill={kindColor(s.kinds[0])} />
		</svg>
	</div>
{/snippet}

{#if self}
	<div class="flex flex-col gap-10">
		<!-- Wide screens: the repository in the middle, its neighbours around it. -->
		<div
			class="hidden grid-cols-[minmax(0,1fr)_8rem_minmax(0,24rem)_8rem_minmax(0,1fr)] items-center gap-y-4 md:grid"
			style:grid-template-rows={templateRows}
		>
			{#if above.length}
				<div class="col-span-3 col-start-2 row-start-1 flex flex-wrap justify-center gap-3">
					<span class="w-full text-center text-xs font-semibold text-muted-foreground">
						Deploys it
					</span>
					{#each above as s (s.repo.id)}
						<div class="w-72">{@render card(s)}</div>
					{/each}
				</div>
				<div
					class="col-start-3 row-start-2 flex h-14 items-center justify-center gap-2"
					aria-hidden="true"
				>
					<svg width="10" height="56" viewBox="0 0 10 56">
						<line x1="5" y1="0" x2="5" y2="46" stroke={kindColor('deploys')} stroke-width="2.2" />
						<path d="M1 44 L5 56 L9 44 Z" fill={kindColor('deploys')} />
					</svg>
					<span class="text-xs text-muted-foreground">deploys</span>
				</div>
			{/if}
			<span class="col-start-1 text-xs font-semibold text-muted-foreground" style:grid-row={top}>
				Calls it or uses it
			</span>
			<span class="col-start-5 text-xs font-semibold text-muted-foreground" style:grid-row={top}>
				It calls, uses or deploys
			</span>
			{#each left as s, i (s.repo.id)}
				<div class="col-start-1" style:grid-row={top + 1 + i}>{@render card(s)}</div>
				<div class="col-start-2" style:grid-row={top + 1 + i}>{@render arrow(s)}</div>
			{/each}
			<section
				aria-label={self.name}
				class="col-start-3 flex flex-col justify-center gap-2 self-stretch rounded-3xl bg-primary px-6 py-5 text-primary-foreground shadow-lg shadow-primary/30"
				style:grid-row="{top + 1} / span {rows}"
			>
				<h2 class="font-display text-[1.75rem] leading-tight font-semibold">
					{shortName(self.name)}
				</h2>
				<p class="text-sm opacity-85">
					{groupOf(self)}{self.languages.length ? ` · ${self.languages.join(', ')}` : ''}
				</p>
				{#if self.purpose}<p class="text-[15px] leading-snug">{self.purpose}</p>{/if}
				<p class="text-sm opacity-85">
					{counts.get(self.id) ?? 0} links{self.findings ? ` · ${self.findings} open findings` : ''}
				</p>
				<a
					href={resolve('/(app)/knowledge/repos/[id]', { id: self.id })}
					class={cn(buttonVariants({ variant: 'secondary', size: 'sm' }), 'mt-1 self-start')}
				>
					Open the repository
				</a>
			</section>
			{#each right as s, i (s.repo.id)}
				<div class="col-start-4" style:grid-row={top + 1 + i}>{@render arrow(s)}</div>
				<div class="col-start-5" style:grid-row={top + 1 + i}>{@render card(s)}</div>
			{/each}
		</div>

		<!-- Narrow screens: the same as lists. -->
		<div class="flex flex-col gap-5 md:hidden">
			<section class="flex flex-col gap-2 rounded-3xl bg-primary px-5 py-4 text-primary-foreground">
				<h2 class="font-display text-2xl font-semibold">{shortName(self.name)}</h2>
				<p class="text-sm opacity-85">{groupOf(self)}</p>
				{#if self.purpose}<p class="text-sm">{self.purpose}</p>{/if}
				<a
					href={resolve('/(app)/knowledge/repos/[id]', { id: self.id })}
					class={cn(buttonVariants({ variant: 'secondary', size: 'sm' }), 'self-start')}
				>
					Open the repository
				</a>
			</section>
			{#each [{ label: 'Deploys it', list: above }, { label: 'Calls it or uses it', list: left }, { label: 'It calls, uses or deploys', list: right }] as part (part.label)}
				{#if part.list.length}
					<div class="flex flex-col gap-2">
						<span class="text-xs font-semibold text-muted-foreground">{part.label}</span>
						{#each part.list as s (s.repo.id)}{@render card(s)}{/each}
					</div>
				{/if}
			{/each}
		</div>

		{#if !above.length && !left.length && !right.length}
			<p class="text-center text-sm text-muted-foreground">
				No links to other repositories found yet. They come from what the Indexer reads in each
				repository, and from engineers on a repository's page.
			</p>
		{/if}

		<section aria-labelledby="start" class="flex flex-col gap-3">
			<h2 id="start" class="text-base font-semibold">Start somewhere else</h2>
			<div class="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
				{#each groups as g (g.name)}
					<div class="flex flex-col gap-2 rounded-2xl border p-4">
						<span class="text-sm font-semibold">{g.name}</span>
						<div class="flex flex-wrap gap-1.5 text-[13px]">
							{#each g.repos.slice(0, shown) as r (r.id)}
								<button
									type="button"
									class={cn(
										'rounded-full px-2.5 py-1',
										r.id === id
											? 'bg-primary text-primary-foreground'
											: 'bg-secondary hover:bg-muted'
									)}
									onclick={() => onpick(r.id)}
								>
									{shortName(r.name)} · {counts.get(r.id) ?? 0}
								</button>
							{/each}
							{#if g.repos.length > shown}
								<span class="px-1 py-1 text-muted-foreground">
									and {g.repos.length - shown} more, by name above
								</span>
							{/if}
						</div>
					</div>
				{/each}
			</div>
			<p class="text-xs text-muted-foreground">The number is each repository's links.</p>
		</section>
	</div>
{:else}
	<p class="text-muted-foreground">This repository isn't in the catalog.</p>
{/if}
