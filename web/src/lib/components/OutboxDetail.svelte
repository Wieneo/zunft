<script lang="ts">
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import ReviewView from '#lib/components/runs/ReviewView.svelte';
	import { createQuery, useQueryClient } from '@tanstack/svelte-query';
	import { resolve } from '$app/paths';
	import Check from '@lucide/svelte/icons/check';
	import X from '@lucide/svelte/icons/x';
	import Download from '@lucide/svelte/icons/download';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Textarea } from '#lib/components/ui/textarea/index.js';
	import DiffView from '#lib/components/runs/DiffView.svelte';
	import type { Finding, OutboxItem } from '#lib/api/client.js';
	import { changeSetQuery } from '#lib/queries.js';
	import { ackOutbox, rejectOutbox } from '#lib/outbox.js';
	import { timeAgo } from '#lib/format.js';
	import { cn } from '#lib/utils.js';

	// A git write in the Inbox: title and decision, the facts at a glance, then the summary and
	// the diff. Check details, test output and how to try it locally are folded away. A change
	// that fixes a finding shows the finding first (D95); acking it acknowledges the finding.
	let { item, finding = null }: { item: OutboxItem; finding?: Finding | null } = $props();

	const qc = useQueryClient();
	const query = createQuery(() => ({
		...changeSetQuery(item.changeSetId ?? ''),
		enabled: !!item.changeSetId
	}));
	const cs = $derived(query.data);
	const added = $derived(cs?.files.reduce((n, f) => n + f.added, 0) ?? 0);
	const deleted = $derived(cs?.files.reduce((n, f) => n + f.deleted, 0) ?? 0);
	const checksOK = $derived(cs?.checks.every((c) => c.ok) ?? false);
	const file = $derived(cs ? `cs-${cs.id.slice(0, 8)}.bundle` : '');

	let busy = $state(false);
	let rejecting = $state(false);
	let reason = $state('');

	async function ack() {
		busy = true;
		await ackOutbox(qc, item);
		busy = false;
	}

	async function reject(e: SubmitEvent) {
		e.preventDefault();
		busy = true;
		if (await rejectOutbox(qc, item, reason)) {
			rejecting = false;
			reason = '';
		}
		busy = false;
	}

	const chip = 'inline-flex items-center gap-1 rounded-full border px-2 py-0.5';
	const qaVerdicts: Record<string, string> = {
		approve: 'approved',
		comment: 'comments',
		request_changes: 'asks for changes'
	};
</script>

