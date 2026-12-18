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
	import Prose from '#lib/components/Prose.svelte';
	import Section from '#lib/components/Section.svelte';
	import type { Finding, OutboxItem } from '#lib/api/client.js';
	import { changeSetQuery } from '#lib/queries.js';
	import { ackOutbox, rejectOutbox } from '#lib/outbox.js';
	import { fileMarks } from '#lib/reviews.js';
	import { formatDateTime, timeAgo } from '#lib/format.js';
	import { cn } from '#lib/utils.js';

	// A push that waits for an ack: the facts at a glance, then why, what changed, QA's review and
	// the diff as parts one can find when scanning, with the decision on a bar that stays in reach
	// below. What an agent wrote is folded after a few lines (Prose), so the diff starts near the
	// top however much the model says; the diff's files say what QA found in them. Check details,
	// test output and how to try it locally are folded away. A change that fixes a finding says so first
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
	const files = $derived(cs?.files.length ?? 0);
	const checks = $derived(cs?.checks ?? []);
	const passed = $derived(checks.filter((c) => c.ok).length);
	const file = $derived(cs ? `cs-${cs.id.slice(0, 8)}.bundle` : '');
	const marks = $derived(cs?.qa?.review ? fileMarks(cs.qa.review) : {});
	const blockers = $derived(
		cs?.qa?.review?.comments.filter((c) => c.severity === 'blocker').length ?? 0
	);

	let busy = $state(false);
	let rejecting = $state(false);
	let reason = $state('');

	async function ack() {
		busy = true;
		await ackOutbox(qc, item);
		busy = false;
	}

	// Rejecting sends the change back to the Engineer with the reason, or drops it (D136): the
	// button pressed says which, before the form is sent.
	let sendBack = true;
	async function reject(e: SubmitEvent) {
		e.preventDefault();
		busy = true;
		if (await rejectOutbox(qc, item, reason, sendBack)) {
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
	const sevTone = {
		high: 'text-destructive',
		medium: 'text-warning',
		low: 'text-muted-foreground'
	} as const;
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
	{#if cs}
		<dl
			class="grid grid-cols-[repeat(auto-fit,minmax(min(8.5rem,100%),1fr))] gap-x-6 gap-y-3 border-y py-3"
		>
			<div class="flex flex-col gap-0.5">
				<dt class={dt}>Change</dt>
				<dd class={cn(dd, 'flex flex-wrap items-baseline gap-x-1.5')}>
					<span class="font-mono text-xs text-success">+{added}</span>
					<span class="font-mono text-xs text-destructive">−{deleted}</span>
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
						{qaVerdicts[cs.qa.review.verdict]}{blockers
							? `, ${blockers} ${blockers === 1 ? 'blocker' : 'blockers'}`
							: cs.qaRounds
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
					A push to {item.target}
				</dd>
			</div>
		</dl>

		{#if item.findingId || item.checksFix}
			<Section title="Why">
				{#snippet note()}
					{#if item.checksFix}
						A fix for checks that failed
					{:else if finding}
						A finding of the Auditor ·
						<span class={cn('font-semibold capitalize', sevTone[finding.severity])}>
							{finding.severity}
						</span>
						· {finding.domain}
					{:else}
						A finding of the Auditor
					{/if}
				{/snippet}
				{#if item.checksFix}
					<p class="max-w-[46rem] text-sm leading-6">
						The checks
						{item.checksFix.checks.join(', ')} failed on
						<a
							href={item.checksFix.url}
							target="_blank"
							rel="external noopener noreferrer"
							class="text-primary hover:underline"
						>
							pull request #{item.checksFix.number}
						</a>. Acking pushes this fix onto the same pull request.
					</p>
					{#if item.checksFix.noLongerFails}
						<!-- A check that was run again and passed: the fix may not be needed (D127). -->
						<p class="max-w-[46rem] border-l-2 border-warning pl-4 text-sm leading-6">
							These checks were run again since and don’t fail any more. The fix may not be needed:
							ack it only if the change is still wanted.
						</p>
					{/if}
				{/if}
				{#if finding}
					<Prose text={finding.explanation} lines={2} />
				{/if}
				{#if item.findingId}
					<p class="max-w-[46rem] text-[13px] leading-5 text-muted-foreground">
						{item.automatic
							? 'Zunft gave the Engineer this finding on its own, while the model had room. Acking pushes the branch and takes the finding on: it leaves New findings.'
							: 'Made from a finding. Acking pushes the branch.'}
					</p>
				{/if}
			</Section>
		{/if}

		<Section title="What the Engineer changed" rule={!!(item.findingId || item.checksFix)}>
			{#snippet note()}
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
			{/snippet}
			<Prose text={cs.summary} lines={12} />
		</Section>

		{#if cs.qa?.review}
			<!-- QA reviewed the change before the ack (D102). -->
			<Section title="QA's review before the ack" rule>
				{#snippet lead()}<AgentBadge role="qa" size="sm" />{/snippet}
				{#snippet note()}
					{#if cs.qaRounds}
						{cs.qa?.review?.verdict === 'request_changes' ? 'still asks for changes ' : ''}after
						{cs.qaRounds}
						{cs.qaRounds === 1 ? 'revision' : 'revisions'}
					{/if}
				{/snippet}
				<ReviewView review={cs.qa.review} draft={false} />
			</Section>
		{/if}

		{#if cs.diff}
			<Section title="The diff" rule>
				{#snippet note()}
					{files}
					{files === 1 ? 'file' : 'files'} ·
					<span class="font-mono text-xs text-success">+{added}</span>
					<span class="font-mono text-xs text-destructive">−{deleted}</span>
				{/snippet}
				<DiffView diff={cs.diff} {marks} />
			</Section>
		{/if}

		<details class="border-t pt-3 text-sm">
			<summary class="cursor-pointer py-1">
				<span class="font-semibold">Checks</span>
				<span class="text-[13px] text-muted-foreground">
					· {passed} of {checks.length} passed · the test output and how to try it locally
				</span>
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
				Say why not. Sent back, the Engineer goes on from this change and does what your reason
				asks; dropped, the change ends here.
			{:else}
				The ack pushes the branch to {item.target} as the bot. Nothing else in the repository changes.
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
				<div class="flex flex-wrap justify-end gap-2">
					<Button type="button" variant="ghost" onclick={() => (rejecting = false)}>Cancel</Button>
					<Button
						type="submit"
						variant="destructive"
						disabled={busy || !reason.trim()}
						onclick={() => (sendBack = false)}
					>
						Drop the change
					</Button>
					<Button type="submit" disabled={busy || !reason.trim()} onclick={() => (sendBack = true)}>
						Send back to the Engineer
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
