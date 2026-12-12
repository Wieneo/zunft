<script lang="ts">
	import { useQueryClient } from '@tanstack/svelte-query';
	import { Button } from '#lib/components/ui/button/index.js';
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import DecisionBar from '#lib/components/DecisionBar.svelte';
	import Ago from '#lib/components/Ago.svelte';
	import MemoryDialogs, { type DialogKind } from '#lib/components/MemoryDialogs.svelte';
	import type { MemoryEntry } from '#lib/api/client.js';
	import { act, memoryApi, scopeLabel, sourceLinks } from '#lib/memory.js';

	// A proposed shared memory: a second engineer confirms, edits or rejects it before agents use
	// it.
	let { entry, role = '' }: { entry: MemoryEntry; role?: string } = $props();

	const qc = useQueryClient();
	let dialog = $state<DialogKind | null>(null);
</script>

<div class="flex flex-1 flex-col gap-5 px-(--pad,0px) pt-6">
	<p class="flex items-center gap-2.5 text-[13px] leading-5 text-muted-foreground">
		{#if role}<AgentBadge {role} size="sm" />{/if}
		<span class="min-w-0">
			<span class="font-medium text-foreground">{entry.proposedBy.name}</span> proposed a
			{scopeLabel(entry).toLowerCase()} memory{entry.source ? ` from ${entry.source}` : ''},
			<Ago at={entry.createdAt} />
		</span>
	</p>
	<blockquote class="border-l-2 border-primary/40 pl-4 text-lg leading-8 font-medium">
		{entry.content}
	</blockquote>
	{#if sourceLinks(entry).length}
		<p class="flex flex-wrap gap-x-3 text-sm text-muted-foreground">
			Check it against the source:
			{#each sourceLinks(entry) as l (l.href)}
				<a
					href={l.href}
					target="_blank"
					rel="external noopener noreferrer"
					class="text-primary underline"
				>
					{l.label}
				</a>
			{/each}
		</p>
	{/if}
	{#if entry.sharedFrom}
		<p class="text-sm text-muted-foreground">
			Shared from {entry.proposedBy.name}'s personal memory.
		</p>
	{/if}

	<DecisionBar>
		{#snippet note()}
			{#if entry.mine}
				<span class="font-medium text-warning">
					You proposed it, so a second engineer confirms it.
				</span>
			{:else}
				Once confirmed, agents and tools use it. It expires unless someone confirms it again.
			{/if}
		{/snippet}
		<Button variant="ghost" onclick={() => (dialog = 'reject')}>Reject</Button>
		<Button variant="outline" onclick={() => (dialog = 'edit')}>Edit</Button>
		<Button
			disabled={entry.mine}
			onclick={() => act(qc, () => memoryApi.confirm(entry.id), 'Memory confirmed.')}
		>
			Keep in memory
		</Button>
	</DecisionBar>
</div>

<MemoryDialogs {entry} bind:kind={dialog} />
