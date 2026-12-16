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
	import DecisionBar from '#lib/components/DecisionBar.svelte';
	import Ago from '#lib/components/Ago.svelte';
	import {
		api,
		unwrap,
		type OutboxItem,
		type Review,
		type ReviewComment
	} from '#lib/api/client.js';
	import { outboxReviewQuery } from '#lib/queries.js';
	import { ackOutbox, rejectOutbox } from '#lib/outbox.js';

	// QA's review of a person's pull request, waiting to be posted on GitHub (step 5b). The
	// engineer reads it, changes what they'd say differently (D31), and acks: the App posts it as
	// a review that only comments, naming them (D34). The case's head stands above it; the
	// decision is on the bar below.
	let { item, keys = false }: { item: OutboxItem; keys?: boolean } = $props();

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
	const field =
		'h-9 rounded-md border border-input bg-background px-2 text-sm outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50';

	// With `keys`, `a` and `r` take the decision: only where one decision is on screen.
	let reasonInput = $state<HTMLTextAreaElement | null>(null);
	function onkeydown(e: KeyboardEvent) {
		if (!keys || busy || e.metaKey || e.ctrlKey || e.altKey) return;
		const t = e.target as HTMLElement;
		if (t.closest('input, textarea, select, [contenteditable], [role="dialog"]')) return;
		if (e.key === 'a' && !editing && !!review) {
			e.preventDefault();
			void ack();
		} else if (e.key === 'r' && true) {
			e.preventDefault();
			rejecting = true;
			queueMicrotask(() => reasonInput?.focus());
		}
	}
	const where = $derived(item.title.replace(/^Post QA's review on /, ''));
</script>

<svelte:window {onkeydown} />

<div class="flex flex-1 flex-col gap-5 px-(--pad,0px) pt-1">
	<p class="text-[13px] leading-5 text-muted-foreground">
		<span class="font-medium text-foreground">QA's review of {where}</span>, <Ago
			at={item.createdAt}
		/>
		{#if item.reviewRequestId}
			·
			<a
				href={resolve('/(app)/work/reviews/[id]', { id: item.reviewRequestId })}
				class="text-primary hover:underline"
			>
				the review's page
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
		{#if review?.editedAt}· changed in Zunft <Ago at={review.editedAt} />{/if}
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
					<div class="flex flex-col gap-2 border-l-2 pl-3">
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
		<ReviewView {review} draft={false} />
	{:else if query.isPending}
		<p class="text-sm text-muted-foreground">Loading the review…</p>
	{/if}

	<DecisionBar>
		{#snippet note()}
			{#if rejecting}
				Say why not. Nothing is posted, and the reason stays with the review.
			{:else}
				One ack posts this on the pull request as a review that only comments, with your name.
				Comments on lines outside the pull request's changes go into its text.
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
					placeholder="Why not? e.g. It misreads the retry loop; nothing here is worth posting."
				/>
				<div class="flex justify-end gap-2">
					<Button type="button" variant="ghost" onclick={() => (rejecting = false)}>Cancel</Button>
					<Button type="submit" variant="destructive" disabled={busy || !reason.trim()}>
						Reject
					</Button>
				</div>
			</form>
		{:else}
			<Button variant="ghost" disabled={busy || editing || !review} onclick={edit}>
				Change the review
			</Button>
			<Button variant="outline" disabled={busy} onclick={() => (rejecting = true)}>
				Reject
				{#if keys}<kbd class="kbd">R</kbd>{/if}
			</Button>
			<Button disabled={busy || editing || !review} onclick={ack}>
				Ack and post
				{#if keys}<kbd class="kbd border-white/40 bg-transparent text-primary-foreground">
						A
					</kbd>{/if}
			</Button>
		{/if}
	</DecisionBar>
</div>
