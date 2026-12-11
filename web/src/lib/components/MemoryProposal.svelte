<script lang="ts">
	import { useQueryClient } from '@tanstack/svelte-query';
	import { Button } from '#lib/components/ui/button/index.js';
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import MemoryDialogs, { type DialogKind } from '#lib/components/MemoryDialogs.svelte';
	import type { MemoryEntry } from '#lib/api/client.js';
	import { act, memoryApi, scopeLabel, sourceLinks } from '#lib/memory.js';
	import { timeAgo } from '#lib/format.js';

	// A proposed shared memory: a second engineer confirms, edits or rejects it before agents use
	// it.
	let { entry, role = '' }: { entry: MemoryEntry; role?: string } = $props();

	const qc = useQueryClient();
	let dialog = $state<DialogKind | null>(null);
</script>

<header class="sticky top-0 z-10 border-b bg-card/95 px-6 py-5 backdrop-blur">
	<div class="flex items-center gap-2.5 text-sm text-muted-foreground">
		{#if role}<AgentBadge {role} size="sm" />{/if}
		<span class="min-w-0">
			<span class="font-semibold text-foreground">{entry.proposedBy.name}</span> proposed a
			{scopeLabel(entry).toLowerCase()} memory{entry.source ? ` from ${entry.source}` : ''}
		</span>
		<span class="ml-auto shrink-0">{timeAgo(entry.createdAt)}</span>
	</div>
	<div class="mt-4 flex flex-wrap gap-2">
		<Button
			disabled={entry.mine}
			onclick={() => act(qc, () => memoryApi.confirm(entry.id), 'Memory confirmed.')}
		>
			Keep in memory
		</Button>
		<Button variant="outline" onclick={() => (dialog = 'edit')}>Edit</Button>
		<Button variant="ghost" onclick={() => (dialog = 'reject')}>Reject</Button>
	</div>
	{#if entry.mine}
		<p class="mt-2 text-xs font-medium text-warning">
			You proposed it, so a second engineer confirms it.
		</p>
	{/if}
</header>
<div class="flex flex-col gap-4 px-6 py-5">
	<blockquote class="rounded-xl bg-muted px-5 py-4 text-lg leading-relaxed">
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
	<p class="text-sm text-muted-foreground">
		Once confirmed, agents and tools use it. It expires unless someone confirms it again.
	</p>
</div>

<MemoryDialogs {entry} bind:kind={dialog} />
