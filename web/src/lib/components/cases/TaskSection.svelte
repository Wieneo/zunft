<script lang="ts">
	import { createQuery, useQueryClient } from '@tanstack/svelte-query';
	import { toast } from 'svelte-sonner';
	import ChevronRight from '@lucide/svelte/icons/chevron-right';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Skeleton } from '#lib/components/ui/skeleton/index.js';
	import Ask from '#lib/components/Ask.svelte';
	import RunsList from '#lib/components/RunsList.svelte';
	import OutboxDecision from '#lib/components/OutboxDecision.svelte';
	import StateIcon from '#lib/components/cases/StateIcon.svelte';
	import PullRequestBlock from '#lib/components/cases/PullRequestBlock.svelte';
	import ChangeSetStatus from '#lib/components/runs/ChangeSetStatus.svelte';
	import ChangeSetView from '#lib/components/runs/ChangeSetView.svelte';
	import { api, unwrap, type CaseGate, type CaseTicket } from '#lib/api/client.js';
	import { changeSetQuery, runActive } from '#lib/queries.js';
	import { cn } from '#lib/utils.js';

	// One task of a case, on the case's page: a task has no page of its own. Its line says what
	// it is and where it stands; opened, it shows what was asked, every run on it, its change and
	// its pull request. The change is folded, and fetched with its diff only when opened: a change
	// that waits for an ack is shown by that decision, further down the page.
	let {
		t,
		gates,
		open: initial = false
	}: { t: CaseTicket; gates: CaseGate[]; open?: boolean } = $props();

	const qc = useQueryClient();
	// svelte-ignore state_referenced_locally
	let open = $state(initial);
	let showChange = $state(false);
	let busy = $state(false);

	const run = $derived(t.latestRun ?? null);
	const active = $derived(runActive(run?.status));
	// The task's latest change set, once its latest run handed one in.
	const cs = $derived(t.changeSet && t.changeSet.runId === run?.id ? t.changeSet : null);
	const files = $derived([...(cs?.files ?? []), ...(cs?.repos ?? []).flatMap((p) => p.files)]);
	const added = $derived(files.reduce((n, f) => n + f.added, 0));
	const deleted = $derived(files.reduce((n, f) => n + f.deleted, 0));
	const repos = $derived([t.repo.name, ...(cs?.repos ?? []).map((p) => p.repo)]);
	const mine = $derived(gates.filter((g) => g.ticketId === t.id));
	const pushWaits = $derived(mine.some((g) => g.kind === 'ack' || g.kind === 'fix'));
	const asks = $derived(mine.some((g) => g.kind === 'question'));
	const full = createQuery(() => ({
		...changeSetQuery(cs?.id ?? ''),
		enabled: !!cs && showChange && !pushWaits
	}));
	const pulls = $derived(
		t.pullRequests?.length ? t.pullRequests : t.pullRequest ? [t.pullRequest] : []
	);

	async function start() {
		busy = true;
		try {
			await unwrap(api.POST('/api/work-items/{id}/run', { params: { path: { id: t.id } } }));
			for (const key of ['case', 'cases', 'runs']) void qc.invalidateQueries({ queryKey: [key] });
			toast.success('The Engineer has started.');
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		} finally {
			busy = false;
		}
	}

	const tone: Record<string, string> = {
		you: 'font-semibold text-warning',
		failed: 'text-destructive',
		active: 'text-primary',
		done: 'text-success'
	};
	const label =
		'text-[11px] leading-[14px] font-semibold tracking-[0.08em] text-muted-foreground uppercase';
</script>

