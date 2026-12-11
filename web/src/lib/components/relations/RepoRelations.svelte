<script lang="ts">
	import { createQuery, useQueryClient } from '@tanstack/svelte-query';
	import { resolve } from '$app/paths';
	import { toast } from 'svelte-sonner';
	import * as Card from '#lib/components/ui/card/index.js';
	import * as Select from '#lib/components/ui/select/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import Plus from '@lucide/svelte/icons/plus';
	import RepoPicker from '#lib/components/relations/RepoPicker.svelte';
	import { api, unwrap, type CatalogRepo, type RepoLink } from '#lib/api/client.js';
	import { catalogReposQuery, repoCompactionQuery, repoRelationsQuery } from '#lib/queries.js';
	import { timeAgo } from '#lib/format.js';
	import {
		groupOf,
		how,
		kindColor,
		marked,
		shortName,
		verb,
		type LinkKind
	} from '#lib/relations.js';
	import { cn } from '#lib/utils.js';

	// "Around this repository" (D87): what calls it or uses it, what it calls, uses or deploys, and
	// what deploys it; how each link was found, with what an engineer can confirm, hide or add.
	let { id, name }: { id: string; name: string } = $props();

	const qc = useQueryClient();
	const view = createQuery(() => repoRelationsQuery(id));
	const catalog = createQuery(() => catalogReposQuery());
	const byId = $derived(new Map((catalog.data ?? []).map((r) => [r.id, r])));
	const self = $derived(byId.get(id));
	const links = $derived(view.data?.links ?? []);
	const visible = $derived(links.filter((l) => l.status !== 'hidden'));
	const left = $derived(visible.filter((l) => l.to === id && l.kind !== 'deploys'));
	const right = $derived(visible.filter((l) => l.from === id));
	const below = $derived(visible.filter((l) => l.to === id && l.kind === 'deploys'));
	const cap = 10;
	const rows = $derived(Math.max(Math.min(left.length, cap), Math.min(right.length, cap), 1));
	// References the Indexer read but couldn't match to one of ours (D93), and those it read as
	// clearly not ours.
	const unknown = $derived(view.data?.unknown ?? []);
	const outside = $derived(view.data?.outside ?? []);

	// The Compactor (D90): checks the open findings these repositories might handle.
	const compaction = createQuery(() => repoCompactionQuery(id));
	const check = $derived(compaction.data?.latest ?? null);
	const checking = $derived(check?.status === 'queued' || check?.status === 'running');
	async function checkNow() {
		try {
			const c = await unwrap(
				api.POST('/api/repos/{id}/check-findings', { params: { path: { id } } })
			);
			void qc.invalidateQueries({ queryKey: ['repo-compaction', id] });
			void qc.invalidateQueries({ queryKey: ['runs'] });
			toast.success(
				c.status === 'done'
					? c.error || 'Nothing to check.'
					: c.status === 'queued'
						? 'Check queued. It starts when a slot is free.'
						: 'The Compactor has started.'
			);
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		}
	}
	const external = $derived(view.data?.external ?? []);

	const other = (l: RepoLink) => byId.get(l.from === id ? l.to : l.from);
	const key = (l: RepoLink) => `${l.from}>${l.to}:${l.kind}`;
	const sha = (s: string) => s.slice(0, 8);
	function refresh() {
		void qc.invalidateQueries({ queryKey: ['repo-relations'] });
		void qc.invalidateQueries({ queryKey: ['relations'] });
		void qc.invalidateQueries({ queryKey: ['services'] });
		void qc.invalidateQueries({ queryKey: ['approvals-summary'] });
	}

	async function act(p: Promise<unknown>, done: string) {
		try {
			await p;
			toast.success(done);
			refresh();
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		}
	}

	const decide = (factId: string, confirm: boolean) =>
		act(
			unwrap(
				api.POST('/api/service-facts/{id}/decide', {
					params: { path: { id: factId } },
					body: { confirm }
				})
			),
			confirm ? 'Confirmed.' : 'Rejected; the Indexer won’t propose it again.'
		);
	const hide = (l: RepoLink) =>
		act(
			unwrap(api.POST('/api/repo-links/hide', { body: { from: l.from, to: l.to, kind: l.kind } })),
			'Hidden. The map leaves it out; it stays listed here.'
		);
	const undo = (linkId: string, done: string) =>
		act(unwrap(api.DELETE('/api/repo-links/{id}', { params: { path: { id: linkId } } })), done);
	const notOurs = (uses: string) =>
		act(
			unwrap(api.POST('/api/repo-links/not-ours', { body: { from: id, uses } })),
			'Marked as not one of our repositories.'
		);

	// Adding a link: this repository, a relation, another repository, and the reference it
	// answers, if it came from the references the Indexer couldn't match.
	const relations: { value: string; label: string; kind: LinkKind; out: boolean }[] = [
		{ value: 'calls', label: 'calls', kind: 'calls', out: true },
		{ value: 'library', label: 'uses the library', kind: 'library', out: true },
		{ value: 'deploys', label: 'deploys', kind: 'deploys', out: true },
		{ value: 'called', label: 'is called by', kind: 'calls', out: false },
		{ value: 'used', label: 'is used as a library by', kind: 'library', out: false },
		{ value: 'deployed', label: 'is deployed by', kind: 'deploys', out: false }
	];
	let adding = $state(false);
	let relation = $state('calls');
	let target = $state<string | null>(null);
	let uses = $state('');
	const others = $derived((catalog.data ?? []).filter((r) => r.id !== id));

	function startAdd(entry = '', kind: LinkKind = 'calls') {
		uses = entry;
		target = null;
		relation = kind;
		adding = true;
	}

	async function add(e: SubmitEvent) {
		e.preventDefault();
		const r = relations.find((x) => x.value === relation);
		if (!r || !target) return;
		const body = r.out
			? { from: id, to: target, kind: r.kind, uses: uses || undefined }
			: { from: target, to: id, kind: r.kind };
		await act(unwrap(api.POST('/api/repo-links', { body })), 'Link added.');
		adding = false;
		uses = '';
	}
