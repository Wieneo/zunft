<script lang="ts">
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import ReviewView from '#lib/components/runs/ReviewView.svelte';
	import { createQuery, useQueryClient } from '@tanstack/svelte-query';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import Check from '@lucide/svelte/icons/check';
	import X from '@lucide/svelte/icons/x';
	import Download from '@lucide/svelte/icons/download';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Textarea } from '#lib/components/ui/textarea/index.js';
	import DecisionBar from '#lib/components/DecisionBar.svelte';
	import DiffView from '#lib/components/runs/DiffView.svelte';
	import type { Finding, OutboxItem } from '#lib/api/client.js';
	import { changeSetQuery } from '#lib/queries.js';
	import { ackOutbox, rejectOutbox } from '#lib/outbox.js';
	import { formatDateTime, timeAgo } from '#lib/format.js';
	import { cn } from '#lib/utils.js';

	// A push that waits for an ack: the facts at a glance, why and what changed, QA's review and
	// the diff, with the decision on a bar that stays in reach below. Check details, test output
	// and how to try it locally are folded away. A change that fixes a finding says so first
	// (D95); acking it takes the finding on. With `keys`, `a` acks and `r` rejects: only where
	// one decision is on screen, as in Work.
	let {
		item,
		finding = null,
		keys = false
	}: { item: OutboxItem; finding?: Finding | null; keys?: boolean } = $props();

	const qc = useQueryClient();
	const query = createQuery(() => ({
		...changeSetQuery(item.changeSetId ?? ''),
		enabled: !!item.changeSetId
	}));
	const cs = $derived(query.data);
	const added = $derived(cs?.files.reduce((n, f) => n + f.added, 0) ?? 0);
	const deleted = $derived(cs?.files.reduce((n, f) => n + f.deleted, 0) ?? 0);
	const files = $derived(
		(cs?.files.length ?? 0) + (cs?.repos ?? []).reduce((n, p) => n + p.files.length, 0)
	);
	const moreAdded = $derived(
		(cs?.repos ?? []).flatMap((p) => p.files).reduce((n, f) => n + f.added, 0)
	);
	const moreDeleted = $derived(
		(cs?.repos ?? []).flatMap((p) => p.files).reduce((n, f) => n + f.deleted, 0)
	);
	const checks = $derived([...(cs?.checks ?? []), ...(cs?.repos ?? []).flatMap((p) => p.checks)]);
	const passed = $derived(checks.filter((c) => c.ok).length);
	const targets = $derived([item.target, ...(cs?.repos ?? []).map((p) => p.repo)]);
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

	const qaVerdicts: Record<string, string> = {
		approve: 'Approved',
		comment: 'Comments',
		request_changes: 'Asks for changes'
	};
	const dt =
		'text-[11px] leading-[14px] font-semibold tracking-[0.06em] text-muted-foreground uppercase';
	const dd = 'text-[13px] leading-[18px] font-medium';

	let reasonInput = $state<HTMLTextAreaElement | null>(null);
	function onkeydown(e: KeyboardEvent) {
		if (!keys || busy || e.metaKey || e.ctrlKey || e.altKey) return;
		const t = e.target as HTMLElement;
		if (t.closest('input, textarea, select, [contenteditable], [role="dialog"]')) return;
		if (e.key === 'a') {
			e.preventDefault();
			void ack();
		} else if (e.key === 'r') {
			e.preventDefault();
			rejecting = true;
			queueMicrotask(() => reasonInput?.focus());
		}
	}
</script>

<svelte:window {onkeydown} />

