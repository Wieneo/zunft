<script lang="ts">
	import { createQuery, useQueryClient } from '@tanstack/svelte-query';
	import { resolve } from '$app/paths';
	import { toast } from 'svelte-sonner';
	import Plus from '@lucide/svelte/icons/plus';
	import Trash from '@lucide/svelte/icons/trash-2';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Textarea } from '#lib/components/ui/textarea/index.js';
	import ReviewView from '#lib/components/runs/ReviewView.svelte';
	import {
		api,
		unwrap,
		type OutboxItem,
		type Review,
		type ReviewComment
	} from '#lib/api/client.js';
	import { outboxReviewQuery } from '#lib/queries.js';
	import { ackOutbox, rejectOutbox } from '#lib/outbox.js';
	import { timeAgo } from '#lib/format.js';

	// QA's review of a person's pull request, waiting to be posted on GitHub (step 5b). The
	// engineer reads it, changes what they'd say differently (D31), and acks: the App posts it as
	// a review that only comments, naming them (D34).
	let { item }: { item: OutboxItem } = $props();

	const qc = useQueryClient();
	const query = createQuery(() => outboxReviewQuery(item.id));
	const review = $derived(query.data);

	let busy = $state(false);
	let rejecting = $state(false);
	let reason = $state('');
	let editing = $state(false);
	let draft = $state<{
		verdict: Review['verdict'];
		summary: string;
		comments: ReviewComment[];
		tests: string;
	}>({ verdict: 'comment', summary: '', comments: [], tests: '' });

	function edit() {
		if (!review) return;
		draft = {
			verdict: review.verdict,
			summary: review.summary,
			comments: review.comments.map((c) => ({ ...c })),
			tests: review.missingTests.join('\n')
		};
		editing = true;
	}

	async function save(e: SubmitEvent) {
		e.preventDefault();
		busy = true;
		try {
			await unwrap(
				api.PUT('/api/outbox/{id}/review', {
					params: { path: { id: item.id } },
					body: {
						verdict: draft.verdict,
						summary: draft.summary,
						comments: draft.comments,
						missingTests: draft.tests
							.split('\n')
							.map((t) => t.trim())
							.filter(Boolean)
					}
				})
			);
			editing = false;
			void qc.invalidateQueries({ queryKey: ['outbox-review', item.id] });
			toast.success('Saved. This is what Zunft posts after your ack.');
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		} finally {
			busy = false;
		}
	}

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

	const verdicts: { value: Review['verdict']; label: string }[] = [
		{ value: 'approve', label: 'Looks good' },
		{ value: 'comment', label: 'Comments' },
		{ value: 'request_changes', label: 'Changes suggested' }
	];
	const severities = ['blocker', 'major', 'minor', 'nit'];
	const chip = 'inline-flex items-center gap-1 rounded-full border px-2 py-0.5';
	const field =
		'h-9 rounded-md border border-input bg-background px-2 text-sm outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50';
</script>

<header class="sticky top-0 z-10 border-b bg-card/95 px-6 py-4 backdrop-blur">
	<div class="flex flex-wrap items-start justify-between gap-3">
		<h2 class="min-w-0 text-lg leading-snug font-semibold">
			{#if item.reviewRequestId}
				<a
					href={resolve('/(app)/work/reviews/[id]', { id: item.reviewRequestId })}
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
			<Button disabled={busy || editing || !review} onclick={ack}>Ack and post</Button>
		</div>
	</div>
	<div class="mt-2 flex flex-wrap items-center gap-1.5 text-xs">
		<span class={chip}>{item.title.replace(/^Post QA's review on /, 'on ')}</span>
		<span class="ml-1 text-muted-foreground">
			QA, {timeAgo(item.createdAt)}{#if item.runId}<span class="mx-1" aria-hidden="true">·</span><a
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
				placeholder="Why not? e.g. It misreads the retry loop; nothing here is worth posting."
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

<div class="flex flex-col gap-5 px-6 py-5">
	<p class="text-sm text-muted-foreground">
		After your ack, Zunft posts this on the pull request as a review that only comments, with your
		name. Comments on lines outside the pull request's changes go into its text.
		{#if review?.editedAt}Changed in Zunft {timeAgo(review.editedAt)}.{/if}
	</p>
	{#if review && editing}
		<form class="flex flex-col gap-4" onsubmit={save}>
			<fieldset class="flex flex-wrap gap-1.5">
				<legend class="mb-1.5 text-sm font-medium">Verdict, in the review's text</legend>
				{#each verdicts as v (v.value)}
					<label
						class="flex cursor-pointer items-center gap-1.5 rounded-full border px-3 py-1 text-sm has-checked:border-primary has-checked:text-primary"
					>
						<input type="radio" bind:group={draft.verdict} value={v.value} class="sr-only" />
						{v.label}
					</label>
				{/each}
			</fieldset>
			<label class="flex flex-col gap-1.5 text-sm font-medium">
				Summary
				<Textarea bind:value={draft.summary} required maxlength={4000} rows={5} />
			</label>
			<div class="flex flex-col gap-3">
				<span class="text-sm font-medium">Comments</span>
				{#each draft.comments as c, i (i)}
					<div class="flex flex-col gap-2 rounded-lg border p-3">
						<div class="flex flex-wrap items-center gap-2">
							<Input
								bind:value={c.path}
								required
								aria-label="File"
								class="h-9 min-w-48 flex-1 font-mono"
							/>
							<input
								type="number"
								min="1"
								bind:value={c.line}
								required
								aria-label="Line"
								class="{field} w-20"
							/>
							<select bind:value={c.severity} aria-label="Severity" class={field}>
								{#each severities as s (s)}<option value={s}>{s}</option>{/each}
							</select>
							<Button
								type="button"
								variant="ghost"
								size="icon"
								aria-label="Remove the comment"
								onclick={() => draft.comments.splice(i, 1)}
							>
								<Trash class="size-4" />
							</Button>
						</div>
						<Textarea bind:value={c.body} required maxlength={2000} rows={2} aria-label="Comment" />
					</div>
				{/each}
				{#if draft.comments.length < 15}
					<Button
						type="button"
						variant="outline"
						size="sm"
						class="self-start"
						onclick={() =>
							draft.comments.push({
								path: draft.comments.at(-1)?.path ?? '',
								line: 1,
								severity: 'minor',
								body: ''
							})}
					>
						<Plus class="size-4" />Add a comment
					</Button>
				{/if}
			</div>
			<label class="flex flex-col gap-1.5 text-sm font-medium">
				Missing tests, one per line
				<Textarea bind:value={draft.tests} rows={3} />
			</label>
			<div class="flex justify-end gap-2">
				<Button type="button" variant="ghost" onclick={() => (editing = false)}>Cancel</Button>
				<Button type="submit" disabled={busy || !draft.summary.trim()}>Save</Button>
			</div>
		</form>
	{:else if review}
		<Button variant="outline" size="sm" class="self-start" onclick={edit}>Change the review</Button>
		<ReviewView {review} posted />
	{:else if query.isPending}
		<p class="text-sm text-muted-foreground">Loading the review…</p>
	{/if}
</div>
