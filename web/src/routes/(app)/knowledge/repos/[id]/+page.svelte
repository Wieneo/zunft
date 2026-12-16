<script lang="ts">
	import { createQuery, useQueryClient } from '@tanstack/svelte-query';
	import { page } from '$app/state';
	import { resolve } from '$app/paths';
	import type { ResolvedPathname } from '$app/types';
	import { toast } from 'svelte-sonner';
	import LoaderCircle from '@lucide/svelte/icons/loader-circle';
	import Clock from '@lucide/svelte/icons/clock';
	import * as Card from '#lib/components/ui/card/index.js';
	import { Badge } from '#lib/components/ui/badge/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import PageHeader from '#lib/components/PageHeader.svelte';
	import RepoRelations from '#lib/components/relations/RepoRelations.svelte';
	import RepoDependencies from '#lib/components/RepoDependencies.svelte';
	import { api, unwrap } from '#lib/api/client.js';
	import {
		busySummary,
		catalogReposQuery,
		findingsQuery,
		reposQuery,
		sourcesQuery
	} from '#lib/queries.js';
	import { timeAgo } from '#lib/format.js';

	// One repository: where it comes from, and Zunft's summary of it (D77), written by an Indexer
	// run at a commit of its default branch.
	const id = $derived(page.params.id ?? '');
	const qc = useQueryClient();
	// The services' view of the repositories, at one service if named.
	const serviceHref = (name?: string) =>
		`${resolve('/(app)/knowledge/repos')}?view=services${name ? `&service=${encodeURIComponent(name)}` : ''}` as ResolvedPathname;
	const repos = createQuery(() => reposQuery());
	const sources = createQuery(() => sourcesQuery());
	const repo = $derived(repos.data?.find((r) => r.id === id) ?? null);
	const source = $derived(sources.data?.find((s) => s.id === repo?.sourceId) ?? null);
	// Where it runs and what's open, from the catalog and the findings.
	const catalog = createQuery(() => catalogReposQuery());
	const entry = $derived(catalog.data?.find((r) => r.id === id) ?? null);
	const allFindings = createQuery(() => findingsQuery());
	const open = $derived(
		(allFindings.data ?? []).filter(
			(f) => f.repo === repo?.name && (f.status === 'new' || f.status === 'acknowledged')
		)
	);
	const dot: Record<string, string> = {
		high: 'bg-destructive',
		medium: 'bg-warning',
		low: 'bg-muted-foreground/50'
	};
	const summary = createQuery(() => ({
		queryKey: ['repo-summary', id],
		queryFn: () => unwrap(api.GET('/api/repos/{id}/summary', { params: { path: { id } } })),
		refetchInterval: (q: { state: { data?: { pending?: { status: string } | null } } }) =>
			busySummary(q.state.data?.pending?.status) ? 5000 : false
	}));
	const latest = $derived(summary.data?.latest ?? null);
	const pending = $derived(summary.data?.pending ?? null);
	const ahead = $derived(summary.data?.ahead ?? 0);
	const f = $derived(latest?.fields ?? null);
	let busy = $state(false);

	async function summarize() {
		busy = true;
		try {
			const s = await unwrap(api.POST('/api/repos/{id}/summarize', { params: { path: { id } } }));
			void qc.invalidateQueries({ queryKey: ['repo-summary', id] });
			void qc.invalidateQueries({ queryKey: ['catalog-repos'] });
			toast.success(
				s.status === 'queued'
					? 'Summary queued. It starts when a running summary ends.'
					: 'The Indexer is reading the repository.'
			);
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		} finally {
			busy = false;
		}
	}

	// The Auditor (D81): the newest audit, and one queued, running or failed since.
	const audit = createQuery(() => ({
		queryKey: ['repo-audit', id],
		queryFn: () => unwrap(api.GET('/api/repos/{id}/audit', { params: { path: { id } } })),
		refetchInterval: (q: { state: { data?: { pending?: { status: string } | null } } }) =>
			busySummary(q.state.data?.pending?.status) ? 5000 : false
	}));
	const auditPending = $derived(audit.data?.pending ?? null);
	let auditing = $state(false);

	async function auditNow() {
		auditing = true;
		try {
			const a = await unwrap(api.POST('/api/repos/{id}/audit', { params: { path: { id } } }));
			void qc.invalidateQueries({ queryKey: ['repo-audit', id] });
			toast.success(
				a.status === 'queued'
					? 'Audit queued. It starts when a running audit ends.'
					: 'The Auditor is reading the repository.'
			);
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		} finally {
			auditing = false;
		}
	}

	const sha = (s: string) => s.slice(0, 8);
	// A workload as the catalog keeps it: namespace/Kind/name, the namespace - when unknown.
	function workload(w: string) {
		const [namespace, kind, name] = w.split('/');
		return name
			? { key: w, kind, name, namespace: namespace === '-' ? '' : namespace }
			: { key: w, kind: '', name: w, namespace: '' };
	}
	const kinds: Record<string, string> = {
		service: 'Service',
		library: 'Library',
		tool: 'Tool',
		infrastructure: 'Infrastructure',
		docs: 'Documentation',
		other: 'Other'
	};
