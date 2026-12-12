<script lang="ts">
	import { createQuery, useQueryClient } from '@tanstack/svelte-query';
	import Check from '@lucide/svelte/icons/check';
	import X from '@lucide/svelte/icons/x';
	import { page } from '$app/state';
	import { resolve } from '$app/paths';
	import type { ResolvedPathname } from '$app/types';
	import { toast } from 'svelte-sonner';
	import * as Card from '#lib/components/ui/card/index.js';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.js';
	import PageHeader from '#lib/components/PageHeader.svelte';
	import RunStatus from '#lib/components/runs/RunStatus.svelte';
	import ChangeSetStatus from '#lib/components/runs/ChangeSetStatus.svelte';
	import ChangeSetView from '#lib/components/runs/ChangeSetView.svelte';
	import OutboxDecision from '#lib/components/OutboxDecision.svelte';
	import { Badge } from '#lib/components/ui/badge/index.js';
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import { api, unwrap } from '#lib/api/client.js';
	import { taskState, toneClass, toneDot } from '#lib/work.js';
	import { cn } from '#lib/utils.js';
	import { changeSetQuery, findingQuery, runActive, workItemQuery } from '#lib/queries.js';
	import { formatDateTime, formatDuration } from '#lib/format.js';

	const id = $derived(page.params.id ?? '');
	const qc = useQueryClient();
	const wi = createQuery(() => workItemQuery(id));
	const run = $derived(wi.data?.latestRun ?? null);
	const active = $derived(runActive(run?.status));
	// The finding this task is made from: it leaves Work's new findings when the task is created, so it
	// shows here instead.
	const finding = createQuery(() => ({
		...findingQuery(wi.data?.findingId ?? ''),
		enabled: !!wi.data?.findingId
	}));
	const findingHref = $derived(
		`${resolve('/(app)/knowledge/findings')}?id=${finding.data?.id ?? ''}` as ResolvedPathname
	);
	const severityDot = {
		high: 'bg-destructive',
		medium: 'bg-warning',
		low: 'bg-muted-foreground/50'
	};
	// The task's latest change set, with its diff, once its run submitted one.
	const csId = $derived(wi.data?.changeSet?.runId === run?.id ? wi.data?.changeSet?.id : undefined);
	const cs = createQuery(() => ({ ...changeSetQuery(csId ?? ''), enabled: !!csId }));
	let busy = $state(false);

	async function start() {
		busy = true;
		try {
			await unwrap(api.POST('/api/work-items/{id}/run', { params: { path: { id } } }));
			void qc.invalidateQueries({ queryKey: ['work-item', id] });
			void qc.invalidateQueries({ queryKey: ['work-items'] });
			void qc.invalidateQueries({ queryKey: ['runs'] });
			toast.success('The Engineer has started.');
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		} finally {
			busy = false;
		}
	}
</script>

