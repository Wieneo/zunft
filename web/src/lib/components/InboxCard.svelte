<script lang="ts">
	import { resolve } from '$app/paths';
	import type { ResolvedPathname } from '$app/types';
	import { buttonVariants } from '#lib/components/ui/button/index.js';
	import MessageSquare from '@lucide/svelte/icons/message-square';
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import { agentOf } from '#lib/agents.js';
	import { kindLabels, type InboxEntry } from '#lib/inbox.svelte.js';
	import { timeAgo } from '#lib/format.js';

	// One thing waiting for a person, as a card on the home page. The decision itself happens in
	// the Inbox, where the whole item shows.
	let { entry }: { entry: InboxEntry } = $props();

	const who = $derived.by(() => {
		switch (entry.kind) {
			case 'change':
				return 'Engineer wants to push a branch';
			case 'fix':
				return entry.item.automatic
					? 'Engineer fixed a finding on its own'
					: 'Engineer fixed a finding';
			case 'review':
				return 'QA reviewed a pull request';
			case 'memory':
				return `${entry.item.proposedBy.name} proposed a memory`;
			case 'question':
				return 'An agent wants to ask an external model';
			case 'ask':
				return 'The Engineer has a question';
			case 'dependencies':
				return `${agentOf(entry.role).name} needs dependencies`;
			case 'catalog':
				return 'Indexer guessed a catalog fact';
			case 'handled':
				return 'Compactor found a finding handled elsewhere';
			case 'finding':
				return `${entry.role ? agentOf(entry.role).name : 'Zunft'} found a risk`;
		}
	});
	// The Inbox, with this item selected.
	const href = $derived(`${resolve('/(app)/inbox')}?item=${entry.id}` as ResolvedPathname);
	const action = $derived(
		entry.kind === 'change' || entry.kind === 'fix'
			? 'Review the change'
			: entry.kind === 'review'
				? 'Check the review'
				: entry.kind === 'finding'
					? 'Look at it'
					: 'Decide'
	);
</script>

<article class="flex flex-col gap-3 rounded-2xl border p-5 shadow-xs">
	<div class="flex items-center gap-2.5 text-sm text-muted-foreground">
		{#if entry.role}
			<AgentBadge role={entry.role} size="sm" />
		{:else}
			<span class="grid size-7 place-items-center rounded-lg bg-foreground text-background">
				<MessageSquare class="size-4" />
			</span>
		{/if}
		<span class="min-w-0 truncate">
			<span class="font-semibold text-foreground">{kindLabels[entry.kind]}</span> · {who}
		</span>
		<span class="ml-auto shrink-0">{timeAgo(entry.at)}</span>
	</div>
	{#if entry.kind === 'memory'}
		<blockquote class="rounded-xl bg-muted px-4 py-3 text-[17px]">
			<span class="line-clamp-3">{entry.title}</span>
		</blockquote>
	{:else}
		<h3 class="line-clamp-2 text-lg leading-snug font-semibold">{entry.title}</h3>
	{/if}
	{#if entry.sub}
		<p class="truncate text-sm text-muted-foreground">{entry.sub}</p>
	{/if}
	<div>
		<a {href} class={buttonVariants({ class: 'rounded-xl' })}>
			{action}
		</a>
	</div>
</article>
