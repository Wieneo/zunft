<script lang="ts">
	import { useQueryClient } from '@tanstack/svelte-query';
	import { Badge } from '#lib/components/ui/badge/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import type { MemoryEntry } from '#lib/api/client.js';
	import { act, memoryApi, scopeLabel, sourceLinks } from '#lib/memory.js';
	import { timeAgo } from '#lib/format.js';
	import type { DialogKind } from '#lib/components/MemoryDialogs.svelte';

	// A memory entry with the actions that fit its scope and state.
	let {
		entry,
		open,
		large = false
	}: { entry: MemoryEntry; open: (kind: DialogKind) => void; large?: boolean } = $props();

	const qc = useQueryClient();
	const personal = $derived(entry.scope === 'personal');
	const ownProposal = $derived(entry.status === 'proposed' && entry.mine);
	const links = $derived(sourceLinks(entry));
</script>

<article class="flex flex-col gap-3">
	<div class="flex flex-wrap items-center gap-2 text-sm text-muted-foreground">
		<Badge variant="secondary">{scopeLabel(entry)}</Badge>
		<span>
			{#if personal}
				Added{entry.source ? ` via ${entry.source}` : ''} · {timeAgo(entry.createdAt)}
			{:else}
				{entry.status === 'proposed' ? 'Proposed' : 'Added'} by {entry.proposedBy.name}{entry.source
					? ` via ${entry.source}`
					: ''} · {timeAgo(entry.createdAt)}
			{/if}
		</span>
	</div>
	<p class={large ? 'text-lg leading-relaxed' : 'leading-relaxed'}>{entry.content}</p>
	{#if links.length}
		<p class="flex flex-wrap gap-x-3 text-sm text-muted-foreground">
			Source:
			{#each links as l (l.href)}
				<a href={l.href} target="_blank" rel="external noopener noreferrer" class="underline">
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
	{#if entry.status === 'confirmed' && entry.reviewedBy}
		<p class="text-sm text-muted-foreground">
			Confirmed by {entry.reviewedBy}{entry.expiresAt
				? ` · expires ${new Date(entry.expiresAt).toLocaleDateString('en-GB', { dateStyle: 'medium' })}`
				: ''}
		</p>
	{/if}
	{#if ownProposal}
		<p class="text-sm font-medium text-warning">You cannot confirm a memory you proposed.</p>
	{/if}
	<div class="flex flex-wrap gap-2">
		{#if personal}
			<Button size="sm" variant="outline" onclick={() => open('edit')}>Edit</Button>
			<Button size="sm" variant="outline" onclick={() => open('share')}>Share…</Button>
			<Button
				size="sm"
				variant="ghost"
				class="text-destructive"
				onclick={() => act(qc, () => memoryApi.remove(entry.id), 'Memory deleted.')}
			>
				Delete
			</Button>
		{:else if entry.status === 'proposed'}
			<Button
				size="sm"
				disabled={ownProposal}
				onclick={() => act(qc, () => memoryApi.confirm(entry.id), 'Memory confirmed.')}
			>
				Confirm
			</Button>
			<Button size="sm" variant="outline" onclick={() => open('edit')}>Edit</Button>
			<Button size="sm" variant="outline" onclick={() => open('reject')}>Reject…</Button>
		{:else}
			<Button
				size="sm"
				variant="outline"
				onclick={() => act(qc, () => memoryApi.confirm(entry.id), 'Confirmation renewed.')}
			>
				Confirm again
			</Button>
			<Button size="sm" variant="outline" onclick={() => open('edit')}>Edit</Button>
		{/if}
	</div>
</article>
