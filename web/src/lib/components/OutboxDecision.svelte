<script lang="ts">
	import { useQueryClient } from '@tanstack/svelte-query';
	import Check from '@lucide/svelte/icons/check';
	import X from '@lucide/svelte/icons/x';
	import CircleAlert from '@lucide/svelte/icons/circle-alert';
	import LoaderCircle from '@lucide/svelte/icons/loader-circle';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Textarea } from '#lib/components/ui/textarea/index.js';
	import type { ChangeSet, OutboxItem } from '#lib/api/client.js';
	import { ackOutbox, rejectOutbox } from '#lib/outbox.js';
	import { formatDateTime } from '#lib/format.js';
	import { cn } from '#lib/utils.js';

	// The decision on one outbox item, and afterwards its outcome: the same bar on the task
	// and in the Inbox.
	let {
		item,
		changeSet,
		plain = false,
		class: className
	}: { item: OutboxItem; changeSet?: ChangeSet; plain?: boolean; class?: string } = $props();

	const qc = useQueryClient();
	let busy = $state(false);
	let rejecting = $state(false);
	let reason = $state('');

	const files = $derived(changeSet?.files ?? []);
	const added = $derived(files.reduce((n, f) => n + f.added, 0));
	const deleted = $derived(files.reduce((n, f) => n + f.deleted, 0));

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
	// Who let it go: an engineer's ack, or Zunft itself, which pushes a few fixes for failing
	// checks and rebases onto a pull request on its own (D140), and keeps a review it posted
	// current after new commits (D146).
	const ackedBy = $derived(
		!item.withoutAck
			? `Acked by ${item.decidedBy}`
			: item.kind === 'post_review'
				? 'No ack needed: it replaces the review an engineer acked for this pull request'
				: `No ack needed: Zunft pushes a few ${item.checksFix ? 'fixes for failing checks' : 'rebases of its own branch'} itself`
	);
</script>

<div
	class={cn(
		!plain && 'rounded-xl border bg-card shadow-sm',
		!plain && item.status === 'pending' && 'border-primary/40',
		className
	)}
>
	{#if item.status === 'pending'}
		<div class={cn('flex flex-wrap items-center justify-between gap-3', !plain && 'px-4 py-3')}>
			<div class="min-w-0">
				<p class="font-medium">
					Push the change to {item.target}?
					{#if files.length}
						<span class="ml-1 font-normal whitespace-nowrap text-muted-foreground">
							{files.length}
							{files.length === 1 ? 'file' : 'files'},
							<span class="text-emerald-700 dark:text-emerald-400">+{added}</span>
							<span class="text-red-700 dark:text-red-400">−{deleted}</span>
						</span>
					{/if}
				</p>
				<p class="text-xs text-muted-foreground">
					Zunft pushes its branch as the bot. Nothing else in the repository changes.
				</p>
			</div>
			{#if !rejecting}
				<div class="flex shrink-0 gap-2">
					<Button variant="outline" disabled={busy} onclick={() => (rejecting = true)}>
						Reject
					</Button>
					<Button disabled={busy} onclick={ack}>Ack and push</Button>
				</div>
			{/if}
		</div>
		{#if rejecting}
			<form class={cn('flex flex-col gap-2 border-t py-3', !plain && 'px-4')} onsubmit={reject}>
				<label for="reject-{item.id}" class="text-sm font-medium">Why not?</label>
				<Textarea
					id="reject-{item.id}"
					bind:value={reason}
					required
					maxlength={1000}
					rows={2}
					placeholder="e.g. The fix belongs in the caller, not in Median."
				/>
				<div class="flex items-center justify-between gap-2">
					<span class="text-xs text-muted-foreground">
						The reason stays with the change set and feeds back into tuning the agents.
					</span>
					<div class="flex shrink-0 gap-2">
						<Button type="button" variant="ghost" onclick={() => (rejecting = false)}>
							Cancel
						</Button>
						<Button type="submit" variant="destructive" disabled={busy || !reason.trim()}>
							Reject
						</Button>
					</div>
				</div>
			</form>
		{/if}
	{:else}
		<div class={cn('flex flex-wrap items-center gap-3 text-sm', !plain && 'px-4 py-3')}>
			{#if item.status === 'acked' || item.status === 'running'}
				<LoaderCircle class="size-4 shrink-0 animate-spin text-primary" aria-hidden="true" />
				<span class="flex-1">
					Pushing to {item.target}…
					<span class="text-muted-foreground">{ackedBy}.</span>
				</span>
			{:else if item.status === 'done'}
				<Check class="size-4 shrink-0 text-primary" aria-hidden="true" />
				<span class="flex-1">
					{item.result}
					<span class="text-muted-foreground">
						{ackedBy}{item.finishedAt ? `, ${formatDateTime(item.finishedAt)}` : ''}.
					</span>
				</span>
			{:else if item.status === 'rejected'}
				<X class="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
				<span class="flex-1">
					Rejected by {item.decidedBy}: <span class="italic">{item.reason}</span>
				</span>
			{:else if item.status === 'failed'}
				<CircleAlert class="size-4 shrink-0 text-destructive" aria-hidden="true" />
				<span class="flex-1 text-destructive">
					The push failed after {item.attempts}
					{item.attempts === 1 ? 'attempt' : 'attempts'}: {item.error}
				</span>
				<Button size="sm" variant="outline" disabled={busy} onclick={ack}>Try again</Button>
			{:else if item.status === 'superseded'}
				<span class="flex-1 text-muted-foreground">A newer change set replaced this one.</span>
			{:else if item.status === 'withdrawn'}
				<span class="flex-1 text-muted-foreground">Not pushed: {item.reason}</span>
			{/if}
		</div>
	{/if}
</div>
