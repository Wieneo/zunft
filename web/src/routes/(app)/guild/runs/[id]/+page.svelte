<script lang="ts">
	import { createQuery, useQueryClient } from '@tanstack/svelte-query';
	import { page } from '$app/state';
	import { resolve } from '$app/paths';
	import type { ResolvedPathname } from '$app/types';
	import { goto } from '$app/navigation';
	import RotateCcw from '@lucide/svelte/icons/rotate-ccw';
	import ChevronRight from '@lucide/svelte/icons/chevron-right';
	import { toast } from 'svelte-sonner';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.js';
	import { Skeleton } from '#lib/components/ui/skeleton/index.js';
	import Head from '#lib/components/Head.svelte';
	import Rail, { type RailStep } from '#lib/components/Rail.svelte';
	import BackLink from '#lib/components/BackLink.svelte';
	import Ago from '#lib/components/Ago.svelte';
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import ReviewView from '#lib/components/runs/ReviewView.svelte';
	import Verdict from '#lib/components/runs/Verdict.svelte';
	import ChangeSetStatus from '#lib/components/runs/ChangeSetStatus.svelte';
	import ChangeSetView from '#lib/components/runs/ChangeSetView.svelte';
	import Transcript from '#lib/components/runs/Transcript.svelte';
	import { api, unwrap, type RunItem } from '#lib/api/client.js';
	import { agentOf } from '#lib/agents.js';
	import { stageColor } from '#lib/cases.js';
	import { outcomeLabels, phaseLabels, runPhase, runTitle } from '#lib/runs.js';
	import { runActive, runEventsQuery, runQuery } from '#lib/queries.js';
	import { formatClock, formatDateTime, formatDuration } from '#lib/format.js';

	// A run's page, built like a case's: the same head, a rail of its three steps, then what it
	// produced and its transcript in one column that scrolls with the page, and what there is to
	// know about the run beside it.
	const id = $derived(page.params.id ?? '');
	const qc = useQueryClient();
	const run = createQuery(() => runQuery(id));
	const active = $derived(runActive(run.data?.status));
	const events = createQuery(() => runEventsQuery(id, active));

	// What Zunft knows of a run: its sandbox started, the agent works, it reported. The agent's
	// own work has no steps; the transcript shows it. A run that didn't succeed stopped in one of
	// the three.
	function steps(r: RunItem): RailStep[] {
		const phase = runPhase(r);
		const ended = !runActive(r.status);
		const ok = r.status === 'succeeded';
		const stopped = ended && !ok ? (!r.startedAt ? 0 : !r.submittedAt ? 1 : 2) : -1;
		const outcome = outcomeLabels[r.status] ?? r.status;
		const color = stageColor(r.role);
		const agentDone = !!r.submittedAt || (ended && !!r.startedAt);
		return [
			{
				id: 'sandbox',
				label: 'Sandbox',
				color,
				state: r.startedAt ? 'done' : stopped === 0 ? 'failed' : 'active',
				words: r.startedAt
					? `started ${formatClock(r.startedAt)}`
					: stopped === 0
						? outcome
						: r.status === 'queued'
							? 'waits for a model slot'
							: 'starting'
			},
			{
				id: 'agent',
				label: `${agentOf(r.role).name} at work`,
				color,
				state:
					stopped === 1
						? 'failed'
						: agentDone
							? 'done'
							: phase === 'working'
								? 'active'
								: 'pending',
				words:
					stopped === 1
						? outcome
						: agentDone && r.startedAt
							? `for ${formatDuration(r.startedAt, r.submittedAt ?? r.finishedAt)}`
							: phase === 'working' && r.startedAt
								? `for ${formatDuration(r.startedAt, null, now)}`
								: 'not yet'
			},
			{
				id: 'report',
				label: 'Report',
				color,
				state:
					stopped === 2
						? 'failed'
						: ended && ok
							? 'done'
							: phase === 'reporting'
								? 'active'
								: 'pending',
				words:
					stopped === 2
						? outcome
						: ended && ok
							? `saved ${r.finishedAt ? formatClock(r.finishedAt) : ''}`
							: phase === 'reporting'
								? 'Zunft checks and saves it'
								: 'not yet'
			}
		];
	}

	// Where the run stands, in a few words, and the state that colours them.
	function standing(r: RunItem): { text: string; state?: string } {
		if (active) {
			const phase = runPhase(r);
			return {
				text: `${phaseLabels[phase]}${r.startedAt ? ` · ${elapsed(r)}` : ''}`,
				state: 'active'
			};
		}
		const took = r.startedAt ? ` · took ${formatDuration(r.startedAt, r.finishedAt)}` : '';
		if (r.status === 'succeeded') return { text: `Done${took}`, state: 'done' };
		if (r.status === 'cancelled') return { text: `Stopped${took}` };
		return {
			text: `${r.status === 'timed_out' ? 'Ran out of time' : 'Failed'}${took}`,
			state: 'failed'
		};
	}

	// How long the run has worked, against its time limit.
	function elapsed(r: RunItem) {
		if (!r.startedAt) return '';
		return `${formatDuration(r.startedAt, null, now)} of ${limitText(r)}`;
	}

	// The run's time limit, and the time added for its model calls' waiting (D84).
	function limitText(r: RunItem) {
		const limit = Math.round(r.timeLimitSeconds / 60);
		if (!r.startedAt) return `${limit} min`;
		const total = (new Date(r.deadline).getTime() - new Date(r.startedAt).getTime()) / 60_000;
		const waited = Math.round(total - limit);
		return waited > 0 ? `${limit} min + ${waited} min waiting for the model` : `${limit} min`;
	}

	// While the run is active, its duration counts up.
	let now = $state(Date.now());
	$effect(() => {
		if (!active) return;
		const t = setInterval(() => (now = Date.now()), 1000);
		return () => clearInterval(t);
	});

	// Starting an ended run's work again: the new run's page when it started at once, else a note
	// on what happens next (an audit waits for a slot, a review is planned first).
	let retrying = $state(false);
	async function retry() {
		retrying = true;
		try {
			const res = await unwrap(api.POST('/api/runs/{id}/retry', { params: { path: { id } } }));
			void qc.invalidateQueries({ queryKey: ['runs'] });
			if (res.runId) {
				await goto(resolve('/(app)/guild/runs/[id]', { id: res.runId }));
				toast.success('Started again.');
			} else {
				toast.success(res.note);
			}
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		} finally {
			retrying = false;
		}
	}

	async function cancel() {
		try {
			await unwrap(api.POST('/api/runs/{id}/cancel', { params: { path: { id } } }));
			void qc.invalidateQueries({ queryKey: ['run', id] });
			toast.success('Run stopped.');
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		}
	}

	// The run's case, at the task or the review it is a run of: those are sections of the case's
	// page.
	const caseHref = (r: RunItem) =>
		`${resolve('/(app)/work/cases/[id]', { id: r.caseId ?? '' })}${
			r.workItemId
				? `#task-${r.workItemId}`
				: r.reviewRequestId
					? `#review-${r.reviewRequestId}`
					: ''
		}` as ResolvedPathname;
	const fold =
		'flex w-fit list-none items-center gap-1.5 text-[13px] font-medium text-primary hover:underline [&::-webkit-details-marker]:hidden';
</script>

<svelte:head><title>{run.data ? runTitle(run.data) : 'Run'} · Zunft</title></svelte:head>

{#if run.data}
	{@const r = run.data}
	{@const agent = agentOf(r.role)}
	<div class="mx-auto max-w-[76rem]">
		<Head title={runTitle(r)} standing={standing(r)}>
			{#snippet kicker()}
				<BackLink href={resolve('/(app)/guild/runs')} label="Back to Runs" />
			{/snippet}
			{#snippet meta()}
				A run of the {agent.name} in {r.repo}{r.task ? ` · ${r.task}` : ''} ·
				{#if r.startedAt}started <Ago at={r.startedAt} />{:else}not started yet{/if}
			{/snippet}
			{#snippet actions()}
				<!-- What the run works for: its case, at the task or the review it is a run of. A run
				about a repository alone (an audit, a summary, a compaction) has no case; its repository
				is beside the transcript. -->
				{#if r.caseId}
					<a href={caseHref(r)} class={buttonVariants({ variant: 'outline', size: 'sm' })}>
						The case
					</a>
				{/if}
				{#if active}
					<Button
						variant="outline"
						size="sm"
						class="border-destructive/40 text-destructive"
						onclick={cancel}
					>
						Stop the run
					</Button>
				{:else if r.status !== 'succeeded'}
					<Button size="sm" disabled={retrying} onclick={retry}>
						<RotateCcw />
						Start again
					</Button>
				{/if}
			{/snippet}
		</Head>
	</div>

	<div class="bleed-x mt-5 border-b">
		<div class="mx-auto max-w-[76rem]"><Rail steps={steps(r)} label="Where the run stands" /></div>
	</div>

	<div class="mx-auto flex max-w-[76rem] flex-wrap items-start gap-x-14 gap-y-8 pt-8">
		<div class="flex min-w-0 flex-[999_1_40rem] flex-col gap-8">
			{#if r.error}
				<p class="text-sm leading-6 [overflow-wrap:anywhere] whitespace-pre-wrap text-destructive">
					{r.error}
				</p>
			{/if}
			<!-- What the run handed in, in short. The whole of it is in its case; here it opens on
			request, since an earlier try's change is shown nowhere else. -->
			{#if r.review}
				<section class="flex flex-col gap-2">
					<div class="flex flex-wrap items-center gap-3">
						<h2 class="text-lg leading-7 font-bold">Result</h2>
						<Verdict verdict={r.review.verdict} />
						<span class="text-[13px] text-muted-foreground">
							{r.review.comments.length}
							{r.review.comments.length === 1 ? 'comment' : 'comments'}
						</span>
					</div>
					<p class="max-w-[46rem] text-sm leading-6 whitespace-pre-wrap">{r.review.summary}</p>
					<details class="group/result">
						<summary class={fold}>
							<ChevronRight class="size-3.5 transition-transform group-open/result:rotate-90" />
							The whole review
						</summary>
						<div class="pt-4"><ReviewView review={r.review} /></div>
					</details>
				</section>
			{:else if r.changeSet}
				{@const files = [
					...r.changeSet.files,
					...(r.changeSet.repos ?? []).flatMap((p) => p.files)
				]}
				<section class="flex flex-col gap-2">
					<div class="flex flex-wrap items-center gap-3">
						<h2 class="text-lg leading-7 font-bold">Result</h2>
						<ChangeSetStatus status={r.changeSet.status} waits={!r.changeSet.qa} />
						{#if files.length}
							<span class="font-mono text-xs">
								<span class="text-success">+{files.reduce((n, f) => n + f.added, 0)}</span>
								<span class="text-destructive">−{files.reduce((n, f) => n + f.deleted, 0)}</span>
								<span class="font-sans text-[13px] text-muted-foreground">
									in {files.length}
									{files.length === 1 ? 'file' : 'files'}
								</span>
							</span>
						{/if}
					</div>
					<p class="max-w-[46rem] text-sm leading-6 whitespace-pre-wrap">
						{r.changeSet.question || r.changeSet.summary}
					</p>
					<details class="group/result">
						<summary class={fold}>
							<ChevronRight class="size-3.5 transition-transform group-open/result:rotate-90" />
							This run's change, with its checks and diff
						</summary>
						<div class="pt-4"><ChangeSetView cs={r.changeSet} summary={false} /></div>
					</details>
				</section>
			{/if}
			<Transcript events={events.data ?? []} {active} pending={events.isPending} />
		</div>

		<aside
			aria-label="About the run"
			class="flex min-w-0 flex-[1_1_16rem] flex-col gap-3 lg:sticky lg:top-24 lg:max-w-80"
		>
			<p
				class="text-[11px] leading-[14px] font-semibold tracking-[0.08em] text-muted-foreground uppercase"
			>
				This run
			</p>
			<dl class="grid grid-cols-[5.75rem_minmax(0,1fr)] gap-x-3 gap-y-2.5 text-[13px] leading-5">
				<dt class="text-muted-foreground">Agent</dt>
				<dd class="flex items-center gap-2">
					<AgentBadge role={r.role} size="sm" class="size-5 rounded-md [&_svg]:size-3" />
					{agent.name}
				</dd>
				<dt class="text-muted-foreground">Repository</dt>
				<dd class="[overflow-wrap:anywhere]">
					<a
						href={resolve('/(app)/knowledge/repos/[id]', { id: r.repoId })}
						class="text-primary hover:underline"
					>
						{r.repo}
					</a>
				</dd>
				<dt class="text-muted-foreground">Started</dt>
				<dd>{r.startedAt ? formatDateTime(r.startedAt) : 'not yet'}</dd>
				<dt class="text-muted-foreground">Took</dt>
				<dd>{r.startedAt ? formatDuration(r.startedAt, r.finishedAt, now) : '–'}</dd>
				<dt class="text-muted-foreground">Time limit</dt>
				<dd>{limitText(r)}{active ? `, until ${formatDateTime(r.deadline)}` : ''}</dd>
				<dt class="text-muted-foreground">Runs on</dt>
				<dd>{r.harness}, {r.backend} backend</dd>
				<dt class="text-muted-foreground">Tokens</dt>
				<dd class="flex flex-col gap-1.5">
					<span class="tabular-nums">
						{r.tokensUsed.toLocaleString('en')} of {r.tokenBudget.toLocaleString('en')}
					</span>
					<span class="h-1.5 overflow-hidden rounded-full bg-muted" aria-hidden="true">
						<span
							class="block h-full rounded-full bg-primary"
							style:width="{Math.min(100, (r.tokensUsed / r.tokenBudget) * 100)}%"
						></span>
					</span>
				</dd>
			</dl>
			{#if r.reads?.length}
				<div class="flex flex-col gap-1.5 border-t pt-3 text-[13px] leading-5">
					<span class="text-muted-foreground">May also read</span>
					<ul class="flex flex-col gap-1.5">
						{#each r.reads as x (x.id)}
							<li>
								<a
									href={resolve('/(app)/knowledge/repos/[id]', { id: x.id })}
									class="text-primary hover:underline"
								>
									{x.name}
								</a>
								<span class="block text-xs leading-4 text-muted-foreground">{x.relation}</span>
							</li>
						{/each}
					</ul>
					<span class="text-xs leading-4 text-muted-foreground">
						Fixed when the run started; each fetch is in the transcript and the audit log.
					</span>
				</div>
			{/if}
		</aside>
	</div>
{:else if run.isError}
	<div class="mx-auto max-w-[76rem]">
		<Head title="Run" standing={{ text: "This run doesn't exist.", state: 'failed' }}>
			{#snippet kicker()}
				<BackLink href={resolve('/(app)/guild/runs')} label="Back to Runs" />
			{/snippet}
		</Head>
	</div>
{:else}
	<div
		class="mx-auto flex max-w-[76rem] flex-col gap-4"
		aria-busy="true"
		aria-label="Loading the run"
	>
		<Skeleton class="h-5 w-32" />
		<Skeleton class="h-10 w-2/3" />
		<Skeleton class="h-14 w-full" />
	</div>
{/if}
