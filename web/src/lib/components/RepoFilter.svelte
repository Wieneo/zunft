<script lang="ts">
	import * as Popover from '#lib/components/ui/popover/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import ChevronDown from '@lucide/svelte/icons/chevron-down';
	import { filtering, only, repoFilter, showAll, shows, toggle } from '#lib/inbox-filter.svelte.js';
	import { cn } from '#lib/utils.js';

	// The Inbox's repository filter: tick repositories off to hide them, or show only one.
	let { counts }: { counts: Map<string, number> } = $props();

	const none = 'Not about one repository';
	let search = $state('');
	const names = $derived(
		[...counts.keys()]
			.filter((r) => (r || none).toLowerCase().includes(search.trim().toLowerCase()))
			.sort((a, b) => (a === '' ? 1 : b === '' ? -1 : a.localeCompare(b)))
	);
	const label = $derived.by(() => {
		if (!filtering()) return 'All repositories';
		if (repoFilter.mode === 'only') {
			return repoFilter.repos.length === 1
				? `Only ${repoFilter.repos[0] || none.toLowerCase()}`
				: `Only ${repoFilter.repos.length} repositories`;
		}
		return `${repoFilter.repos.length} hidden`;
	});
</script>

<Popover.Root>
	<Popover.Trigger
		class={cn(
			'flex h-9 max-w-64 items-center gap-1.5 rounded-full border px-3.5 text-sm transition-colors hover:bg-muted',
			filtering() && 'border-primary bg-secondary font-medium text-primary'
		)}
	>
		<span class="truncate">{label}</span>
		<ChevronDown class="size-4 shrink-0" />
	</Popover.Trigger>
	<Popover.Content align="end" class="w-80 p-0">
		<div class="flex items-center justify-between border-b px-3 py-2.5">
			<span class="text-sm font-semibold">Repositories</span>
			<button
				type="button"
				class="text-sm text-primary hover:underline disabled:text-muted-foreground disabled:no-underline"
				disabled={!filtering()}
				onclick={showAll}
			>
				Show all
			</button>
		</div>
		{#if counts.size > 8}
			<div class="border-b p-2">
				<Input bind:value={search} placeholder="Find a repository" aria-label="Find a repository" />
			</div>
		{/if}
		<ul class="max-h-80 overflow-y-auto py-1">
			{#each names as repo (repo)}
				<li class="group flex items-center gap-2 px-3 py-1.5 hover:bg-muted">
					<label class="flex min-w-0 flex-1 cursor-pointer items-center gap-2.5 text-sm">
						<input
							type="checkbox"
							class="size-4 shrink-0 accent-primary"
							checked={shows(repo)}
							onchange={() => toggle(repo)}
						/>
						{#if repo === ''}
							<span class="min-w-0 truncate text-muted-foreground italic">{none}</span>
						{:else}
							<!-- The repository's own name first: group paths make long names look alike. -->
							<span class="flex min-w-0 flex-col leading-tight" title={repo}>
								<span class="truncate">{repo.slice(repo.lastIndexOf('/') + 1)}</span>
								{#if repo.includes('/')}
									<span class="truncate text-xs text-muted-foreground">
										{repo.slice(0, repo.lastIndexOf('/'))}
									</span>
								{/if}
							</span>
						{/if}
						<span class="ml-auto text-xs text-muted-foreground tabular-nums">
							{counts.get(repo)}
						</span>
					</label>
					<button
						type="button"
						class="rounded px-1.5 text-xs text-primary opacity-0 group-focus-within:opacity-100 group-hover:opacity-100 hover:underline focus-visible:opacity-100"
						onclick={() => only(repo)}
					>
						Only
					</button>
				</li>
			{:else}
				<li class="px-3 py-2 text-sm text-muted-foreground">No repository matches.</li>
			{/each}
		</ul>
	</Popover.Content>
</Popover.Root>
