<script lang="ts">
	import { createQuery, useQueryClient } from '@tanstack/svelte-query';
	import Check from '@lucide/svelte/icons/check';
	import X from '@lucide/svelte/icons/x';
	import { page } from '$app/state';
	import { resolve } from '$app/paths';
	import type { ResolvedPathname } from '$app/types';
	import { toast } from 'svelte-sonner';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.js';
	import { Skeleton } from '#lib/components/ui/skeleton/index.js';
	import Head from '#lib/components/Head.svelte';
	import Rail from '#lib/components/Rail.svelte';
	import BackLink from '#lib/components/BackLink.svelte';
	import Ago from '#lib/components/Ago.svelte';
	import Ask from '#lib/components/Ask.svelte';
	import GateDetail from '#lib/components/cases/GateDetail.svelte';
	import MergeWait from '#lib/components/cases/MergeWait.svelte';
	import ChangeSetStatus from '#lib/components/runs/ChangeSetStatus.svelte';
	import ChangeSetView from '#lib/components/runs/ChangeSetView.svelte';
	import OutboxDecision from '#lib/components/OutboxDecision.svelte';
	import { api, unwrap } from '#lib/api/client.js';
	import { gateLabels, itemSteps, taskSteps, waitsForMerge } from '#lib/cases.js';
	import { taskState } from '#lib/work.js';
	import { cn } from '#lib/utils.js';
	import {
		caseQuery,
		changeSetQuery,
		findingQuery,
		runActive,
		workItemQuery
	} from '#lib/queries.js';
	import { formatDateTime, formatDuration } from '#lib/format.js';

	// A task's page, built like its case's: the same head, a rail of the task's own steps
	// (implement, review, ship), then what it asks for, what waits for a person and the change in
	// one column that scrolls with the page, and what there is to know about the task beside it.
	// What waits for a person is the same block as in Work and on the case, so a decision looks
	// and works the same wherever it is made.
	const id = $derived(page.params.id ?? '');
	const qc = useQueryClient();
	const wi = createQuery(() => workItemQuery(id));
	const run = $derived(wi.data?.latestRun ?? null);
	const active = $derived(runActive(run?.status));
	// The task's case says where the task stands, in the words Work uses, and what it waits for.
	const kase = createQuery(() => ({
		...caseQuery(wi.data?.caseId ?? ''),
		enabled: !!wi.data?.caseId
	}));
	const mine = $derived(kase.data?.tickets.find((t) => t.id === id));
	const gates = $derived((kase.data?.gates ?? []).filter((g) => g.ticketId === id));
	// A push that waits is shown with its change; then the change isn't shown a second time.
	const pushWaits = $derived(gates.some((g) => g.kind === 'ack' || g.kind === 'fix'));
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
			void qc.invalidateQueries({ queryKey: ['case'] });
			toast.success('The Engineer has started.');
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		} finally {
			busy = false;
		}
	}

	// Where the task stands: its case's words; until the case is here, what the task itself says.
	const tones = { attention: 'you', live: 'active', bad: 'failed', good: 'done', quiet: '' };
	const standing = $derived.by(() => {
		if (mine) return { text: mine.status, state: mine.state };
		if (!wi.data) return undefined;
		const st = taskState(wi.data);
		return { text: st.label, state: tones[st.tone] };
	});
	const prState = { open: 'Open', merged: 'Merged', closed: 'Closed' };
	const label =
		'text-[11px] leading-[14px] font-semibold tracking-[0.08em] text-muted-foreground uppercase';
	const h2 = 'text-lg leading-7 font-bold';
</script>

<svelte:head><title>{wi.data ? wi.data.title : 'Task'} · Zunft</title></svelte:head>

