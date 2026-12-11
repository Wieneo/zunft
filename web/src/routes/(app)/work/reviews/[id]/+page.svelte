<script lang="ts">
	import { createQuery, useQueryClient } from '@tanstack/svelte-query';
	import { page } from '$app/state';
	import { resolve } from '$app/paths';
	import { toast } from 'svelte-sonner';
	import * as Card from '#lib/components/ui/card/index.js';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.js';
	import PageHeader from '#lib/components/PageHeader.svelte';
	import RunStatus from '#lib/components/runs/RunStatus.svelte';
	import ReviewView from '#lib/components/runs/ReviewView.svelte';
	import ReviewSplit from '#lib/components/runs/ReviewSplit.svelte';
	import LoaderCircle from '@lucide/svelte/icons/loader-circle';
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import { api, unwrap } from '#lib/api/client.js';
	import { reviewState, toneClass, toneDot } from '#lib/work.js';
	import { cn } from '#lib/utils.js';
	import { reviewMode, reviewRequestQuery, reviewStatus, runActive } from '#lib/queries.js';
	import { formatDateTime, formatDuration } from '#lib/format.js';

	const id = $derived(page.params.id ?? '');
	const qc = useQueryClient();
	const rr = createQuery(() => reviewRequestQuery(id));
	const run = $derived(rr.data?.latestRun ?? null);
	const mode = $derived(reviewMode(rr.data));
	let busy = $state(false);

	async function again() {
		busy = true;
		try {
			await unwrap(api.POST('/api/review-requests/{id}/review', { params: { path: { id } } }));
			void qc.invalidateQueries({ queryKey: ['review-request', id] });
			void qc.invalidateQueries({ queryKey: ['runs'] });
			toast.success('Review requested again.');
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		} finally {
			busy = false;
		}
	}
</script>

{#if rr.data}
	{@const r = rr.data}
	{@const st = reviewState(r)}
	<PageHeader band title={r.title}>
		{#snippet crumbs()}
			<a href={resolve('/(app)/work')} class="text-primary hover:underline">Work</a> /
			<a
				href={resolve('/(app)/work/cases/[id]', { id: r.caseId })}
				class="text-primary hover:underline"
			>
				Case
			</a> / Review
		{/snippet}
		{#snippet lead()}<AgentBadge role="qa" size="lg" />{/snippet}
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
				QA · {r.repo.name} · <span class="font-mono">{r.base} → {r.head}</span>
			</span>
		{/snippet}
	</PageHeader>

	<div class="flex flex-wrap items-start gap-5">
		<div class="flex min-w-0 flex-[999_1_560px] flex-col gap-5">
			<Card.Root>
				<Card.Header class="flex flex-row flex-wrap items-center justify-between gap-3">
					<Card.Title>Review</Card.Title>
					<RunStatus status={reviewStatus(r)} />
				</Card.Header>
				<Card.Content class="flex flex-col gap-4">
					{#if r.review?.uncovered.length && (mode !== 'split' || r.review.splitId === r.split?.id)}
						<div class="rounded-md border border-warning/50 bg-warning/5 px-3 py-2 text-sm">
							<p class="font-medium">
								{r.review.uncovered.length}
								{r.review.uncovered.length === 1 ? 'file was' : 'files were'} not reviewed: the runs of
								their part failed twice.
							</p>
							<p class="mt-1 font-mono text-xs break-all text-muted-foreground">
								{r.review.uncovered.join(', ')}
							</p>
						</div>
					{/if}
					{#if mode === 'planning'}
						<p class="flex items-center gap-2 text-muted-foreground">
							<LoaderCircle class="size-4 animate-spin" aria-hidden="true" />
							Planning the review: the worker counts the change to decide between one QA run and a review
							in parts.
						</p>
					{:else if r.review && (mode !== 'split' || r.review.splitId === r.split?.id)}
						<ReviewView review={r.review} />
					{:else if mode === 'split' && r.split?.status === 'running'}
						<p class="text-muted-foreground">
							The change is too large for one QA run, so it is reviewed in parts. The review appears
							here once the final run has merged them.
						</p>
					{:else if mode === 'split'}
						<p class="text-muted-foreground">
							No review{r.split?.error ? `: ${r.split.error}` : '.'}
						</p>
					{:else if run && runActive(run.status)}
						<p class="text-muted-foreground">
							QA is reviewing the change. This page updates by itself; the run shows each step.
						</p>
					{:else if run}
						<p class="text-muted-foreground">
							The run ended without a review{run.error ? `: ${run.error}` : '.'}
						</p>
					{/if}
				</Card.Content>
			</Card.Root>

			{#if mode === 'split' && r.split}
				<ReviewSplit item={r.split} requestId={r.id} onAgain={again} {busy} />
			{/if}
		</div>

		<div class="flex min-w-0 flex-[1_1_300px] flex-col gap-5">
			<Card.Root>
				<Card.Header><Card.Title>Change</Card.Title></Card.Header>
				<Card.Content>
					<dl class="grid grid-cols-[auto_1fr] gap-x-4 gap-y-2 text-sm">
						<dt class="text-muted-foreground">Repository</dt>
						<dd class="font-mono break-all">{r.repo.name}</dd>
						{#if r.pullRequest}
							<!-- A person's pull request on GitHub (step 5b): QA's review is posted there after an ack. -->
							<dt class="text-muted-foreground">Pull request</dt>
							<dd>
								<a
									href={r.pullRequest.url}
									target="_blank"
									rel="external noopener noreferrer"
									class="text-primary hover:underline"
								>
									#{r.pullRequest.number}
								</a>
								by {r.pullRequest.author}{r.pullRequest.state === 'open'
									? ''
									: `, ${r.pullRequest.state}`}
							</dd>
						{/if}
						<dt class="text-muted-foreground">Base</dt>
						<dd class="font-mono break-all">{r.base}</dd>
						<dt class="text-muted-foreground">Head</dt>
						<dd class="font-mono break-all">{r.head}</dd>
						<dt class="text-muted-foreground">Requested</dt>
						<dd>{formatDateTime(r.createdAt)}</dd>
					</dl>
					{#if r.description}
						<p class="mt-4 text-sm leading-relaxed whitespace-pre-wrap">{r.description}</p>
					{/if}
				</Card.Content>
			</Card.Root>

			{#if run && mode === 'run'}
				<Card.Root>
					<Card.Header><Card.Title>QA run</Card.Title></Card.Header>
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
						<div class="flex flex-wrap gap-2">
							<a
								href={resolve('/(app)/guild/runs/[id]', { id: run.id })}
								class={buttonVariants({ variant: 'outline', size: 'sm' })}
							>
								Open run
							</a>
							<Button
								size="sm"
								variant="outline"
								disabled={busy || runActive(run.status)}
								onclick={again}
							>
								Review again
							</Button>
						</div>
					</Card.Content>
				</Card.Root>
			{/if}
		</div>
	</div>
{:else if rr.isError}
	<PageHeader title="Review" description="This review doesn't exist." />
{:else}
	<p class="text-muted-foreground">Loading…</p>
{/if}
