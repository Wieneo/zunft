<script lang="ts">
	import { createQuery, useQueryClient } from '@tanstack/svelte-query';
	import { resolve } from '$app/paths';
	import Search from '@lucide/svelte/icons/search';
	import * as Tabs from '#lib/components/ui/tabs/index.js';
	import { Button, buttonVariants } from '#lib/components/ui/button/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import { Textarea } from '#lib/components/ui/textarea/index.js';
	import PageHeader from '#lib/components/PageHeader.svelte';
	import MemoryEntryCard from '#lib/components/MemoryEntryCard.svelte';
	import MemoryDialogs, { type DialogKind } from '#lib/components/MemoryDialogs.svelte';
	import type { MemoryEntry } from '#lib/api/client.js';
	import { approvalsSummaryQuery, memoryQuery, type MemoryView } from '#lib/queries.js';
	import { act, memoryApi } from '#lib/memory.js';

	// One tab per scope, widest last, then the review queue.
	const tabs: { value: MemoryView; label: string; noun: string; hint: string }[] = [
		{
			value: 'personal',
			label: 'Personal',
			noun: 'personal memory',
			hint: 'Visible only to you, including in your OpenCode and Crush sessions. Not available to agents.'
		},
		{
			value: 'repo',
			label: 'Repos and services',
			noun: 'repo and service memory',
			hint: 'Used by agents working on that repo or service.'
		},
		{
			value: 'team',
			label: 'Team',
			noun: 'team memory',
			hint: 'Used by all agent runs for the team.'
		},
		{
			value: 'global',
			label: 'Global',
			noun: 'global memory',
			hint: 'Used by everyone on this Zunft.'
		},
		{
			value: 'review',
			label: 'To review',
			noun: 'proposed memories',
			hint: 'Proposed shared memories. Agents use them after another team member confirms them.'
		}
	];

	const qc = useQueryClient();
	let view = $state<MemoryView>('personal');
	const tab = $derived(tabs.find((t) => t.value === view) ?? tabs[0]);

	let search = $state('');
	let q = $state('');
	let debounce: ReturnType<typeof setTimeout> | undefined;
	$effect(() => {
		const next = search.trim();
		clearTimeout(debounce);
		debounce = setTimeout(() => (q = next), 250);
	});

	const list = createQuery(() => memoryQuery(view, q));
	const summary = createQuery(() => approvalsSummaryQuery());

	let dialogEntry = $state<MemoryEntry | null>(null);
	let dialog = $state<DialogKind | null>(null);
	const open = (e: MemoryEntry) => (k: DialogKind) => {
		dialogEntry = e;
		dialog = k;
	};

	let draft = $state('');
	async function add(e: SubmitEvent) {
		e.preventDefault();
		if (await act(qc, () => memoryApi.propose(draft), 'Added to personal memory.')) draft = '';
	}
</script>

<div class="max-w-5xl">
	<PageHeader
		title="Memory"
		description="Knowledge recorded by agents and engineers. Agents use shared memories only after confirmation."
	>
		{#snippet actions()}
			<a href={resolve('/(app)/tokens')} class={buttonVariants({ variant: 'outline', size: 'sm' })}>
				Connect OpenCode or Crush
			</a>
		{/snippet}
	</PageHeader>

	<div class="flex flex-col gap-4">
		<div class="flex flex-wrap items-center justify-between gap-3">
			<Tabs.Root
				bind:value={view}
				class="max-w-full min-w-0 max-sm:[scrollbar-width:none] max-sm:overflow-x-auto max-sm:overflow-y-hidden"
			>
				<Tabs.List>
					{#each tabs as t (t.value)}
						<Tabs.Trigger value={t.value}>
							{t.label}
							{#if t.value === 'review' && summary.data?.memory}
								<span
									class="ml-1.5 rounded-full bg-attention px-1.5 text-xs font-semibold text-attention-foreground"
								>
									{summary.data.memory}
								</span>
							{/if}
						</Tabs.Trigger>
					{/each}
				</Tabs.List>
			</Tabs.Root>
			<div class="relative w-full sm:w-72">
				<Search
					class="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground"
					aria-hidden="true"
				/>
				<Label for="mem-search" class="sr-only">Search {tab.noun}</Label>
				<Input
					id="mem-search"
					type="search"
					class="pl-8"
					bind:value={search}
					placeholder="Search {tab.noun}"
				/>
			</div>
		</div>

		<p class="text-sm text-muted-foreground">{tab.hint}</p>

		{#if view === 'personal'}
			<form class="flex flex-col gap-3 rounded-xl border bg-card p-5" onsubmit={add}>
				<Label for="mem-new">Add to personal memory</Label>
				<Textarea
					id="mem-new"
					bind:value={draft}
					rows={2}
					maxlength={4000}
					placeholder="One self-contained fact, e.g. “Run make dev-services before the integration tests”"
				/>
				<div class="flex flex-wrap items-center justify-between gap-3">
					<span class="text-xs text-muted-foreground">
						Stored as written. Use Share to propose it to the team.
					</span>
					<Button type="submit" size="sm" disabled={!draft.trim()}>Add</Button>
				</div>
			</form>
		{/if}

		{#each list.data ?? [] as e (e.id)}
			<div class="rounded-xl border bg-card p-5">
				<MemoryEntryCard entry={e} open={open(e)} />
			</div>
		{:else}
			<p class="rounded-xl border border-dashed p-8 text-center text-muted-foreground">
				{#if list.isPending}
					Loading…
				{:else if q}
					No results for “{q}”.
				{:else if view === 'personal'}
					No personal memories.
				{:else if view === 'review'}
					No memories pending review.
				{:else}
					No confirmed memories in this scope.
				{/if}
			</p>
		{/each}

		{#if view !== 'personal' && view !== 'review'}
			<p class="text-sm text-muted-foreground">Shared memories expire unless confirmed again.</p>
		{/if}
	</div>
</div>

<MemoryDialogs entry={dialogEntry} bind:kind={dialog} />
