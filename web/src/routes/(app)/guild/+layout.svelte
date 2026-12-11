<script lang="ts">
	import { page } from '$app/state';
	import { resolve } from '$app/paths';
	import SubNav from '#lib/components/SubNav.svelte';
	import type { LayoutProps } from './$types';

	let { children }: LayoutProps = $props();

	const items = [
		{ label: 'Agents', href: resolve('/(app)/guild'), exact: true },
		{ label: 'Runs', href: resolve('/(app)/guild/runs'), exact: true },
		{ label: 'Model capacity', href: resolve('/(app)/guild/capacity') }
	];
	// A run's page opens with its own band instead.
	const detail = $derived(page.route.id === '/(app)/guild/runs/[id]');
</script>

{#if !detail}<SubNav label="Guild" {items} />{/if}
{@render children()}
