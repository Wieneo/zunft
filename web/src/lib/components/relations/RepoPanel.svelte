<script lang="ts">
	import { createQuery } from '@tanstack/svelte-query';
	import { resolve } from '$app/paths';
	import type { ResolvedPathname } from '$app/types';
	import X from '@lucide/svelte/icons/x';
	import { Button } from '#lib/components/ui/button/index.js';
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import DecisionBar from '#lib/components/DecisionBar.svelte';
	import type { CatalogRepo, Finding, RepoLink, RunItem } from '#lib/api/client.js';
	import { agentOf } from '#lib/agents.js';
	import { findingsQuery } from '#lib/queries.js';
	import { groupOf, kindColor, shortName, verb } from '#lib/relations.js';
	import { runTitle } from '#lib/runs.js';
	import { openNewTask } from '#lib/new-task.svelte.js';
	import { cn } from '#lib/utils.js';

	// What Zunft knows about the repository picked on the map, beside the map: what it is, what
	// runs from it, what it is linked with, what the Auditor found in it and who works in it right
	// now. A neighbour is a click away and the map stays where it is; the repository's own page
	// has the rest.
	let {
		repo,
		repos,
		links,
		running,
		onpick,
		onclose
	}: {
		repo: CatalogRepo;
		repos: CatalogRepo[];
		links: RepoLink[];
		/** The runs that are on in this repository. */
		running: RunItem[];
		onpick: (id: string) => void;
		onclose: () => void;
	} = $props();

	const byId = $derived(new Map(repos.map((r) => [r.id, r])));
	const around = $derived(
		links
			.filter((l) => l.status !== 'hidden' && (l.from === repo.id || l.to === repo.id))
			.map((l) => {
				const outgoing = l.from === repo.id;
				return { l, outgoing, other: byId.get(outgoing ? l.to : l.from) };
			})
			.filter((x) => x.other)
	);

	const findings = createQuery(() => findingsQuery());
	const rank = { high: 0, medium: 1, low: 2 } as const;
	const open = $derived(
		(findings.data ?? [])
			.filter((f) => f.repo === repo.name && (f.status === 'new' || f.status === 'acknowledged'))
			.sort((a, b) => rank[a.severity] - rank[b.severity] || b.lastSeen.localeCompare(a.lastSeen))
	);
	const shown = 6;

	const sevDot = {
		high: 'bg-destructive',
		medium: 'bg-attention/60',
		low: 'bg-muted-foreground/40'
	} as const;
	// Where a finding leads: to the ticket of the case that took it on, or to Work, where new
	// findings are taken on.
	const findingHref = (f: Finding) =>
		f.task
			? resolve('/(app)/work/tasks/[id]', { id: f.task.id })
			: (`${resolve('/(app)/work')}?tab=findings&finding=${f.id}` as ResolvedPathname);
	const standing = (f: Finding) =>
		f.task?.changeWaits ? 'waits for your ack' : f.task ? 'in a case' : 'no case yet';
	const serviceHref = (name: string) =>
		`${resolve('/(app)/knowledge/repos')}?view=services&service=${encodeURIComponent(name)}` as ResolvedPathname;

	const label = 'text-xs leading-4 font-semibold text-muted-foreground';
</script>

<aside
	aria-label="The selected repository"
	class="flex min-h-0 min-w-0 flex-col overflow-y-auto bg-background max-lg:border-t lg:border-l"
	style="--pad: 1.5rem"
