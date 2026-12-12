<script lang="ts">
	import { page } from '$app/state';
	import { resolve } from '$app/paths';
	import SubNav from '#lib/components/SubNav.svelte';
	import type { LayoutProps } from './$types';

	let { children }: LayoutProps = $props();

	const items = [
		{ label: 'Map', href: resolve('/(app)/knowledge'), exact: true },
		{ label: 'Repositories', href: resolve('/(app)/knowledge/repos') },
		{ label: 'Team memory', href: resolve('/(app)/knowledge/memory') },
		{ label: 'Jira', href: resolve('/(app)/knowledge/jira') },
		{ label: 'Findings', href: resolve('/(app)/knowledge/findings') },
		{ label: 'Consults', href: resolve('/(app)/knowledge/consults') }
	];
	// A repository's page opens with its own band instead.
	const detail = $derived(page.route.id?.startsWith('/(app)/knowledge/repos/') ?? false);
</script>

{#if detail}
	{@render children()}
{:else}
	<SubNav label="Knowledge" {items} />
	<!-- For a page that fills the window: the row above is 2.75rem tall and leaves 1.5rem. -->
	<div class="contents" style="--above: 2.75rem; --fill-top: 1.5rem">{@render children()}</div>
{/if}