<details id="task-{t.id}" class="group/task scroll-mt-40 border-b border-border/60" bind:open>
	<summary
		class="-mx-2 flex list-none flex-wrap items-center gap-x-3 gap-y-0.5 rounded-md px-2 py-2.5 transition-colors hover:bg-muted [&::-webkit-details-marker]:hidden"
	>
		<ChevronRight
			class="size-4 shrink-0 text-muted-foreground transition-transform group-open/task:rotate-90"
		/>
		<span class="min-w-0 flex-[1_1_14rem] text-sm leading-5 font-medium">{t.title}</span>
		<span
			class="max-w-52 truncate font-mono text-xs text-muted-foreground"
			title={repos.join(', ')}
		>
			{repos.join(', ')}
		</span>
		{#if files.length}
			<span class="inline-flex gap-1.5 font-mono text-xs">
				<span class="text-success">+{added}</span>
				<span class="text-destructive">−{deleted}</span>
			</span>
		{/if}
		<span class={cn('flex items-center gap-1.5 text-[13px] leading-5', tone[t.state])}>
			<StateIcon state={t.state} />{t.status}
		</span>
	</summary>

	<div class="flex flex-col gap-5 pt-1 pb-6 pl-7">
		{#if t.description}<Ask text={t.description} />{/if}

		{#if !active && run && !cs && t.state === 'failed' && !t.runs?.length}
			<p class="text-sm leading-6 [overflow-wrap:anywhere] text-destructive">
				The run ended without a result{run.error ? `: ${run.error}` : '.'}
			</p>
		{/if}

		{#if t.runs?.length}
			<section class="flex flex-col gap-1.5">
				<h3 class={label}>Runs · {t.runs.length}</h3>
				<RunsList runs={t.runs} />
			</section>
		{:else if !run}
			<p class="text-sm leading-6 text-muted-foreground">
				The Engineer hasn't worked on this task yet.
			</p>
		{/if}

		{#if cs}
			<section class="flex flex-col gap-2">
				<h3 class={cn(label, 'flex flex-wrap items-center gap-2')}>
					The change
					{#if t.outbox?.status === 'done' && t.outbox.changeSetId === cs.id}
						<span class="font-medium tracking-normal text-success normal-case">pushed</span>
					{:else}
						<span class="tracking-normal normal-case">
							<ChangeSetStatus status={cs.status} waits={!cs.qa} />
						</span>
					{/if}
				</h3>
				{#if t.outbox && t.outbox.status !== 'pending' && t.outbox.changeSetId === cs.id}
					<OutboxDecision item={t.outbox} changeSet={cs} plain class="border-y py-2.5" />
				{/if}
				{#if pushWaits}
					<p class="text-sm leading-6 text-muted-foreground">
						It waits for your ack: the decision further down shows it with its diff.
					</p>
				{:else}
					<p class="max-w-[46rem] text-sm leading-6 whitespace-pre-wrap">{cs.summary}</p>
					<details bind:open={showChange} class="group/change">
						<summary
							class="flex w-fit list-none items-center gap-1.5 text-[13px] font-medium text-primary hover:underline [&::-webkit-details-marker]:hidden"
						>
							<ChevronRight class="size-3.5 transition-transform group-open/change:rotate-90" />
							{showChange ? 'Hide' : 'Show'} the checks, QA's review and the diff
							{#if files.length}
								<span class="font-normal text-muted-foreground">
									· {files.length}
									{files.length === 1 ? 'file' : 'files'}
								</span>
							{/if}
						</summary>
						<div class="pt-4">
							{#if full.data}
								<ChangeSetView cs={full.data} asked={!asks} summary={false} />
							{:else if full.isError}
								<p class="text-sm text-destructive">{full.error.message}</p>
							{:else}
								<Skeleton class="h-32 w-full" />
							{/if}
						</div>
					</details>
				{/if}
			</section>
		{:else if active}
			<p class="text-sm leading-6 text-muted-foreground">
				The Engineer is working on the task. This page updates by itself; the run shows each step.
			</p>
		{/if}

		{#each pulls as pr (pr.id)}
			<section class="flex flex-col gap-1.5">
				<h3 class={label}>Pull request</h3>
				<PullRequestBlock {pr} />
			</section>
		{/each}

		<div class="flex flex-wrap items-center gap-x-3 gap-y-1 text-[13px] leading-5">
			<Button size="sm" variant="outline" disabled={busy || active} onclick={start}>
				{run ? 'Run the Engineer again' : 'Start the Engineer'}
			</Button>
			<span class="text-muted-foreground">
				From <span class="font-mono text-xs">{t.base}</span> in {t.repo.name}{t.automatic
					? '; Zunft made this task on its own'
					: ''}.
			</span>
		</div>
	</div>
</details>
