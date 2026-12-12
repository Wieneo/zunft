<script lang="ts">
	import { createQuery, useQueryClient } from '@tanstack/svelte-query';
	import { page } from '$app/state';
	import { resolve } from '$app/paths';
	import { toast } from 'svelte-sonner';
	import LoaderCircle from '@lucide/svelte/icons/loader-circle';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.js';
	import { Skeleton } from '#lib/components/ui/skeleton/index.js';
	import Head from '#lib/components/Head.svelte';
	import Rail from '#lib/components/Rail.svelte';
	import BackLink from '#lib/components/BackLink.svelte';
	import Ago from '#lib/components/Ago.svelte';
	import Ask from '#lib/components/Ask.svelte';
	import GateDetail from '#lib/components/cases/GateDetail.svelte';
	import ReviewView from '#lib/components/runs/ReviewView.svelte';
	import ReviewSplit from '#lib/components/runs/ReviewSplit.svelte';
	import { api, unwrap } from '#lib/api/client.js';
	import { gateLabels, itemSteps, reviewSteps } from '#lib/cases.js';
	import { reviewState } from '#lib/work.js';
	import { cn } from '#lib/utils.js';
	import { caseQuery, reviewMode, reviewRequestQuery, runActive } from '#lib/queries.js';
	import { formatDateTime, formatDuration } from '#lib/format.js';

	// A review's page, built like its case's: the same head, a rail of the review's own steps
	// when it has more than one (QA reviews, then the review is posted on the pull request), then
	// what waits for a person and the review in one column that scrolls with the page, and what
	// there is to know about it beside. A review to post is the same block as in Work and on the
	// case.
	const id = $derived(page.params.id ?? '');
	const qc = useQueryClient();
	const rr = createQuery(() => reviewRequestQuery(id));
	const run = $derived(rr.data?.latestRun ?? null);
	const mode = $derived(reviewMode(rr.data));
	// The review's case says where the review stands, in the words Work uses, and what it waits for.
	const kase = createQuery(() => ({
		...caseQuery(rr.data?.caseId ?? ''),
		enabled: !!rr.data?.caseId
	}));
	const mine = $derived(kase.data?.reviews.find((r) => r.id === id));
	const gates = $derived((kase.data?.gates ?? []).filter((g) => g.reviewId === id));
	// A review that waits to be posted is shown by that decision; then it isn't shown a second time.
	const postWaits = $derived(gates.some((g) => g.kind === 'post'));
	let busy = $state(false);

	async function again() {
		busy = true;
		try {
			await unwrap(api.POST('/api/review-requests/{id}/review', { params: { path: { id } } }));
			void qc.invalidateQueries({ queryKey: ['review-request', id] });
			void qc.invalidateQueries({ queryKey: ['runs'] });
			void qc.invalidateQueries({ queryKey: ['case'] });
			toast.success('Review requested again.');
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		} finally {
			busy = false;
		}
	}

	// Where the review stands: its case's words; until the case is here, what the review says.
	const tones = { attention: 'you', live: 'active', bad: 'failed', good: 'done', quiet: '' };
	const standing = $derived.by(() => {
		if (mine) return { text: mine.status, state: mine.state };
		if (!rr.data) return undefined;
		const st = reviewState(rr.data);
		return { text: st.label, state: tones[st.tone] };
	});
	const label =
		'text-[11px] leading-[14px] font-semibold tracking-[0.08em] text-muted-foreground uppercase';
	const h2 = 'text-lg leading-7 font-bold';
</script>

<svelte:head><title>{rr.data ? `Review: ${rr.data.title}` : 'Review'} · Zunft</title></svelte:head>

