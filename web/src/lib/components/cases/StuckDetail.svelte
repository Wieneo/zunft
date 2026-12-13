<script lang="ts">
	import { useQueryClient } from '@tanstack/svelte-query';
	import { resolve } from '$app/paths';
	import { toast } from 'svelte-sonner';
	import { Button } from '#lib/components/ui/button/index.js';
	import DecisionBar from '#lib/components/DecisionBar.svelte';
	import DesignView from '#lib/components/cases/DesignView.svelte';
	import { api, unwrap, type Case, type OutboxItem } from '#lib/api/client.js';
	import { ackOutbox } from '#lib/outbox.js';

	// A case a failed run left behind: what failed and why, with the way on from here on the bar
	// below. Starting the run again is one press; adding a task or closing the case is on the
	// case's own page.
	let { c }: { c: Case } = $props();

	const qc = useQueryClient();
	let busy = $state(false);
	async function act(fn: () => Promise<unknown>, done: string) {
		busy = true;
		try {
			await fn();
			for (const key of [['cases'], ['case', c.id], ['runs']]) {
				void qc.invalidateQueries({ queryKey: key });
			}
			toast.success(done);
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		} finally {
			busy = false;
		}
	}
	const rerun = (ticket: string) =>
		act(
			() => unwrap(api.POST('/api/work-items/{id}/run', { params: { path: { id: ticket } } })),
			'The Engineer has started.'
		);
	const reviewAgain = (review: string) =>
		act(
			() =>
				unwrap(api.POST('/api/review-requests/{id}/review', { params: { path: { id: review } } })),
			'QA reviews it again.'
		);

	// A push that failed is acked again; the run that made the change is not at fault.
	async function pushAgain(item: OutboxItem) {
		busy = true;
		await ackOutbox(qc, item);
		void qc.invalidateQueries({ queryKey: ['cases'] });
		busy = false;
	}

	const tickets = $derived(c.tickets.filter((t) => t.state === 'failed'));
	const pushFailed = (t: (typeof tickets)[number]) => t.outbox?.status === 'failed';
	const reviews = $derived(c.reviews.filter((r) => r.state === 'failed'));
	const design = $derived(c.design?.status === 'failed' ? c.design : null);
	const caseHref = $derived(resolve('/(app)/work/cases/[id]', { id: c.id }));
	const label = 'text-xs leading-4 font-semibold text-muted-foreground';
</script>

<div class="flex flex-1 flex-col gap-5 px-(--pad,0px) pt-1 text-sm">
	{#if design}
		<DesignView {design} />
		{#if design.latestRun}
			<a
				href={resolve('/(app)/guild/runs/[id]', { id: design.latestRun.id })}
				class="self-start text-[13px] font-medium text-primary hover:underline"
			>
				The run and its transcript
			</a>
		{/if}
	{/if}

	{#each tickets as t (t.id)}
		<section class="flex flex-col gap-1">
			<h3 class={label}>{pushFailed(t) ? 'The push failed' : "The Engineer's run failed"}</h3>
			<p class="leading-6">
				<a
					href={resolve('/(app)/work/tasks/[id]', { id: t.id })}
					class="font-medium hover:underline"
				>
					{t.title}
				</a>
				<span class="text-muted-foreground">in {t.repo.name}</span>
			</p>
			<p class="leading-6 [overflow-wrap:anywhere] text-destructive">
				{#if pushFailed(t)}
					After {t.outbox.attempts}
					{t.outbox.attempts === 1 ? 'attempt' : 'attempts'}: {t.outbox.error || t.status}
				{:else}
					{t.latestRun?.error || t.status}
				{/if}
			</p>
			{#if t.latestRun && !pushFailed(t)}
				<a
					href={resolve('/(app)/guild/runs/[id]', { id: t.latestRun.id })}
					class="self-start text-[13px] font-medium text-primary hover:underline"
				>
					The run and its transcript
				</a>
			{/if}
		</section>
	{/each}

	{#each reviews as r (r.id)}
		<section class="flex flex-col gap-1">
			<h3 class={label}>QA's review failed</h3>
			<p class="leading-6">
				<a
					href={resolve('/(app)/work/reviews/[id]', { id: r.id })}
					class="font-medium hover:underline"
				>
					{r.title}
				</a>
				<span class="text-muted-foreground">in {r.repo.name}</span>
			</p>
			<p class="leading-6 [overflow-wrap:anywhere] text-destructive">
				{r.latestRun?.error || r.status}
			</p>
			{#if r.latestRun}
				<a
					href={resolve('/(app)/guild/runs/[id]', { id: r.latestRun.id })}
					class="self-start text-[13px] font-medium text-primary hover:underline"
				>
					The run and its transcript
				</a>
			{/if}
		</section>
	{/each}

	{#if !design && !tickets.length && !reviews.length}
		<p class="leading-6 text-destructive">{c.summary}</p>
	{/if}

	<DecisionBar>
		{#snippet note()}
			Nothing moves in this case until someone starts the run again, adds a task or closes the case.
		{/snippet}
		{#if !tickets.length && !reviews.length}
			<!-- Nothing to start again from here: the case's page has the rest. -->
			<Button variant="outline" href={caseHref}>Open the case</Button>
		{/if}
		{#each tickets as t (t.id)}
			{#if pushFailed(t)}
				<Button disabled={busy} onclick={() => pushAgain(t.outbox)}>Push again</Button>
			{:else}
				<Button disabled={busy} onclick={() => rerun(t.id)}>Run the Engineer again</Button>
			{/if}
		{/each}
		{#each reviews as r (r.id)}
			<Button disabled={busy} onclick={() => reviewAgain(r.id)}>Review again</Button>
		{/each}
	</DecisionBar>
</div>