<div class="flex flex-1 flex-col gap-5 px-(--pad,0px) pt-1">
	<p class="text-[13px] leading-5 text-muted-foreground">
		<span class="font-medium text-foreground">The Engineer's change for {item.target}</span>,
		<time datetime={item.createdAt} title={formatDateTime(item.createdAt)}>
			{timeAgo(item.createdAt)}
		</time>
		{#if item.workItemId && page.params.id !== item.workItemId}
			·
			<a
				href={resolve('/(app)/work/tasks/[id]', { id: item.workItemId })}
				class="text-primary hover:underline"
			>
				the task
			</a>
		{/if}
		{#if item.runId}
			·
			<a
				href={resolve('/(app)/guild/runs/[id]', { id: item.runId })}
				class="text-primary hover:underline"
			>
				the run
			</a>
		{/if}
	</p>

	{#if cs}
		<dl
			class="grid grid-cols-[repeat(auto-fit,minmax(min(8.5rem,100%),1fr))] gap-x-6 gap-y-3 border-y py-3"
		>
			<div class="flex flex-col gap-0.5">
				<dt class={dt}>Change</dt>
				<dd class={cn(dd, 'flex flex-wrap items-baseline gap-x-1.5')}>
					<span class="font-mono text-xs text-success">+{added + moreAdded}</span>
					<span class="font-mono text-xs text-destructive">−{deleted + moreDeleted}</span>
					in {files}
					{files === 1 ? 'file' : 'files'}
				</dd>
			</div>
			<div class="flex flex-col gap-0.5">
				<dt class={dt}>Checks</dt>
				<dd class={cn(dd, passed === checks.length ? 'text-success' : 'text-destructive')}>
					{passed} of {checks.length} passed
				</dd>
			</div>
			{#if cs.testCommand}
				<div class="flex flex-col gap-0.5">
					<dt class={dt}>Tests</dt>
					<dd class={cn(dd, cs.testExit === 0 ? 'text-success' : 'text-destructive')}>
						{cs.testExit === 0 ? 'Passed' : 'Failed'}
					</dd>
				</div>
			{/if}
			<div class="flex flex-col gap-0.5">
				<dt class={dt}>QA</dt>
				<dd class={cn(dd, cs.qa?.review?.verdict === 'request_changes' && 'text-warning')}>
					{#if cs.qa?.review}
						{qaVerdicts[cs.qa.review.verdict]}{cs.qaRounds
							? `, ${cs.qaRounds} ${cs.qaRounds === 1 ? 'revision' : 'revisions'}`
							: ''}
					{:else if cs.qa}
						Couldn't review it
					{:else}
						Not reviewed
					{/if}
				</dd>
			</div>
			<div class="flex flex-col gap-0.5">
				<dt class={dt}>After the ack</dt>
				<dd class={dd}>
					{targets.length === 1
						? 'A push to 1 repository'
						: `Pushes to ${targets.length} repositories`}
				</dd>
			</div>
		</dl>

		{#if item.findingId || item.checksFix}
			<section aria-label="Why" class="flex flex-col gap-1">
				<h3 class="text-xs leading-4 font-semibold text-muted-foreground">Why</h3>
				{#if item.checksFix}
					<p class="text-sm leading-6">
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
					</p>
				{/if}
				{#if finding}
					<p class="text-sm leading-6">{finding.explanation}</p>
				{/if}
				{#if item.findingId}
					<p class="text-[13px] leading-5 text-muted-foreground">
						{item.automatic
							? 'Zunft gave the Engineer this finding on its own, while the model had room. Acking pushes the branch and takes the finding on: it leaves New findings.'
							: 'Made from a finding. Acking pushes the branch.'}
					</p>
				{/if}
			</section>
		{/if}

		<section aria-label="What changed" class="flex flex-col gap-1">
			<h3 class="text-xs leading-4 font-semibold text-muted-foreground">
				What the Engineer changed
			</h3>
			<p class="text-sm leading-6 whitespace-pre-wrap">{cs.summary}</p>
		</section>

		{#if cs.qa?.review}
			<!-- QA reviewed the change before the ack (D102). -->
			<details open={cs.qa.review.verdict !== 'approve'} class="text-sm">
				<summary class="flex cursor-pointer items-center gap-2.5 py-1">
					<AgentBadge role="qa" size="sm" />
					<span class="font-semibold">QA's review before the ack</span>
					<span class="text-muted-foreground">
						{cs.qa.review.verdict === 'request_changes'
							? `still asks for changes after ${cs.qaRounds} ${cs.qaRounds === 1 ? 'revision' : 'revisions'}`
							: qaVerdicts[cs.qa.review.verdict].toLowerCase()}
					</span>
				</summary>
				<div class="mt-2 border-l-2 border-agent-qa/40 pl-4">
					<ReviewView review={cs.qa.review} />
				</div>
			</details>
		{/if}

		{#if cs.diff}
			<section class="flex flex-col gap-2">
				{#if cs.repos.length}
					<h3 class="text-[13px] font-semibold">In {item.target}</h3>
				{/if}
				<DiffView diff={cs.diff} />
			</section>
		{/if}
		{#each cs.repos as p (p.repoId)}
			<!-- Another repository the change spans (D92): the ack pushes it too. -->
			<section class="flex flex-col gap-2">
				<h3 class="text-[13px] font-semibold">
					And in {p.repo}
					<span class="font-normal text-muted-foreground">
						· {p.files.length}
						{p.files.length === 1 ? 'file' : 'files'} · <span class="font-mono">{p.branch}</span>
					</span>
				</h3>
				{#if p.diff}<DiffView diff={p.diff} />{/if}
			</section>
		{/each}

		<details class="text-sm">
			<summary class="cursor-pointer py-1 text-muted-foreground hover:text-foreground">
				Checks, test output and how to try it locally
			</summary>
			<div class="mt-2 flex flex-col gap-4 border-l-2 pl-4">
				<ul class="flex flex-col gap-1">
					{#each cs.checks as c (c.name)}
						<li class="flex gap-2">
							{#if c.ok}<Check class="mt-0.5 size-4 shrink-0 text-success" />{:else}<X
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
	{:else if query.isPending}
		<p class="text-sm text-muted-foreground">Loading the change set…</p>
	{/if}

	<DecisionBar>
		{#snippet note()}
			{#if rejecting}
				Say why not. The reason stays with the change set, and the next run reads it.
			{:else}
				One ack pushes
				{targets.length === 1
					? `the branch to ${item.target}`
					: `${targets.length} branches (${targets.join(', ')})`}
				as the bot. Nothing else in the {targets.length === 1 ? 'repository' : 'repositories'} changes.
			{/if}
		{/snippet}
		{#if rejecting}
			<form class="flex flex-[1_1_100%] flex-col gap-2" onsubmit={reject}>
				<Textarea
					bind:ref={reasonInput}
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
		{:else}
			<Button variant="outline" disabled={busy} onclick={() => (rejecting = true)}>
				Reject
				{#if keys}<kbd class="kbd">R</kbd>{/if}
			</Button>
			<Button disabled={busy} onclick={ack}>
				Ack and push
				{#if keys}<kbd class="kbd border-white/40 bg-transparent text-primary-foreground">
						A
					</kbd>{/if}
			</Button>
		{/if}
	</DecisionBar>
</div>