</script>

{#if repo}
	<PageHeader band title={repo.name}>
		{#snippet crumbs()}
			<a href={resolve('/(app)/knowledge')} class="text-primary hover:underline">Knowledge</a> /
			<a href={resolve('/(app)/knowledge/repos')} class="text-primary hover:underline">
				Repositories
			</a>
		{/snippet}
		{#snippet meta()}
			<span class="rounded-lg bg-background px-2.5 py-0.5">
				{source
					? `${source.kind === 'github' ? 'GitHub' : 'GitLab'} · ${source.scope}`
					: 'Added by hand'}
			</span>
			<span class="rounded-lg bg-background px-2.5 py-0.5 font-mono">
				{repo.defaultBranch}{repo.headSha ? ` @ ${sha(repo.headSha)}` : ''}
			</span>
			{#if repo.archivedAt}
				<span class="rounded-lg bg-attention-soft px-2.5 py-0.5 text-warning">
					Archived: {repo.archivedReason}
				</span>
			{/if}
		{/snippet}
	</PageHeader>

	<div class="mb-5"><RepoRelations id={repo.id} name={repo.name} /></div>

	<div class="flex flex-wrap items-start gap-5">
		<Card.Root class="min-w-0 flex-[999_1_560px]">
			<Card.Header class="flex flex-row flex-wrap items-start justify-between gap-3">
				<div class="flex min-w-0 flex-col gap-1.5">
					<Card.Title>Summary</Card.Title>
					{#if latest}
						<Card.Description>
							Written by the Indexer at commit <span class="font-mono">{sha(latest.commit)}</span>,
							{timeAgo(latest.finishedAt ?? latest.createdAt)}.
							{#if repo.headSha && repo.headSha !== latest.commit}
								The branch has moved on since; a new summary follows.
							{/if}
						</Card.Description>
					{/if}
				</div>
				<Button
					size="sm"
					variant="outline"
					disabled={busy || busySummary(pending?.status) || !!repo.archivedAt || !repo.headSha}
					onclick={summarize}
				>
					Summarise now
				</Button>
			</Card.Header>
			<Card.Content class="flex flex-col gap-5 text-sm">
				{#if pending?.status === 'running'}
					<p class="flex items-center gap-2 rounded-md bg-muted px-3 py-2">
						<LoaderCircle class="size-4 animate-spin text-primary" aria-hidden="true" />
						The Indexer is reading commit <span class="font-mono">{sha(pending.commit)}</span>.
						{#if pending.runId}
							<a href={resolve('/(app)/guild/runs/[id]', { id: pending.runId })} class="underline">
								Follow the run
							</a>
						{/if}
					</p>
				{:else if pending?.status === 'queued'}
					<p class="flex items-center gap-2 rounded-md bg-muted px-3 py-2">
						<Clock class="size-4 text-muted-foreground" aria-hidden="true" />
						Queued{ahead ? `, ${ahead} ahead of it` : ', next in line'}. It starts when a running
						summary ends.
					</p>
				{:else if pending?.status === 'failed'}
					<p class="rounded-md bg-muted px-3 py-2">
						The summary at <span class="font-mono">{sha(pending.commit)}</span> failed: {pending.error}
						{#if pending.runId}
							<a href={resolve('/(app)/guild/runs/[id]', { id: pending.runId })} class="underline">
								See the run
							</a>
						{/if}
					</p>
				{/if}

				{#if f}
					<div class="flex flex-col gap-2">
						<span class="flex flex-wrap gap-1.5">
							<Badge variant="outline">{kinds[f.kind] ?? f.kind}</Badge>
							{#each f.languages as l (l)}<Badge variant="secondary">{l}</Badge>{/each}
						</span>
						<p class="text-base leading-relaxed">{f.purpose}</p>
					</div>

					{#if f.build || f.test || f.run}
						<dl class="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1.5">
							{#if f.build}<dt class="text-muted-foreground">Build</dt>
								<dd class="font-mono text-xs break-all">{f.build}</dd>{/if}
							{#if f.test}<dt class="text-muted-foreground">Test</dt>
								<dd class="font-mono text-xs break-all">{f.test}</dd>{/if}
							{#if f.run}<dt class="text-muted-foreground">Run</dt>
								<dd class="font-mono text-xs break-all">{f.run}</dd>{/if}
						</dl>
					{/if}

					{#if f.structure.length}
						<div>
							<h3 class="mb-1.5 font-medium text-muted-foreground">Structure</h3>
							<ul class="flex flex-col gap-1">
								{#each f.structure as a (a.path)}
									<li>
										<span class="font-mono text-xs">{a.path}</span>
										<span class="text-muted-foreground"> {a.description}</span>
									</li>
								{/each}
							</ul>
						</div>
					{/if}

					<div class="grid gap-5 sm:grid-cols-2">
						{#each [{ label: 'Offers', items: f.offers }, { label: 'Uses', items: f.uses }] as g (g.label)}
							{#if g.items.length}
								<div>
									<h3 class="mb-1.5 font-medium text-muted-foreground">{g.label}</h3>
									<ul class="flex list-disc flex-col gap-1 pl-4">
										{#each g.items as it, i (i)}<li>{it}</li>{/each}
									</ul>
								</div>
							{/if}
						{/each}
					</div>

					{#if f.deployment}
						<div>
							<h3 class="mb-1.5 font-medium text-muted-foreground">Deployment</h3>
							<p class="leading-relaxed">{f.deployment}</p>
						</div>
					{/if}
					{#if f.conventions.length}
						<div>
							<h3 class="mb-1.5 font-medium text-muted-foreground">Conventions</h3>
							<ul class="flex list-disc flex-col gap-1 pl-4">
								{#each f.conventions as c, i (i)}<li>{c}</li>{/each}
							</ul>
						</div>
					{/if}
					{#if f.owners || f.notes}
						<dl class="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1.5">
							{#if f.owners}<dt class="text-muted-foreground">Owners</dt>
								<dd>{f.owners}</dd>{/if}
							{#if f.notes}<dt class="text-muted-foreground">Notes</dt>
								<dd class="leading-relaxed">{f.notes}</dd>{/if}
						</dl>
					{/if}
				{:else if !summary.isPending && !busySummary(pending?.status)}
					<p class="text-muted-foreground">
						No summary yet. The Indexer reads every repository once the worker has fetched it; or
						start it now.
					</p>
				{/if}
			</Card.Content>
		</Card.Root>

		<div class="flex min-w-0 flex-[1_1_300px] flex-col gap-5">
			<Card.Root>
				<Card.Header>
					<Card.Title>Runs as</Card.Title>
					<Card.Description>
						The services built or deployed from it, from the catalog.
					</Card.Description>
				</Card.Header>
				<Card.Content class="flex flex-col gap-3 text-sm">
					{#each entry?.runsAs ?? [] as svc (svc.name)}
						<div>
							<a href={serviceHref(svc.name)} class="font-mono font-medium hover:underline">
								{svc.name}
							</a>
							{#if !svc.confirmed}<span
									class="ml-1 text-xs whitespace-nowrap text-muted-foreground"
								>
									(a guess)
								</span>{/if}
							{#each svc.workloads.map(workload) as w (w.key)}
								<div class="text-xs text-muted-foreground">
									{w.kind} <span class="font-mono whitespace-nowrap">{w.name}</span>
									{#if w.namespace}in <span class="font-mono whitespace-nowrap">
											{w.namespace}
										</span>{/if}
								</div>
							{/each}
						</div>
					{:else}
						<p class="text-muted-foreground">No service in the catalog comes from it.</p>
					{/each}
					<a href={serviceHref()} class="text-xs underline"> All services </a>
				</Card.Content>
			</Card.Root>

			<Card.Root>
				<Card.Header class="flex flex-row flex-wrap items-start justify-between gap-2">
					<div class="flex min-w-0 flex-col gap-1.5">
						<Card.Title>Open findings</Card.Title>
						<Card.Description>
							{#if auditPending?.status === 'running'}
								The Auditor is reading commit <span class="font-mono">
									{sha(auditPending.commit)}
								</span>.{#if auditPending.runId}
									<a
										href={resolve('/(app)/guild/runs/[id]', { id: auditPending.runId })}
										class="underline"
									>
										Follow the run
									</a>{/if}
							{:else if auditPending?.status === 'queued'}
								Audit queued{audit.data?.ahead ? `, ${audit.data.ahead} ahead of it` : ''}.
							{:else if auditPending?.status === 'failed'}
								The last audit failed: {auditPending.error}
							{:else if audit.data?.latest}
								{@const l = audit.data.latest}
								Audited at <span class="font-mono">{sha(l.commit)}</span>, {timeAgo(
									l.finishedAt ?? l.createdAt
								)}: {l.found}
								{l.found === 1 ? 'finding' : 'findings'}{l.dropped
									? `, ${l.dropped} left out without evidence`
									: ''}.
							{:else}
								Not audited yet.
							{/if}
						</Card.Description>
					</div>
					<Button
						size="sm"
						variant="outline"
						disabled={auditing ||
							busySummary(auditPending?.status) ||
							!!repo.archivedAt ||
							!repo.headSha}
						onclick={auditNow}
					>
						Audit now
					</Button>
				</Card.Header>
				<Card.Content class="flex flex-col gap-2 text-sm">
					{#each open.slice(0, 8) as f (f.id)}
						<div class="flex items-start gap-2">
							<span
								class="mt-1.5 size-2 shrink-0 rounded-full {dot[f.severity]}"
								aria-label={f.severity}
							></span>
							<span>{f.title}</span>
						</div>
					{:else}
						<p class="text-muted-foreground">None.</p>
					{/each}
					{#if open.length}
						<a href={resolve('/(app)/knowledge/findings')} class="text-xs underline">
							{open.length > 8 ? `All ${open.length} in Findings` : 'In Findings'}
						</a>
					{/if}
				</Card.Content>
			</Card.Root>

			<RepoDependencies id={repo.id} name={repo.name} />

			<Card.Root>
				<Card.Header><Card.Title>Repository</Card.Title></Card.Header>
				<Card.Content>
					<dl class="grid grid-cols-[auto_1fr] gap-x-4 gap-y-2 text-sm">
						<dt class="text-muted-foreground">Remote</dt>
						<dd class="font-mono text-xs break-all">{repo.remote}</dd>
						<dt class="text-muted-foreground">Fetched</dt>
						<dd>
							{#if repo.syncError}<span class="text-destructive">{repo.syncError}</span>
							{:else if repo.syncedAt}{timeAgo(repo.syncedAt)}{:else}not yet{/if}
						</dd>
					</dl>
				</Card.Content>
			</Card.Root>
		</div>
	</div>
{:else if repos.isPending}
	<p class="text-muted-foreground">Loading…</p>
{:else}
	<PageHeader title="Repository" description="This repository doesn't exist." />
{/if}