{#if rr.data}
	{@const r = rr.data}
	{@const caseHref = resolve('/(app)/work/cases/[id]', { id: r.caseId })}
	<div class="mx-auto max-w-[76rem]">
		<Head title={r.title} {standing}>
			{#snippet kicker()}
				<BackLink href={caseHref} label="Back to the case" />
			{/snippet}
			{#snippet meta()}
				A review by QA in {r.repo.name} ·
				<span class="font-mono text-xs">{r.base} → {r.head}</span>
				· requested <Ago at={r.createdAt} />
			{/snippet}
			{#snippet actions()}
				<a href={caseHref} class={buttonVariants({ variant: 'outline', size: 'sm' })}>The case</a>
				{#if run && mode === 'run'}
					<a
						href={resolve('/(app)/guild/runs/[id]', { id: run.id })}
						class={buttonVariants({ variant: 'outline', size: 'sm' })}
					>
						The run
					</a>
				{/if}
				{#if mode === 'run'}
					<Button
						size="sm"
						variant="outline"
						disabled={busy || runActive(run?.status)}
						onclick={again}
					>
						Review again
					</Button>
				{/if}
			{/snippet}
		</Head>
	</div>

	<!-- A review nobody posts has one step, which the line under the title already says. -->
	<div class="bleed-x mt-5 border-b">
		{#if mine && r.pullRequest}
			<div class="mx-auto max-w-[76rem]">
				<Rail steps={itemSteps(mine, reviewSteps)} label="Where the review stands" />
			</div>
		{/if}
	</div>

	<div class="mx-auto flex max-w-[76rem] flex-wrap items-start gap-x-14 gap-y-8 pt-8">
		<div class="flex min-w-0 flex-[999_1_40rem] flex-col gap-8">
			{#if r.description}<Ask text={r.description} label="What was asked" />{/if}

			{#if r.review?.uncovered.length && (mode !== 'split' || r.review.splitId === r.split?.id)}
				<div class="border-l-2 border-warning pl-4 text-sm leading-6">
					<p class="font-medium">
						{r.review.uncovered.length}
						{r.review.uncovered.length === 1
							? 'file was not reviewed: the runs of its part'
							: 'files were not reviewed: the runs of their part'} failed twice.
					</p>
					<p class="font-mono text-xs leading-5 break-all text-muted-foreground">
						{r.review.uncovered.join(', ')}
					</p>
				</div>
			{/if}

			{#if kase.isPending}
				<div class="flex flex-col gap-3" aria-busy="true" aria-label="Loading the review">
					<Skeleton class="h-6 w-40" />
					<Skeleton class="h-32 w-full" />
				</div>
			{:else}
				{#each gates as g (g.id)}
					<section aria-label={gateLabels[g.kind]} class="flex flex-col">
						<h2 class={cn(h2, 'text-warning')}>{gateLabels[g.kind]}</h2>
						<GateDetail gate={g} caseId={r.caseId} keys={gates.length === 1} />
					</section>
				{/each}

				{#if !postWaits}
					<section class="flex flex-col gap-3">
						<h2 class={h2}>The review</h2>
						{#if mode === 'planning'}
							<p class="flex items-center gap-2 text-sm leading-6 text-muted-foreground">
								<LoaderCircle class="size-4 animate-spin" aria-hidden="true" />
								Planning the review: the worker counts the change to decide between one QA run and a review
								in parts.
							</p>
						{:else if r.review && (mode !== 'split' || r.review.splitId === r.split?.id)}
							<ReviewView review={r.review} />
						{:else if mode === 'split' && r.split?.status === 'running'}
							<p class="text-sm leading-6 text-muted-foreground">
								The change is too large for one QA run, so it is reviewed in parts. The review
								appears here once the final run has merged them.
							</p>
						{:else if mode === 'split'}
							<p class="text-sm leading-6 [overflow-wrap:anywhere] text-destructive">
								No review{r.split?.error ? `: ${r.split.error}` : '.'}
							</p>
						{:else if run && runActive(run.status)}
							<p class="text-sm leading-6 text-muted-foreground">
								QA is reviewing the change. This page updates by itself; the run shows each step.
							</p>
						{:else if run}
							<p class="text-sm leading-6 [overflow-wrap:anywhere] text-destructive">
								The run ended without a review{run.error ? `: ${run.error}` : '.'}
							</p>
						{:else}
							<p class="text-sm leading-6 text-muted-foreground">QA hasn't started on it yet.</p>
						{/if}
					</section>
				{/if}
			{/if}

			{#if mode === 'split' && r.split}
				<ReviewSplit item={r.split} requestId={r.id} onAgain={again} {busy} />
			{/if}
		</div>

		<aside
			aria-label="About the review"
			class="flex min-w-0 flex-[1_1_16rem] flex-col gap-3 lg:sticky lg:top-24 lg:max-w-80"
		>
			<p class={label}>This review</p>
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
						href={resolve('/(app)/knowledge/repos/[id]', { id: r.repo.id })}
						class="text-primary hover:underline"
					>
						{r.repo.name}
					</a>
				</dd>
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
				<dd class="font-mono text-xs leading-5 [overflow-wrap:anywhere]">{r.base}</dd>
				<dt class="text-muted-foreground">Head</dt>
				<dd class="font-mono text-xs leading-5 [overflow-wrap:anywhere]">{r.head}</dd>
				<dt class="text-muted-foreground">Requested</dt>
				<dd>{formatDateTime(r.createdAt)}</dd>
				{#if run && mode === 'run'}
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
{:else if rr.isError}
	<div class="mx-auto max-w-[76rem]">
		<Head title="Review" standing={{ text: "This review doesn't exist.", state: 'failed' }}>
			{#snippet kicker()}
				<BackLink href={resolve('/(app)/work')} label="Back to Work" />
			{/snippet}
		</Head>
	</div>
{:else}
	<div
		class="mx-auto flex max-w-[76rem] flex-col gap-4"
		aria-busy="true"
		aria-label="Loading the review"
	>
		<Skeleton class="h-5 w-32" />
		<Skeleton class="h-10 w-2/3" />
		<Skeleton class="h-14 w-full" />
	</div>
{/if}