{#if wi.data}
	{@const w = wi.data}
	{@const st = taskState(w)}
	<PageHeader band title={w.title}>
		{#snippet crumbs()}
			<a href={resolve('/(app)/work')} class="text-primary hover:underline">Work</a> /
			<a
				href={resolve('/(app)/work/cases/[id]', { id: w.caseId })}
				class="text-primary hover:underline"
			>
				Case
			</a> / Task
		{/snippet}
		{#snippet lead()}<AgentBadge role="engineer" size="lg" />{/snippet}
		{#snippet meta()}
			<span
				class={cn(
					'flex items-center gap-2 rounded-full bg-background px-3 py-1 font-semibold',
					toneClass[st.tone]
				)}
			>
				<span class={cn('size-2 rounded-full', toneDot[st.tone])}></span>{st.label}
			</span>
			<span class="text-muted-foreground">
				Engineer · {[w.repo.name, ...(w.changeSet?.repos ?? []).map((p) => p.repo)].join(' + ')} · from
				<span class="font-mono">{w.base}</span>
			</span>
		{/snippet}
		{#snippet actions()}
			<Button variant={run ? 'outline' : 'default'} disabled={busy || active} onclick={start}>
				{run ? 'Run the Engineer again' : 'Start the Engineer'}
			</Button>
		{/snippet}
	</PageHeader>

	<div class="flex flex-wrap items-start gap-5">
		<div class="flex min-w-0 flex-[999_1_560px] flex-col gap-5">
			<Card.Root>
				<Card.Header class="flex flex-row flex-wrap items-center justify-between gap-3">
					<Card.Title>Change set</Card.Title>
					{#if cs.data && w.outbox?.status === 'done' && w.outbox.changeSetId === cs.data.id}
						<Badge variant="outline" class="border-primary text-primary">Pushed</Badge>
					{:else if cs.data}
						<ChangeSetStatus status={cs.data.status} />
					{:else if run}
						<RunStatus status={run.status} />
					{/if}
				</Card.Header>
				<Card.Content>
					{#if cs.data}
						{#if w.outbox && w.outbox.changeSetId === cs.data.id}
							<OutboxDecision item={w.outbox} changeSet={cs.data} class="mb-6" />
						{/if}
						<ChangeSetView cs={cs.data} answerable={!active} />
					{:else if !run}
						<p class="text-muted-foreground">
							No Engineer run yet. Start the Engineer to work on this task.
						</p>
					{:else if active}
						<p class="text-muted-foreground">
							The Engineer is working on the task. This page updates by itself; the run shows each
							step.
						</p>
					{:else if csId}
						<p class="text-muted-foreground">Loading…</p>
					{:else}
						<p class="text-muted-foreground">
							The run ended without a result{run.error ? `: ${run.error}` : '.'}
						</p>
					{/if}
				</Card.Content>
			</Card.Root>
		</div>

		<div class="flex min-w-0 flex-[1_1_300px] flex-col gap-5">
			{#if finding.data}
				{@const fd = finding.data}
				<Card.Root>
					<Card.Content class="flex flex-col gap-2.5 text-sm">
						<p class="flex items-start gap-2">
							<span
								class={cn('mt-1.5 size-2 shrink-0 rounded-full', severityDot[fd.severity])}
								aria-label={fd.severity}
							></span>
							<span>Made from finding: <span class="font-semibold">{fd.title}</span></span>
						</p>
						<span
							class="inline-flex w-fit items-center rounded-full bg-muted px-2.5 py-0.5 text-xs"
						>
							{fd.status}
						</span>
						<a
							href={findingHref}
							class={buttonVariants({ variant: 'outline', size: 'sm', class: 'self-start' })}
						>
							Open the finding
						</a>
					</Card.Content>
				</Card.Root>
			{/if}
			{#if w.pullRequest}
				{@const pr = w.pullRequest}
				<!-- The pull request the outbox opened on GitHub after the ack (step 5b). -->
				<Card.Root>
					<Card.Header class="flex flex-row items-center justify-between gap-3">
						<Card.Title>Pull request</Card.Title>
						<Badge
							variant="outline"
							class={cn(pr.state === 'open' && !pr.draft && 'border-primary text-primary')}
						>
							{pr.state === 'open'
								? pr.draft
									? 'Draft'
									: 'Open'
								: pr.state === 'merged'
									? 'Merged'
									: 'Closed'}
						</Badge>
					</Card.Header>
					<Card.Content class="flex flex-col gap-2 text-sm">
						<a
							href={pr.url}
							target="_blank"
							rel="external noopener noreferrer"
							class="font-semibold text-primary hover:underline"
						>
							#{pr.number}
							{pr.title}
						</a>
						<p class="text-muted-foreground">
							<span class="font-mono">{pr.headBranch}</span> into
							<span class="font-mono">{pr.baseBranch}</span>{pr.headSha
								? `, at ${pr.headSha.slice(0, 8)}`
								: ''}
						</p>
						{#if pr.approvedBy}
							<!-- A person's approval on GitHub lets fixes for failing checks go without an ack (D98). -->
							<p class="flex items-center gap-1.5">
								<Check class="size-4 text-primary" />Approved by @{pr.approvedBy} on GitHub.
								<span class="text-muted-foreground">
									Fixes for failing checks go without an ack: {pr.autoPushes} of 3 so far.
								</span>
							</p>
						{/if}
						{#if pr.checks}
							{@const ck = pr.checks}
							<!-- What CI said last; failed checks with the end of their logs (step 5b). -->
							{#if ck.status === 'passed'}
								<p class="flex items-center gap-1.5 text-primary">
									<Check class="size-4" />Checks passed at
									<span class="font-mono">{ck.headSha.slice(0, 8)}</span>
								</p>
							{:else}
								<p class="flex items-center gap-1.5 text-destructive">
									<X class="size-4" />Checks failed at
									<span class="font-mono">{ck.headSha.slice(0, 8)}</span>
								</p>
								<ul class="flex flex-col gap-1.5">
									{#each ck.failures as f, i (i)}
										<li>
											<details class="rounded-md border">
												<summary class="cursor-pointer px-3 py-1.5">
													<span class="font-medium">{f.name}</span>
													<span class="text-muted-foreground">
														({f.conclusion.replace('_', ' ')})
													</span>
												</summary>
												<div class="flex flex-col gap-2 border-t px-3 py-2">
													{#if f.summary}<p class="whitespace-pre-wrap">{f.summary}</p>{/if}
													{#if f.log}
														<pre
															class="max-h-64 overflow-auto rounded-md bg-muted p-2 font-mono text-xs whitespace-pre-wrap">{f.log}</pre>
													{/if}
													{#if f.url}
														<a
															href={f.url}
															target="_blank"
															rel="external noopener noreferrer"
															class="text-primary hover:underline"
														>
															Open the check on GitHub
														</a>
													{/if}
												</div>
											</details>
										</li>
									{/each}
								</ul>
								{#if ck.runId}
									<p class="text-muted-foreground">
										The Engineer tries a fix on top of it;
										<a
											href={resolve('/(app)/guild/runs/[id]', { id: ck.runId })}
											class="text-primary hover:underline"
										>
											its run
										</a>. {pr.approvedBy && pr.autoPushes < 3
											? 'With the approval on GitHub, the fix goes without an ack.'
											: 'The fix waits in Work like any change.'}
									</p>
								{:else if ck.note}
									<p class="text-muted-foreground">{ck.note}</p>
								{/if}
							{/if}
						{/if}
					</Card.Content>
				</Card.Root>
			{/if}
			<Card.Root>
				<Card.Header><Card.Title>Task</Card.Title></Card.Header>
				<Card.Content>
					<dl class="grid grid-cols-[auto_1fr] gap-x-4 gap-y-2 text-sm">
						<dt class="text-muted-foreground">Repository</dt>
						<dd class="font-mono break-all">{w.repo.name}</dd>
						<dt class="text-muted-foreground">Base</dt>
						<dd class="font-mono break-all">{w.base}</dd>
						<dt class="text-muted-foreground">Created</dt>
						<dd>{formatDateTime(w.createdAt)}</dd>
					</dl>
					{#if w.description}
						<p class="mt-4 text-sm leading-relaxed whitespace-pre-wrap">{w.description}</p>
					{/if}
				</Card.Content>
			</Card.Root>

			{#if run}
				<Card.Root>
					<Card.Header class="flex flex-row items-center justify-between gap-3">
						<Card.Title>Engineer run</Card.Title>
						<RunStatus status={run.status} />
					</Card.Header>
					<Card.Content class="flex flex-col gap-3 text-sm">
						<dl class="grid grid-cols-[auto_1fr] gap-x-4 gap-y-2">
							<dt class="text-muted-foreground">Took</dt>
							<dd>
								{run.startedAt ? formatDuration(run.startedAt, run.finishedAt) : 'not started yet'}
							</dd>
							<dt class="text-muted-foreground">Tokens</dt>
							<dd class="tabular-nums">
								{run.tokensUsed.toLocaleString('en')} of {run.tokenBudget.toLocaleString('en')}
							</dd>
						</dl>
						<a
							href={resolve('/(app)/guild/runs/[id]', { id: run.id })}
							class={buttonVariants({ variant: 'outline', size: 'sm', class: 'self-start' })}
						>
							Open run
						</a>
					</Card.Content>
				</Card.Root>
			{/if}
		</div>
	</div>
{:else if wi.isError}
	<PageHeader title="Task" description="This task doesn't exist." />
{:else}
	<p class="text-muted-foreground">Loading…</p>
{/if}
