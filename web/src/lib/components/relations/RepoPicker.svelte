<script lang="ts">
	import * as Popover from '#lib/components/ui/popover/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import ChevronDown from '@lucide/svelte/icons/chevron-down';
	import X from '@lucide/svelte/icons/x';
	import { shortName } from '#lib/relations.js';
	import { cn } from '#lib/utils.js';

	// Picks a repository by name from many: a search box over the list, the repository's own name
	// first, its group below. A chosen repository can be let go again with the ✕ in the trigger;
	// `onclear` is for callers that keep the value somewhere (like the address), where setting the
	// value alone would not reach it.
	let {
		repos,
		value = $bindable(null),
		placeholder = 'Pick a repository',
		label,
		onpick,
		onclear,
		class: className = ''
	}: {
		repos: { id: string; name: string }[];
		value?: string | null;
		placeholder?: string;
		label: string;
		onpick?: (id: string) => void;
		onclear?: () => void;
		class?: string;
	} = $props();

	let open = $state(false);
	let search = $state('');
	const chosen = $derived(repos.find((r) => r.id === value) ?? null);
	const matches = $derived.by(() => {
		const q = search.trim().toLowerCase();
		const list = q ? repos.filter((r) => r.name.toLowerCase().includes(q)) : repos;
		// The repository named exactly first, then those whose own name starts with it.
		const rank = (n: string) => {
			const own = shortName(n).toLowerCase();
			return own === q ? 0 : own.startsWith(q) ? 1 : 2;
		};
		return [...list]
			.sort((a, b) => rank(a.name) - rank(b.name) || a.name.localeCompare(b.name))
			.slice(0, 60);
	});

	function pick(id: string) {
		value = id;
		open = false;
		search = '';
		onpick?.(id);
	}
	function clear() {
		value = null;
		onclear?.();
	}
</script>

<Popover.Root bind:open>
	<Popover.Trigger
		aria-label={label}
		class={cn(
			'flex h-9 min-w-0 items-center justify-between gap-2 rounded-md border bg-background px-3 text-left text-sm hover:bg-muted',
			className
		)}
	>
		<span class={cn('truncate', !chosen && 'text-muted-foreground')}>
			{chosen ? shortName(chosen.name) : placeholder}
		</span>
		{#if chosen}
			<button
				type="button"
				aria-label="Clear the repository"
				class="shrink-0 rounded p-0.5 text-muted-foreground transition-colors hover:text-destructive"
				onclick={(e) => {
					e.stopPropagation();
					e.preventDefault();
					clear();
				}}
			>
				<X class="size-4" />
			</button>
		{/if}
		<ChevronDown class="size-4 shrink-0 text-muted-foreground" />
	</Popover.Trigger>
	<Popover.Content align="start" class="w-80 p-0">
		<div class="border-b p-2">
			<Input
				bind:value={search}
				placeholder="Find a repository"
				aria-label="Find a repository"
				onkeydown={(e) => {
					if (e.key === 'Enter' && matches[0]) {
						e.preventDefault();
						pick(matches[0].id);
					}
				}}
			/>
		</div>
		<ul class="max-h-72 overflow-y-auto py-1">
			{#each matches as r (r.id)}
				<li>
					<button
						type="button"
						class={cn(
							'flex w-full flex-col px-3 py-1.5 text-left leading-tight hover:bg-muted',
							r.id === value && 'bg-secondary'
						)}
						onclick={() => pick(r.id)}
					>
						<span class="truncate text-sm">{shortName(r.name)}</span>
						{#if r.name.includes('/')}
							<span class="truncate text-xs text-muted-foreground">
								{r.name.slice(0, r.name.lastIndexOf('/'))}
							</span>
						{/if}
					</button>
				</li>
			{:else}
				<li class="px-3 py-2 text-sm text-muted-foreground">No repository matches.</li>
			{/each}
		</ul>
	</Popover.Content>
</Popover.Root>