<header class="sticky top-0 z-10 border-b bg-card/95 px-6 py-4 backdrop-blur">
	<div class="flex flex-wrap items-start justify-between gap-3">
		<h2 class="min-w-0 text-lg leading-snug font-semibold">
			{#if item.workItemId}
				<a
					href={resolve('/(app)/work/tasks/[id]', { id: item.workItemId })}
					class="hover:underline"
				>
					{item.subject || item.title}
				</a>
			{:else}
				{item.subject || item.title}
			{/if}
		</h2>
		<div class="flex shrink-0 gap-2">
			<Button variant="outline" disabled={busy} onclick={() => (rejecting = !rejecting)}>
				Reject
			</Button>
			<Button disabled={busy} onclick={ack}>Ack and push</Button>
		</div>
	</div>
	<div class="mt-2 flex flex-wrap items-center gap-1.5 text-xs">
		<span class={chip}>to {item.target}</span>
		{#each cs?.repos ?? [] as p (p.repoId)}
			<span class={cn(chip, 'border-primary/30 text-primary')}>and {p.repo}</span>
		{/each}
		{#if cs}
			<span
				class={cn(
					chip,
					checksOK ? 'border-primary/30 text-primary' : 'border-destructive/40 text-destructive'
				)}
			>
				{#if checksOK}<Check class="size-3" />{:else}<X class="size-3" />{/if}
				{cs.checks.length}
				{cs.checks.length === 1 ? 'check' : 'checks'}
			</span>
			{#if cs.testCommand}
				<span
					class={cn(
						chip,
						cs.testExit === 0
							? 'border-primary/30 text-primary'
							: 'border-destructive/40 text-destructive'
					)}
				>
					{#if cs.testExit === 0}<Check class="size-3" /> tests passed{:else}<X class="size-3" />
						tests failed{/if}
				</span>
			{/if}
			{#if cs.qa?.review}
				<span
					class={cn(
						chip,
						cs.qa.review.verdict === 'request_changes'
							? 'border-attention/60 text-warning'
							: 'border-primary/30 text-primary'
					)}
				>
					QA: {qaVerdicts[cs.qa.review.verdict]}{cs.qaRounds
						? `, after ${cs.qaRounds} ${cs.qaRounds === 1 ? 'revision' : 'revisions'}`
						: ''}
				</span>
			{/if}
			<span class={chip}>
				{cs.files.length}
				{cs.files.length === 1 ? 'file' : 'files'}
				<span class="text-emerald-700 dark:text-emerald-400">+{added}</span>
				<span class="text-red-700 dark:text-red-400">−{deleted}</span>
			</span>
		{/if}
		<span class="ml-1 text-muted-foreground">
			Engineer, {timeAgo(item.createdAt)}{#if item.runId}<span class="mx-1" aria-hidden="true">
					·
				</span><a
					href={resolve('/(app)/guild/runs/[id]', { id: item.runId })}
					class="hover:underline"
				>
					run
				</a>{/if}
		</span>
	</div>
	{#if rejecting}
		<form class="mt-3 flex flex-col gap-2" onsubmit={reject}>
			<Textarea
				bind:value={reason}
				required
				maxlength={1000}
				rows={2}
				aria-label="Why not?"
				placeholder="Why not? e.g. The fix belongs in the caller, not in Median."
			/>
			<div class="flex justify-end gap-2">
				<Button type="button" variant="ghost" onclick={() => (rejecting = false)}>Cancel</Button>
				<Button type="submit" variant="destructive" disabled={busy || !reason.trim()}>
					Reject
				</Button>
			</div>
		</form>
	{/if}
</header>

{#if cs}
	<div class="flex flex-col gap-5 px-6 py-5">
		{#if item.findingId}
			<section aria-label="The finding it fixes" class="rounded-xl border bg-muted/40 p-4">
				<p class="text-sm text-muted-foreground">
					{item.automatic
						? 'Zunft gave the Engineer this finding on its own, while the model had room. Acking pushes the branch and acknowledges the finding.'
						: 'Made from a finding. Acking pushes the branch.'}
				</p>
				{#if finding}
					<p class="mt-2 font-semibold">{finding.title}</p>
					<p class="mt-1 leading-relaxed">{finding.explanation}</p>
				{/if}
			</section>
		{/if}
		{#if item.checksFix}
			<section aria-label="The checks it fixes" class="rounded-xl border bg-muted/40 p-4 text-sm">
				A follow-up fix: the checks
				{item.checksFix.checks.join(', ')} failed on
				<a
					href={item.checksFix.url}
					target="_blank"
					rel="external noopener noreferrer"
					class="text-primary hover:underline"
				>
					pull request #{item.checksFix.number}
				</a>. Acking pushes it onto the same pull request.
			</section>
		{/if}
		<p class="leading-relaxed whitespace-pre-wrap">{cs.summary}</p>
		{#if cs.qa?.review}
			<!-- QA reviewed the change before the ack (D102). -->
			<details
				open={cs.qa.review.verdict !== 'approve'}
				class={cn(
					'rounded-xl border text-sm',
					cs.qa.review.verdict === 'request_changes' && 'border-attention/60'
				)}
			>
				<summary class="flex cursor-pointer items-center gap-2 px-4 py-2.5">
					<AgentBadge role="qa" size="sm" />
					<span class="font-semibold">QA's review before the ack</span>
					<span class="text-muted-foreground">
						{cs.qa.review.verdict === 'request_changes'
							? `still asks for changes after ${cs.qaRounds} ${cs.qaRounds === 1 ? 'revision' : 'revisions'}`
							: qaVerdicts[cs.qa.review.verdict]}
					</span>
				</summary>
				<div class="border-t px-4 py-4"><ReviewView review={cs.qa.review} /></div>
			</details>
		{:else if cs.qa}
			<p class="text-sm text-muted-foreground">QA couldn't review this change.</p>
		{/if}
		{#if cs.diff}<DiffView diff={cs.diff} />{/if}
		{#each cs.repos as p (p.repoId)}
			<!-- Another repository the change spans (D92): the ack pushes it too. -->
			<section class="flex flex-col gap-2">
				<h3 class="text-sm font-semibold">
					And in {p.repo}
					<span class="font-normal text-muted-foreground">
						· {p.files.length}
						{p.files.length === 1 ? 'file' : 'files'} · <span class="font-mono">{p.branch}</span>
					</span>
				</h3>
				{#if p.diff}<DiffView diff={p.diff} />{/if}
			</section>
		{/each}
		<details class="rounded-lg border text-sm">
			<summary class="cursor-pointer px-4 py-2.5 text-muted-foreground hover:text-foreground">
				Checks, test output and how to try it locally
			</summary>
			<div class="flex flex-col gap-4 border-t px-4 py-3">
				<ul class="flex flex-col gap-1">
					{#each cs.checks as c (c.name)}
						<li class="flex gap-2">
							{#if c.ok}<Check class="mt-0.5 size-4 shrink-0 text-primary" />{:else}<X
									class="mt-0.5 size-4 shrink-0 text-destructive"
								/>{/if}
							<span>
								{c.name}{#if c.detail}<span class="text-muted-foreground"> · {c.detail}</span>{/if}
							</span>
						</li>
					{/each}
				</ul>
				{#if cs.testOutput}
					<div>
						<p class="mb-1 text-muted-foreground">
							Output of <code class="font-mono text-xs">{cs.testCommand}</code>
						</p>
						<pre
							class="max-h-64 overflow-auto rounded-md bg-muted p-3 font-mono text-xs whitespace-pre-wrap">{cs.testOutput}</pre>
					</div>
				{/if}
				{#if cs.bundleSize > 0}
					<div class="flex flex-col gap-1.5">
						<a
							href={`/api/change-sets/${cs.id}/bundle`}
							download={file}
							rel="external"
							class="inline-flex items-center gap-1.5 self-start font-medium hover:underline"
						>
							<Download class="size-4" />Download {file}
						</a>
						<code class="rounded-md bg-muted px-2 py-1.5 font-mono text-xs break-all">
							git fetch {file}
							{cs.branch}:{cs.branch}
						</code>
					</div>
				{/if}
			</div>
		</details>
	</div>
{:else if query.isPending}
	<p class="px-6 py-5 text-sm text-muted-foreground">Loading the change set…</p>
{/if}