{#if wi.data}
	{@const w = wi.data}
	{@const caseHref = resolve('/(app)/work/cases/[id]', { id: w.caseId })}
	{@const repos = [w.repo.name, ...(w.changeSet?.repos ?? []).map((p) => p.repo)]}
	<div class="mx-auto max-w-[76rem]">
		<Head title={w.title} {standing}>
			{#snippet kicker()}
				<BackLink href={caseHref} label="Back to the case" />
			{/snippet}
			{#snippet meta()}
				A task for the Engineer in {repos.join(' and ')} · from
				<span class="font-mono text-xs">{w.base}</span>
				· opened <Ago at={w.createdAt} />
			{/snippet}
			{#snippet actions()}
				<a href={caseHref} class={buttonVariants({ variant: 'outline', size: 'sm' })}>The case</a>
				{#if run}
					<a
						href={resolve('/(app)/guild/runs/[id]', { id: run.id })}
						class={buttonVariants({ variant: 'outline', size: 'sm' })}
					>
						The run
					</a>
				{/if}
				<Button
					size="sm"
					variant={run ? 'outline' : 'default'}
					disabled={busy || active}
					onclick={start}
				>
					{run ? 'Run the Engineer again' : 'Start the Engineer'}
				</Button>
			{/snippet}
		</Head>
	</div>

	{#if mine}
		<div class="bleed-x mt-5 border-b">
			<div class="mx-auto max-w-[76rem]">
				<Rail steps={itemSteps(mine, taskSteps)} label="Where the task stands" />
			</div>
		</div>
	{/if}

	<div class="mx-auto flex max-w-[76rem] flex-wrap items-start gap-x-14 gap-y-8 pt-8">
		<div class="flex min-w-0 flex-[999_1_40rem] flex-col gap-8">
			{#if w.description}<Ask text={w.description} />{/if}

			{#if kase.isPending}
				<div class="flex flex-col gap-3" aria-busy="true" aria-label="Loading the task">
					<Skeleton class="h-6 w-40" />
					<Skeleton class="h-32 w-full" />
				</div>
			{:else}
				{#each gates as g (g.id)}
					<section aria-label={gateLabels[g.kind]} class="flex flex-col">
						<h2 class={cn(h2, 'text-warning')}>{gateLabels[g.kind]}</h2>
						<GateDetail
							gate={g}
							caseId={w.caseId}
							finding={finding.data ?? null}
							keys={gates.length === 1}
						/>
					</section>
				{/each}

				{#if mine && waitsForMerge(mine)}
					<section class="flex flex-col gap-2">
						<h2 class={h2}>Waits for a merge</h2>
						<MergeWait
							taskId={w.id}
							branch={mine.changeSet?.branch ?? ''}
							into={w.repo.defaultBranch}
						/>
					</section>
				{/if}

				{#if !pushWaits}
					<section class="flex flex-col gap-3">
						<div class="flex flex-wrap items-center gap-3">
							<h2 class={h2}>The change</h2>
							{#if cs.data && !(w.outbox && w.outbox.changeSetId === cs.data.id)}
								<ChangeSetStatus status={cs.data.status} waits={!cs.data.qa} />
							{/if}
						</div>
						{#if cs.data}
							{#if w.outbox && w.outbox.changeSetId === cs.data.id}
								<OutboxDecision item={w.outbox} changeSet={cs.data} plain class="border-y py-3" />
							{/if}
							<ChangeSetView
								cs={cs.data}
								answerable={!active && !gates.length}
								asked={!gates.some((g) => g.kind === 'question')}
							/>
						{:else if !run}
							<p class="text-sm leading-6 text-muted-foreground">
								The Engineer hasn't worked on this task yet.
							</p>
						{:else if active}
							<p class="text-sm leading-6 text-muted-foreground">
								The Engineer is working on the task. This page updates by itself; the run shows each
								step.
							</p>
						{:else if csId}
							<Skeleton class="h-32 w-full" />
						{:else}
							<p class="text-sm leading-6 [overflow-wrap:anywhere] text-destructive">
								The run ended without a result{run.error ? `: ${run.error}` : '.'}
							</p>
						{/if}
					</section>
				{/if}
			{/if}

			{#if w.pullRequest}
				{@const pr = w.pullRequest}
				<!-- The pull request the outbox opened on GitHub after the ack (step 5b). -->
				<section class="flex flex-col gap-2 text-sm leading-6">
					<h2 class={h2}>Pull request</h2>
					<p>
						<a
							href={pr.url}
							target="_blank"
							rel="external noopener noreferrer"
							class="font-semibold text-primary hover:underline"
						>
							#{pr.number}
							{pr.title}
						</a>
						<span class="text-muted-foreground">
							· {pr.state === 'open' && pr.draft ? 'Draft' : prState[pr.state]} ·
							<span class="font-mono text-xs">{pr.headBranch}</span> into
							<span class="font-mono text-xs">{pr.baseBranch}</span>{pr.headSha
								? `, at ${pr.headSha.slice(0, 8)}`
								: ''}
						</span>
					</p>
					{#if pr.approvedBy}
						<!-- A person's approval on GitHub lets fixes for failing checks go without an ack (D98). -->
						<p class="flex flex-wrap items-center gap-x-1.5">
							<Check class="size-4 text-success" />Approved by @{pr.approvedBy} on GitHub.
							<span class="text-muted-foreground">
								Fixes for failing checks go without an ack: {pr.autoPushes} of 3 so far.
							</span>
						</p>
					{/if}
					{#if pr.checks}
						{@const ck = pr.checks}
						<!-- What CI said last; failed checks with the end of their logs (step 5b). -->
						{#if ck.status === 'passed'}
							<p class="flex items-center gap-1.5 text-success">
								<Check class="size-4" />Checks passed at
								<span class="font-mono text-xs">{ck.headSha.slice(0, 8)}</span>
							</p>
						{:else}
							<p class="flex items-center gap-1.5 text-destructive">
								<X class="size-4" />Checks failed at
								<span class="font-mono text-xs">{ck.headSha.slice(0, 8)}</span>
							</p>
							<ul class="flex flex-col border-t border-border/60">
								{#each ck.failures as f, i (i)}
									<li class="border-b border-border/60">
										<details>
											<summary class="py-2">
												<span class="font-medium">{f.name}</span>
												<span class="text-muted-foreground">
													({f.conclusion.replace('_', ' ')})
												</span>
											</summary>
											<div class="flex flex-col gap-2 pb-3 pl-4">
												{#if f.summary}<p class="whitespace-pre-wrap">{f.summary}</p>{/if}
												{#if f.log}
													<pre
														class="rounded-md bg-muted p-3 font-mono text-xs break-words whitespace-pre-wrap">{f.log}</pre>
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
				</section>
			{/if}
		</div>

		<aside
			aria-label="About the task"
			class="flex min-w-0 flex-[1_1_16rem] flex-col gap-3 lg:sticky lg:top-24 lg:max-w-80"
		>
			<p class={label}>This task</p>
			<dl class="grid grid-cols-[5.75rem_minmax(0,1fr)] gap-x-3 gap-y-2.5 text-[13px] leading-5">
				<dt class="text-muted-foreground">Case</dt>
				<dd class="[overflow-wrap:anywhere]">
					<a href={caseHref} class="text-primary hover:underline">
						{kase.data?.title ?? 'Open the case'}
					</a>
				</dd>
				<dt class="text-muted-foreground">Repository</dt>
				<dd class="[overflow-wrap:anywhere]">
					<a
						href={resolve('/(app)/knowledge/repos/[id]', { id: w.repo.id })}
						class="text-primary hover:underline"
					>
						{w.repo.name}
					</a>{repos.length > 1 ? `, and ${repos.slice(1).join(', ')}` : ''}
				</dd>
				<dt class="text-muted-foreground">Starts from</dt>
				<dd class="font-mono text-xs leading-5 [overflow-wrap:anywhere]">{w.base}</dd>
				<dt class="text-muted-foreground">Opened</dt>
				<dd>{formatDateTime(w.createdAt)}{w.automatic ? ', by Zunft' : ''}</dd>
				{#if finding.data}
					{@const fd = finding.data}
					<dt class="text-muted-foreground">Made from</dt>
					<dd class="flex items-start gap-2">
						<span
							class={cn('mt-1.5 size-2 shrink-0 rounded-full', severityDot[fd.severity])}
							aria-hidden="true"
						></span>
						<span class="min-w-0">
							<a href={findingHref} class="text-primary hover:underline">{fd.title}</a>
							<span class="block text-xs leading-4 text-muted-foreground">
								a {fd.severity} finding, {fd.status === 'new' || fd.status === 'acknowledged'
									? 'still open'
									: fd.status}
							</span>
						</span>
					</dd>
				{/if}
				{#if run}
					<dt class="text-muted-foreground">Latest run</dt>
					<dd>
						<a
							href={resolve('/(app)/guild/runs/[id]', { id: run.id })}
							class="text-primary hover:underline"
						>
							{run.startedAt
								? `Took ${formatDuration(run.startedAt, run.finishedAt)}`
								: 'Not started yet'}
						</a>
						<span class="block text-xs leading-4 text-muted-foreground tabular-nums">
							{run.tokensUsed.toLocaleString('en')} of {run.tokenBudget.toLocaleString('en')} tokens
						</span>
					</dd>
				{/if}
			</dl>
		</aside>
	</div>
{:else if wi.isError}
	<div class="mx-auto max-w-[76rem]">
		<Head title="Task" standing={{ text: "This task doesn't exist.", state: 'failed' }}>
			{#snippet kicker()}
				<BackLink href={resolve('/(app)/work')} label="Back to Work" />
			{/snippet}
		</Head>
	</div>
{:else}
	<div
		class="mx-auto flex max-w-[76rem] flex-col gap-4"
		aria-busy="true"
		aria-label="Loading the task"
	>
		<Skeleton class="h-5 w-32" />
		<Skeleton class="h-10 w-2/3" />
		<Skeleton class="h-14 w-full" />
	</div>
{/if}
