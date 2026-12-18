<script lang="ts">
	import { useQueryClient } from '@tanstack/svelte-query';
	import { Button } from '#lib/components/ui/button/index.js';
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import DecisionBar from '#lib/components/DecisionBar.svelte';
	import Ago from '#lib/components/Ago.svelte';
	import type { Refusal } from '#lib/api/client.js';
	import { act, refusalsApi, scopeLabel } from '#lib/memory.js';

	// An agent run's refusal of a confirmed memory. Until an engineer decides, the disputed
	// memory keeps serving agents. An ack replaces it with the correction, or retires it; a
	// rejection needs a reason and leaves it as it is.
	let { refusal, role }: { refusal: Refusal; role: string } = $props();

	const qc = useQueryClient();
	let rejectNote = $state('');
	const memory = $derived(refusal.memory);
</script>

<div class="flex flex-1 flex-col gap-5 px-(--pad,0px) pt-6">
	<p class="flex items-center gap-2.5 text-[13px] leading-5 text-muted-foreground">
		{#if role}<AgentBadge {role} size="sm" />{/if}
		<span class="min-w-0">
			<span class="font-medium text-warning">{refusal.refuter}</span> disputes a confirmed memory, <Ago
				at={refusal.createdAt}
			/>. It keeps serving until you decide.
		</span>
	</p>
	<div class="rounded-lg border bg-muted/40 p-4">
		<p class="text-xs tracking-wide text-muted-foreground uppercase">
			Disputed memory
			{#if memory}({scopeLabel({
					scope: memory.scope as 'repo' | 'team' | 'global' | 'personal',
					scopeRef: memory.scopeRef
				})}){/if}
		</p>
		<blockquote class="border-l-2 border-muted-foreground/30 pl-4">{memory?.content}</blockquote>
		{#if memory}
			<p class="mt-2 text-xs text-muted-foreground">
				Proposed by {memory.proposedBy}{memory.confirmedBy
					? `, confirmed by ${memory.confirmedBy}`
					: ''} ·
				<Ago at={memory.createdAt} />
			</p>
		{/if}
	</div>
	<div class="rounded-lg border border-destructive/40 p-4">
		<p class="text-xs tracking-wide text-destructive uppercase">The run says</p>
		<blockquote class="border-l-2 border-destructive/30 pl-4">{refusal.claim}</blockquote>
		{#if refusal.correction}
			<p class="mt-3 text-xs tracking-wide text-muted-foreground uppercase">Should instead be</p>
			<p class="mt-1 font-medium">{refusal.correction}</p>
		{/if}
	</div>

	<DecisionBar>
		{#snippet note()}
			An ack replaces the memory with the correction, or removes it; a rejection needs a reason and
			keeps it.
		{/snippet}
		<form
			class="flex items-center gap-2"
			onsubmit={(e) => {
				e.preventDefault();
				if (rejectNote.trim())
					void act(
						qc,
						() => refusalsApi.reject(refusal.id, rejectNote.trim()),
						'Refusal rejected: the memory stays.'
					);
			}}
		>
			<input
				bind:value={rejectNote}
				placeholder="Why it stays"
				class="h-9 w-56 rounded-lg border bg-background px-3 text-sm placeholder:text-muted-foreground"
			/>
			<Button type="submit" variant="ghost" disabled={!rejectNote.trim()}>Reject</Button>
		</form>
		<Button
			variant="outline"
			onclick={() =>
				void act(
					qc,
					() => refusalsApi.ack(refusal.id),
					refusal.correction ? 'Memory corrected.' : 'Memory removed.'
				)}
		>
			Ack the refusal
		</Button>
	</DecisionBar>
</div>
