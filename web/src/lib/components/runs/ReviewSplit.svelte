<script lang="ts">
	import { useQueryClient } from '@tanstack/svelte-query';
	import { resolve } from '$app/paths';
	import { toast } from 'svelte-sonner';
	import LoaderCircle from '@lucide/svelte/icons/loader-circle';
	import * as Card from '#lib/components/ui/card/index.js';
	import { Badge } from '#lib/components/ui/badge/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import Verdict from '#lib/components/runs/Verdict.svelte';
	import { api, unwrap, type ReviewSplit, type ReviewPart } from '#lib/api/client.js';
	import { formatDuration } from '#lib/format.js';
	import { cn } from '#lib/utils.js';

	// The work organizer's case file of a review in parts: the plan, each part's run and result,
	// the synthesis, and the cost so far (work-organizer.md).
	let {
		item,
		requestId,
		onAgain,
		busy = false
	}: { item: ReviewSplit; requestId: string; onAgain: () => void; busy?: boolean } = $props();
	const qc = useQueryClient();
	const parts = $derived(item.tasks.filter((t) => t.kind === 'part'));
	let cancelling = $state(false);

	const n = (v: number) => v.toLocaleString('en');

	async function cancel() {
		cancelling = true;
		try {
			await unwrap(
				api.POST('/api/review-splits/{id}/cancel', { params: { path: { id: item.id } } })
			);
			void qc.invalidateQueries({ queryKey: ['review-request', requestId] });
			toast.success('Review in parts cancelled.');
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		} finally {
			cancelling = false;
		}
	}

	function taskState(t: ReviewPart): { label: string; class: string; spin?: boolean } {
		switch (t.status) {
			case 'pending':
				return { label: 'Waiting', class: 'text-muted-foreground' };
			case 'running':
				return {
					label: t.runStatus === 'queued' ? 'Queued' : 'Running',
					class: 'text-primary',
					spin: true
				};
			case 'done':
				return { label: 'Done', class: '' };
			default:
				return {
					label: t.kind === 'part' ? 'Not reviewed' : 'Failed',
					class: 'border-destructive text-destructive'
				};
		}
	}

	const caseLabel: Record<string, string> = {
		running: 'Running',
		done: 'Done',
		failed: 'Failed',
		cancelled: 'Cancelled'
	};
</script>

<Card.Root>
	<Card.Header class="flex flex-row flex-wrap items-start justify-between gap-3">
		<div class="flex min-w-0 flex-col gap-1.5">
			<Card.Title>Review in parts</Card.Title>
			<p class="text-sm text-muted-foreground">
				{n(item.plan.files.length)} files, about {n(item.plan.tokens)} tokens of diff.
				{#if parts.length}
					Split into {parts.length} parts by directory; QA reviews {item.parallel >= parts.length
						? 'them side by side'
						: `${item.parallel} parts at a time`}, then a final run merges the reviews and checks
					how the parts fit together.
				{/if}
			</p>
		</div>
		<div class="flex shrink-0 items-center gap-2">
			{#if item.status === 'running'}
				<Badge variant="secondary" class="gap-1 text-primary">
					<LoaderCircle class="size-3 animate-spin" aria-hidden="true" />Running
				</Badge>
				<Button size="sm" variant="outline" disabled={cancelling} onclick={cancel}>Cancel</Button>
			{:else}
				<Badge
					variant={item.status === 'failed' ? 'destructive' : 'outline'}
					class={item.status === 'cancelled' ? 'text-muted-foreground' : ''}
				>
					{caseLabel[item.status]}
				</Badge>
				<Button size="sm" variant="outline" disabled={busy} onclick={onAgain}>Review again</Button>
			{/if}
		</div>
	</Card.Header>
	<Card.Content class="flex flex-col gap-4 text-sm">
		{#if item.error}
			<p class="rounded-md bg-muted px-3 py-2">{item.error}</p>
		{/if}

		{#if item.tasks.length}
			<ol class="flex flex-col divide-y rounded-lg border">
				{#each item.tasks as t (t.id)}
					{@const s = taskState(t)}
					<li class="flex flex-col gap-2 px-3 py-2.5">
						<div class="flex flex-wrap items-center justify-between gap-x-3 gap-y-1">
							<span class="min-w-0">
								<span class="font-medium">
									{t.kind === 'part' ? `Part ${item.tasks.indexOf(t) + 1}` : 'Synthesis'}
								</span>
								<span class={cn(t.kind === 'part' && 'font-mono text-xs')}>
									· {t.kind === 'part' ? t.title : 'merge and cross-part check'}
								</span>
							</span>
							<span class="flex items-center gap-2">
								{#if t.attempts > 1}
									<span class="text-xs text-muted-foreground">attempt {t.attempts}</span>
								{/if}
								{#if t.runId}
									<a
										href={resolve('/(app)/guild/runs/[id]', { id: t.runId })}
										class="text-xs text-muted-foreground underline-offset-2 hover:text-foreground hover:underline"
									>
										Run
									</a>
								{/if}
								<Badge variant="outline" class={cn('gap-1', s.class)}>
									{#if s.spin}<LoaderCircle class="size-3 animate-spin" aria-hidden="true" />{/if}
									{s.label}
								</Badge>
							</span>
						</div>
						<div class="flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted-foreground">
							{#if t.kind === 'part'}
								<span>{t.files.length} {t.files.length === 1 ? 'file' : 'files'}</span>
								<span>about {n(t.tokens)} tokens of diff</span>
							{/if}
							{#if t.runTokens}<span>{n(t.runTokens)} tokens used</span>{/if}
						</div>
						{#if t.error && t.status === 'failed'}
							<p class="text-xs text-destructive">{t.error}</p>
						{/if}
						{#if t.result}
							<div class="flex flex-col gap-1">
								<span class="flex items-center gap-2">
									<Verdict verdict={t.result.verdict} />
									<span class="text-xs text-muted-foreground">
										{t.result.comments?.length ?? 0} comments
									</span>
								</span>
								<p class="leading-relaxed">{t.result.summary}</p>
							</div>
						{/if}
						{#if t.kind === 'part'}
							<details class="text-xs">
								<summary class="cursor-pointer text-muted-foreground hover:text-foreground">
									Files
								</summary>
								<ul class="mt-1 flex flex-col gap-0.5 font-mono">
									{#each t.files as f (f)}<li class="break-all">{f}</li>{/each}
								</ul>
							</details>
						{/if}
					</li>
				{/each}
			</ol>
		{/if}

		<dl class="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1.5">
			<dt class="text-muted-foreground">Tokens</dt>
			<dd class="tabular-nums">{n(item.tokensUsed)} of {n(item.tokenBudget)}</dd>
			<dt class="text-muted-foreground">Took</dt>
			<dd>{formatDuration(item.createdAt, item.finishedAt)}</dd>
			{#if item.plan.skipped.length}
				<dt class="text-muted-foreground">Skipped</dt>
				<dd class="font-mono text-xs break-all">{item.plan.skipped.join(', ')}</dd>
			{/if}
		</dl>
	</Card.Content>
</Card.Root>