</script>

{#snippet line(text: string, quote?: string)}
	{@const [before, quoted, after] = marked(text, quote)}
	{before}{#if quoted}<mark class="rounded-sm bg-attention-soft px-0.5 text-foreground">
			{quoted}
		</mark>{/if}{after}
{/snippet}

{#snippet arrow(l: RepoLink)}
	<div class="flex flex-col items-center px-1.5" aria-hidden="true">
		<span class="text-xs text-muted-foreground">{l.kind}</span>
		<svg width="100%" height="10" viewBox="0 0 100 10" preserveAspectRatio="none">
			<line
				x1="0"
				y1="5"
				x2="92"
				y2="5"
				stroke={kindColor(l.kind)}
				stroke-width="1.8"
				stroke-dasharray={l.status === 'unconfirmed' ? '5 4' : undefined}
				vector-effect="non-scaling-stroke"
			/>
			<path d="M90 1 L100 5 L90 9 Z" fill={kindColor(l.kind)} />
		</svg>
	</div>
{/snippet}

{#snippet box(r: CatalogRepo | undefined, l: RepoLink)}
	{#if r}
		<a
			href={resolve('/(app)/knowledge/repos/[id]', { id: r.id })}
			class={cn(
				'flex min-w-0 flex-col rounded-lg border bg-background px-3 py-2 leading-tight hover:border-primary',
				l.status === 'unconfirmed' && 'border-dashed border-primary/50'
			)}
		>
			<span class="truncate text-sm font-medium">{shortName(r.name)}</span>
			<span class="truncate text-xs text-muted-foreground">{groupOf(r)}</span>
		</a>
	{/if}
{/snippet}

<Card.Root>
	<Card.Header class="flex flex-row flex-wrap items-start justify-between gap-3">
		<div class="flex min-w-0 flex-col gap-1.5">
			<Card.Title>Around this repository</Card.Title>
			<Card.Description>
				What calls it or uses it, what it calls, uses or deploys, and what deploys it, across every
				git server.
			</Card.Description>
		</div>
		<div class="flex flex-wrap gap-2">
			<Button
				variant="outline"
				size="sm"
				disabled={checking || visible.length === 0}
				onclick={checkNow}
			>
				Check findings
			</Button>
			<Button variant="outline" size="sm" onclick={() => startAdd()}><Plus /> Add a link</Button>
		</div>
	</Card.Header>
	<Card.Content class="flex flex-col gap-5">
		{#if check}
			<p class="-mt-2 text-xs text-muted-foreground">
				{#if check.status === 'queued'}
					The Compactor's check of the findings against these repositories is queued.
				{:else if check.status === 'running'}
					The Compactor is checking {check.findings.length} findings against these repositories.
				{:else if check.status === 'failed'}
					The Compactor's last check failed {timeAgo(check.finishedAt ?? check.createdAt)}: {check.error}
				{:else if check.findings.length}
					The Compactor checked {check.findings.length} findings against these repositories {timeAgo(
						check.finishedAt ?? check.createdAt
					)}.
				{:else}
					{check.error || 'Nothing to check.'}
				{/if}
				{#if check.runId}
					<a
						href={resolve('/(app)/guild/runs/[id]', { id: check.runId })}
						class="text-primary hover:underline"
					>
						See the run
					</a>
				{/if}
			</p>
		{/if}
		{#if adding}
			<form
				class="flex flex-wrap items-center gap-2 rounded-lg border bg-muted/40 p-3 text-sm"
				onsubmit={add}
			>
				<span class="font-medium">{shortName(name)}</span>
				<Select.Root type="single" bind:value={relation}>
					<Select.Trigger class="w-52" aria-label="Relation">
						{relations.find((r) => r.value === relation)?.label}
					</Select.Trigger>
					<Select.Content>
						{#each relations as r (r.value)}
							<Select.Item value={r.value}>{r.label}</Select.Item>
						{/each}
					</Select.Content>
				</Select.Root>
				<RepoPicker repos={others} bind:value={target} label="The other repository" class="w-60" />
				{#if uses}
					<span class="min-w-0 text-muted-foreground">for “{uses}”</span>
				{/if}
				<div class="ml-auto flex gap-2">
					<Button type="submit" size="sm" disabled={!target}>Add</Button>
					<Button type="button" variant="ghost" size="sm" onclick={() => (adding = false)}>
						Cancel
					</Button>
				</div>
			</form>
		{/if}

		{#if view.isPending}
			<p class="text-sm text-muted-foreground">Loading…</p>
		{:else if visible.length === 0}
			<p class="text-sm text-muted-foreground">
				No links to other repositories found yet. They come from the Indexer's summaries, go.mod
				files and engineers.
			</p>
		{:else}
			<div
				class="hidden grid-cols-[minmax(0,1fr)_6.5rem_minmax(0,15rem)_6.5rem_minmax(0,1fr)] items-center gap-y-3 md:grid"
				style:grid-template-rows="auto repeat({rows}, minmax(3.25rem, auto)) auto auto"
			>
				<span class="col-start-1 row-start-1 text-xs font-semibold text-muted-foreground">
					Calls it or uses it
				</span>
				<span class="col-start-5 row-start-1 text-xs font-semibold text-muted-foreground">
					It calls, uses or deploys
				</span>
				{#each left.slice(0, cap) as l, i (key(l))}
					<div class="col-start-1" style:grid-row={i + 2}>{@render box(other(l), l)}</div>
					<div class="col-start-2" style:grid-row={i + 2}>{@render arrow(l)}</div>
				{/each}
				<div
					class="col-start-3 flex flex-col justify-center self-stretch rounded-xl border-2 border-primary bg-secondary px-4 py-3"
					style:grid-row="2 / span {rows}"
				>
					<span class="font-semibold">{shortName(name)}</span>
					<span class="text-xs text-muted-foreground">this repository</span>
					{#if self?.purpose}<span class="mt-1.5 text-sm">{self.purpose}</span>{/if}
				</div>
				{#each right.slice(0, cap) as l, i (key(l))}
					<div class="col-start-4" style:grid-row={i + 2}>{@render arrow(l)}</div>
					<div class="col-start-5" style:grid-row={i + 2}>{@render box(other(l), l)}</div>
				{/each}
				{#if below.length}
					<div
						class="col-start-3 flex h-12 items-center justify-center gap-2"
						style:grid-row={rows + 2}
						aria-hidden="true"
					>
						<svg width="10" height="48" viewBox="0 0 10 48">
							<line x1="5" y1="48" x2="5" y2="8" stroke={kindColor('deploys')} stroke-width="1.8" />
							<path d="M1 10 L5 0 L9 10 Z" fill={kindColor('deploys')} />
						</svg>
						<span class="text-xs text-muted-foreground">deploys</span>
					</div>
					<div
						class="col-span-3 col-start-2 flex flex-wrap justify-center gap-3"
						style:grid-row={rows + 3}
					>
						{#each below as l (key(l))}
							<div class="w-56">{@render box(other(l), l)}</div>
						{/each}
					</div>
				{/if}
			</div>
			{#if left.length > cap || right.length > cap}
				<p class="hidden text-xs text-muted-foreground md:block">
					The diagram shows {cap} on each side; the list below has them all.
				</p>
			{/if}
		{/if}

		{#if links.length}
			<section aria-labelledby="found" class="flex flex-col">
				<h3 id="found" class="mb-1 text-sm font-semibold">How each link was found</h3>
				<ul class="divide-y border-y">
					{#each [...visible, ...links.filter((l) => l.status === 'hidden')] as l (key(l))}
						{@const o = other(l)}
						{@const fact = l.evidence.find((e) => e.factId)}
						{@const hiding = l.evidence.find((e) => e.hiding)}
						{@const own = l.evidence.find((e) => e.origin === 'human' && !e.hiding && e.linkId)}
						{@const found = l.evidence.some((e) => e.origin !== 'human')}
						<li
							class={cn(
								'flex flex-wrap items-start justify-between gap-x-4 gap-y-2 py-3',
								l.status === 'hidden' && 'opacity-60'
							)}
						>
							<div class="min-w-0 flex-[1_1_22rem]">
								<p class="text-sm">
									<span class="font-medium">
										{l.from === id ? shortName(name) : shortName(o?.name ?? '?')}
									</span>
									{verb(l.kind, true)}
									<span class="font-medium">
										{l.from === id ? shortName(o?.name ?? '?') : shortName(name)}
									</span>
									{#if l.status === 'unconfirmed'}
										<span class="ml-1 rounded-full bg-secondary px-2 py-0.5 text-xs font-medium">
											unconfirmed
										</span>
									{:else if l.status === 'hidden'}
										<span class="ml-1 rounded-full bg-muted px-2 py-0.5 text-xs font-medium">
											hidden from the map
										</span>
									{/if}
								</p>
								{#each l.evidence.filter((e) => !e.hiding) as e, i (i)}
									<p class="text-xs text-muted-foreground">
										{how(e)}{#if e.path}:
											<span class="font-mono">{e.path}{e.line ? `:${e.line}` : ''}</span>
										{/if}
									</p>
									{#if e.excerpt}
										<p
											class="mt-0.5 mb-1 truncate rounded bg-muted px-2 py-0.5 font-mono text-xs"
											title={e.excerpt}
										>
											{@render line(e.excerpt, e.quote)}
										</p>
									{/if}
								{/each}
							</div>
							<div class="flex flex-wrap gap-1.5">
								{#if l.status === 'unconfirmed' && fact?.factId}
									<Button size="sm" onclick={() => decide(fact.factId!, true)}>Confirm</Button>
									<Button size="sm" variant="outline" onclick={() => decide(fact.factId!, false)}>
										Reject
									</Button>
								{/if}
								{#if hiding?.linkId}
									<Button
										size="sm"
										variant="outline"
										onclick={() => undo(hiding.linkId!, 'Shown on the map again.')}
									>
										Show again
									</Button>
								{:else}
									{#if own?.linkId}
										<Button
											size="sm"
											variant="ghost"
											onclick={() => undo(own.linkId!, 'Your link is removed.')}
										>
											Remove
										</Button>
									{/if}
									{#if found && l.status === 'active'}
										<Button size="sm" variant="ghost" onclick={() => hide(l)}>Hide</Button>
									{/if}
								{/if}
							</div>
						</li>
					{/each}
				</ul>
			</section>
		{/if}

		{#if unknown.length || outside.length || external.length}
			<details class="rounded-lg bg-attention-soft/60 px-4 py-3 text-sm" open={unknown.length > 0}>
				<summary class="cursor-pointer font-medium">
					Not matched: {unknown.length}
					{unknown.length === 1 ? 'reference' : 'references'} to repositories or services Zunft doesn't
					know
				</summary>
				<p class="mt-1 text-muted-foreground">
					The Indexer read these but found nothing of ours they name. It reads the repository again
					once a new repository or service turns up. Link one to the repository it means, or mark it
					as not ours.
				</p>
				<ul class="mt-2 flex flex-col gap-1.5">
					{#each unknown as r (`${r.reference}|${r.path}|${r.line}`)}
						<li
							class="flex flex-wrap items-center justify-between gap-x-3 gap-y-2 rounded-md bg-background px-3 py-2"
						>
							<span class="flex min-w-0 flex-[1_1_20rem] flex-col">
								<span class="font-mono break-all">{r.reference}</span>
								<span class="text-xs text-muted-foreground">
									{verb(r.kind, true)}, in
									<span class="font-mono">{r.path}:{r.line}</span> at {sha(r.commit)}
								</span>
								{#if r.excerpt}
									<span
										class="mt-1 truncate rounded bg-muted px-2 py-0.5 font-mono text-xs"
										title={r.excerpt}
									>
										{@render line(r.excerpt, r.quote)}
									</span>
								{/if}
							</span>
							<span class="flex gap-1.5">
								<Button size="sm" variant="outline" onclick={() => startAdd(r.reference, r.kind)}>
									Link to a repository
								</Button>
								<Button size="sm" variant="ghost" onclick={() => notOurs(r.reference)}>
									Not ours
								</Button>
							</span>
						</li>
					{/each}
				</ul>
				{#if outside.length}
					<p class="mt-3 text-muted-foreground">
						Not ours, as the Indexer read them:
						{#each outside as r, i (`${r.reference}|${r.path}|${r.line}`)}
							{i ? ', ' : ''}<span class="font-mono" title="{r.path}:{r.line}">{r.reference}</span>
						{/each}
					</p>
				{/if}
				{#if external.length}
					<p class="mt-3 text-muted-foreground">
						Marked as not ours:
						{#each external as x, i (x.id)}
							{i ? ', ' : ''}<span class="font-mono">{x.uses}</span>
							<button
								type="button"
								class="text-primary hover:underline"
								onclick={() => undo(x.id, 'Back in the list.')}
							>
								undo
							</button>
						{/each}
					</p>
				{/if}
			</details>
		{/if}
	</Card.Content>
</Card.Root>
