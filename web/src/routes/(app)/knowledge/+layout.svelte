<script lang="ts">
	import { page } from '$app/state';
	import { resolve } from '$app/paths';
	import SubNav from '#lib/components/SubNav.svelte';
	import type { LayoutProps } from './$types';

	let { children }: LayoutProps = $props();

	const items = [
		{ label: 'Map', href: resolve('/(app)/knowledge'), exact: true },
		{ label: 'Repositories', href: resolve('/(app)/knowledge/repos') },
		{ label: 'Services', href: resolve('/(app)/knowledge/services') },
		{ label: 'Team memory', href: resolve('/(app)/knowledge/memory') },
		{ label: 'Jira', href: resolve('/(app)/knowledge/jira') },
		{ label: 'Findings', href: resolve('/(app)/knowledge/findings') },
		{ label: 'Consults', href: resolve('/(app)/knowledge/consults') }
	];
	// A repository's page opens with its own band instead.
	const detail = $derived(page.route.id?.startsWith('/(app)/knowledge/repos/') ?? false);
</script>

{#if !detail}<SubNav label="Knowledge" {items} />{/if}
{@render children()}