>
	<div class="flex flex-1 flex-col gap-5 px-(--pad) pt-4 text-sm">
		<header class="flex flex-col gap-1">
			<div class="flex items-center gap-2">
				<span
					class="flex-1 text-[11px] leading-[14px] font-semibold tracking-[0.08em] text-muted-foreground uppercase"
				>
					Repository
				</span>
				<button
					type="button"
					aria-label="Close"
					onclick={onclose}
					class="-mr-2 grid size-8 place-items-center rounded-lg text-muted-foreground transition-colors hover:bg-muted hover:text-foreground"
				>
					<X class="size-4" />
				</button>
			</div>
			<h2 class="text-[1.375rem] leading-7 font-bold [overflow-wrap:anywhere]">
				{shortName(repo.name)}
			</h2>
			<p class="text-[13px] leading-5 text-muted-foreground">
				{groupOf(repo)}{repo.kind ? ` · ${repo.kind}` : ''}{repo.languages.length
					? ` · ${repo.languages.join(', ')}`
					: ''}
			</p>
		</header>

		{#each running as r (r.id)}
			<a
				href={resolve('/(app)/guild/runs/[id]', { id: r.id })}
				class="-my-1 flex items-center gap-2.5 text-[13px] leading-5 hover:underline"
			>
				<span class={cn('rounded-lg', agentOf(r.role).text, r.status === 'running' && 'live-dot')}>
					<AgentBadge role={r.role} size="sm" />
				</span>
				<span class="min-w-0">
					<span class="font-semibold">The {agentOf(r.role).name}</span>
					{r.status === 'queued' ? 'waits for a slot' : 'is at work here'}: {runTitle(r)}
				</span>
			</a>
		{/each}

		{#if repo.purpose}
			<p class="leading-6">{repo.purpose}</p>
		{:else}
			<p class="leading-6 text-muted-foreground">
				{repo.summaryState === 'failed'
					? 'The last summary failed; the Indexer tries again later.'
					: repo.summaryState === 'queued' || repo.summaryState === 'running'
						? 'The Indexer is summarising it.'
						: 'The Indexer has not summarised it yet.'}
			</p>
		{/if}

		{#if repo.runsAs.length}
			<section class="flex flex-col gap-1">
				<h3 class={label}>Runs as</h3>
				<p class="flex flex-wrap gap-x-4 gap-y-1 font-mono text-xs leading-5">
					{#each repo.runsAs as s (s.name)}
						<a href={serviceHref(s.name)} class="text-primary hover:underline">{s.name}</a>
					{/each}
				</p>
			</section>
		{/if}

		<section class="flex flex-col gap-1">
			<h3 class={label}>Around it</h3>
			{#each around as a (a.l.from + a.l.to + a.l.kind)}
				<p class="flex items-center gap-2 text-[13px] leading-6">
					<span
						class="w-4 shrink-0 border-t-2"
						class:border-dotted={a.l.status === 'unconfirmed'}
						style:border-color={kindColor(a.l.kind)}
						aria-hidden="true"
					></span>
					<span class="shrink-0 text-muted-foreground">{verb(a.l.kind, a.outgoing)}</span>
					<button
						type="button"
						onclick={() => a.other && onpick(a.other.id)}
						class="min-w-0 truncate font-medium text-primary hover:underline"
					>
						{shortName(a.other?.name ?? '')}
					</button>
				</p>
			{:else}
				<p class="text-[13px] leading-5 text-muted-foreground">No links to other repositories.</p>
			{/each}
		</section>

		<section class="flex flex-col gap-1">
			<h3 class={cn(label, 'flex gap-2')}>
				Open findings <span class="text-foreground">{open.length}</span>
			</h3>
			{#each open.slice(0, shown) as f (f.id)}
				<a
					href={findingHref(f)}
					class="-mx-2 flex items-start gap-2.5 rounded-lg px-2 py-1.5 transition-colors hover:bg-muted"
				>
					<span
						class={cn('mt-1.5 size-2 shrink-0 rounded-full', sevDot[f.severity])}
						aria-hidden="true"
					></span>
					<span class="flex min-w-0 flex-col">
						<span class="text-[13px] leading-5 font-medium">{f.title}</span>
						<span
							class={cn(
								'text-xs leading-4 capitalize-first',
								f.task?.changeWaits ? 'font-semibold text-warning' : 'text-muted-foreground'
							)}
						>
							{f.severity} · {standing(f)}
						</span>
					</span>
				</a>
			{:else}
				<p class="text-[13px] leading-5 text-muted-foreground">
					{findings.isPending ? 'Loading…' : 'The Auditor found nothing open here.'}
				</p>
			{/each}
			{#if open.length > shown}
				<a
					href={resolve('/(app)/knowledge/findings')}
					class="text-[13px] leading-5 font-medium text-primary hover:underline"
				>
					{open.length - shown} more in Findings
				</a>
			{/if}
		</section>

		<DecisionBar>
			<Button
				variant="outline"
				onclick={() => openNewTask({ role: 'engineer', repoName: repo.name })}
			>
				New case here
			</Button>
			<Button href={resolve('/(app)/knowledge/repos/[id]', { id: repo.id })}>
				Open the repository
			</Button>
		</DecisionBar>
	</div>
</aside>
