<script lang="ts">
	import { createQuery, useQueryClient } from '@tanstack/svelte-query';
	import { page } from '$app/state';
	import { resolve } from '$app/paths';
	import { goto } from '$app/navigation';
	import RotateCcw from '@lucide/svelte/icons/rotate-ccw';
	import { toast } from 'svelte-sonner';
	import * as Card from '#lib/components/ui/card/index.js';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.js';
	import PageHeader from '#lib/components/PageHeader.svelte';
	import RunStatus from '#lib/components/runs/RunStatus.svelte';
	import ReviewView from '#lib/components/runs/ReviewView.svelte';
	import ChangeSetStatus from '#lib/components/runs/ChangeSetStatus.svelte';
	import ChangeSetView from '#lib/components/runs/ChangeSetView.svelte';
	import Transcript from '#lib/components/runs/Transcript.svelte';
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import { api, unwrap, type RunItem } from '#lib/api/client.js';
	import { agentOf } from '#lib/agents.js';
	import { phaseLabels, runPhase, runTitle } from '#lib/runs.js';
	import { cn } from '#lib/utils.js';
	import { runActive, runEventsQuery, runQuery } from '#lib/queries.js';
	import { formatClock, formatDateTime, formatDuration } from '#lib/format.js';

	const id = $derived(page.params.id ?? '');
	const qc = useQueryClient();
	const run = createQuery(() => runQuery(id));
	const active = $derived(runActive(run.data?.status));
	const events = createQuery(() => runEventsQuery(id, active));

	// What Zunft knows of a run: its sandbox started, the agent works, it reported. The agent's
	// own work has no phases; the transcript shows it.
	function steps(r: RunItem) {
		const phase = runPhase(r);
		const ended = !runActive(r.status);
		const at = (iso?: string | null) => (iso ? ` · ${formatClock(iso)}` : '');
		return [
			{
				label:
					r.status === 'queued' ? 'Waits for a model slot' : `Sandbox started${at(r.startedAt)}`,
				state: r.startedAt ? 'done' : phase === 'starting' || phase === 'queued' ? 'now' : 'todo'
			},
			{
				label: 'Agent at work',
				state:
					r.submittedAt || (ended && r.startedAt) ? 'done' : phase === 'working' ? 'now' : 'todo'
			},
			{
				label: ended
					? `${r.status === 'succeeded' ? 'Reported' : 'Ended'}${at(r.finishedAt)}`
					: 'Report: Zunft checks and saves it',
				state: ended ? 'done' : phase === 'reporting' ? 'now' : 'todo'
			}
		];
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
</script>

{#if run.data}
	{@const r = run.data}
	{@const phase = runPhase(r)}
	<PageHeader band title={runTitle(r)} description={r.task || undefined}>
		{#snippet crumbs()}
			<a href={resolve('/(app)/guild')} class="text-primary hover:underline">Guild</a> /
			<a href={resolve('/(app)/guild/runs')} class="text-primary hover:underline">Runs</a>
		{/snippet}
		{#snippet lead()}<AgentBadge role={r.role} size="lg" />{/snippet}
		{#snippet meta()}
			<span class="font-semibold">{agentOf(r.role).name}</span>
			<span class="text-muted-foreground">· {r.repo}</span>
			{#if active}
				<span
					class="ml-1 flex items-center gap-2 rounded-full bg-background px-3 py-1 font-semibold text-success"
				>
					<span class="size-2 live-dot rounded-full bg-success"></span>
					{phaseLabels[phase]}{r.startedAt ? ` · ${elapsed(r)}` : ''}
				</span>
			{:else}
				<RunStatus status={r.status} />
			{/if}
		{/snippet}
		{#snippet actions()}
			{#if r.reviewRequestId}
				<a
					href={resolve('/(app)/work/reviews/[id]', { id: r.reviewRequestId })}
					class={buttonVariants({ variant: 'outline' })}
				>
					The review
				</a>
			{/if}
			{#if r.workItemId}
				<a
					href={resolve('/(app)/work/tasks/[id]', { id: r.workItemId })}
					class={buttonVariants({ variant: 'outline' })}
				>
					The task
				</a>
			{/if}
			{#if active}
				<Button variant="outline" class="border-destructive/40 text-destructive" onclick={cancel}>
					Stop run
				</Button>
			{:else if r.status !== 'succeeded'}
				<Button disabled={retrying} onclick={retry}>
					<RotateCcw />
					Start again
				</Button>
			{/if}
		{/snippet}
	</PageHeader>

	<ol aria-label="Where the run stands" class="mb-7 grid grid-cols-3 gap-2">
		{#each steps(r) as st (st.label)}
			<li class="flex min-w-0 flex-col gap-1.5">
				<span
					class={cn(
						'h-1.5 rounded-full',
						st.state === 'done'
							? agentOf(r.role).bg
							: st.state === 'now'
								? 'bg-primary/40'
								: 'bg-muted'
					)}
				></span>
				<span
					class={cn(
						'text-[13px]',
						st.state === 'now'
							? 'font-semibold'
							: st.state === 'done'
								? ''
								: 'text-muted-foreground'
					)}
				>
					{st.label}
				</span>
			</li>
		{/each}
	</ol>

	<div class="grid gap-5 lg:grid-cols-[minmax(0,1fr)_300px]">
		<Card.Root class="min-w-0 lg:sticky lg:top-24 lg:col-start-2 lg:row-start-1 lg:self-start">
			<Card.Header class="flex flex-row items-center justify-between gap-3">
				<Card.Title>Run</Card.Title>
				<RunStatus status={r.status} />
			</Card.Header>
			<Card.Content class="flex flex-col gap-4 text-sm">
				<dl class="grid grid-cols-[auto_1fr] gap-x-4 gap-y-2">
					<dt class="text-muted-foreground">Repository</dt>
					<dd class="font-mono break-all">{r.repo}</dd>
					<dt class="text-muted-foreground">Started</dt>
					<dd>{r.startedAt ? formatDateTime(r.startedAt) : 'not yet'}</dd>
					<dt class="text-muted-foreground">Took</dt>
					<dd>{r.startedAt ? formatDuration(r.startedAt, r.finishedAt, now) : '–'}</dd>
					<dt class="text-muted-foreground">Time limit</dt>
					<dd>
						{limitText(r)}{active ? `, until ${formatDateTime(r.deadline)}` : ''}
					</dd>
					<dt class="text-muted-foreground">Runs on</dt>
					<dd>{r.harness}, {r.backend} backend</dd>
				</dl>
				{#if r.reads?.length}
					<div class="flex flex-col gap-1.5">
						<span class="text-muted-foreground">May also read</span>
						<ul class="flex flex-col gap-1">
							{#each r.reads as x (x.id)}
								<li class="leading-tight">
									<a
										href={resolve('/(app)/knowledge/repos/[id]', { id: x.id })}
										class="font-mono text-xs text-primary hover:underline"
									>
										{x.name}
									</a>
									<span class="block text-xs text-muted-foreground">{x.relation}</span>
								</li>
							{/each}
						</ul>
						<span class="text-xs text-muted-foreground">
							Fixed when the run started; each fetch is in the transcript and the audit log.
						</span>
					</div>
				{/if}
				<div class="flex flex-col gap-1.5">
					<span class="flex justify-between text-muted-foreground">
						<span>Tokens</span>
						<span class="tabular-nums">
							{r.tokensUsed.toLocaleString('en')} of {r.tokenBudget.toLocaleString('en')}
						</span>
					</span>
					<div class="h-2 overflow-hidden rounded-full bg-muted" aria-hidden="true">
						<div
							class="h-full rounded-full bg-primary"
							style:width="{Math.min(100, (r.tokensUsed / r.tokenBudget) * 100)}%"
						></div>
					</div>
				</div>
				{#if r.error}
					<p
						class="rounded-md border border-destructive/40 p-3 whitespace-pre-wrap text-destructive"
					>
						{r.error}
					</p>
				{/if}
			</Card.Content>
		</Card.Root>

		<div class="flex min-w-0 flex-col gap-5 lg:col-start-1 lg:row-start-1">
			{#if r.review}
				<Card.Root>
					<Card.Header><Card.Title>Result</Card.Title></Card.Header>
					<Card.Content><ReviewView review={r.review} /></Card.Content>
				</Card.Root>
			{:else if r.changeSet}
				<Card.Root>
					<Card.Header class="flex flex-row flex-wrap items-center justify-between gap-3">
						<Card.Title>Result</Card.Title>
						<ChangeSetStatus status={r.changeSet.status} />
					</Card.Header>
					<Card.Content><ChangeSetView cs={r.changeSet} /></Card.Content>
				</Card.Root>
			{/if}
			<Transcript events={events.data ?? []} {active} pending={events.isPending} />
		</div>
	</div>
{:else if run.isError}
	<PageHeader title="Run" description="This run doesn't exist." />
{:else}
	<p class="text-muted-foreground">Loading…</p>
{/if}
