<script lang="ts">
	import type { Snippet } from 'svelte';
	import { resolve } from '$app/paths';
	import ArrowRight from '@lucide/svelte/icons/arrow-right';
	import Head from '#lib/components/Head.svelte';
	import DependencyRequestDetail from '#lib/components/DependencyRequestDetail.svelte';
	import { agentOf } from '#lib/agents.js';
	import type { DependencyRequest } from '#lib/api/client.js';

	// A dependency request that no open case lists (D125): its run belongs to none (the Indexer's,
	// an audit), or its case ended. It opens with why it stands on its own and what the decision
	// is good for, then the request as a case shows it. Work shows it in its pane; where the
	// window is too narrow for the pane, it has a page of its own.
	let {
		item,
		as = 'h2',
		keys = false,
		kicker
	}: { item: DependencyRequest; as?: 'h1' | 'h2'; keys?: boolean; kicker?: Snippet } = $props();
</script>

<div class="px-(--pad,0px) pb-4">
	<Head
		title="Dependencies for {item.repo}"
		{as}
		standing={{ text: 'Waits for a decision', state: 'you' }}
		{kicker}
	>
		{#snippet meta()}
			{#if item.workItemId}
				Its task's case has ended, so no open case lists it.
			{:else}
				The {agentOf(item.role).name}'s run belongs to no open case and went on without it.
			{/if}
			Approved, later runs in {item.repo} start with what the command installs.
		{/snippet}
		{#snippet actions()}
			<a
				href={resolve('/(app)/guild/runs/[id]', { id: item.runId })}
				class="flex items-center gap-1 font-semibold text-primary hover:underline"
			>
				Open the run <ArrowRight class="size-3.5" />
			</a>
		{/snippet}
	</Head>
</div>
<div class="flex flex-1 flex-col">
	<DependencyRequestDetail {item} {keys} />
</div>
