<script lang="ts">
	import { resolve } from '$app/paths';
	import SubNav from '#lib/components/SubNav.svelte';
	import type { LayoutProps } from './$types';

	let { children }: LayoutProps = $props();

	const items = [
		{ label: 'Sources', href: resolve('/(app)/settings/sources') },
		{ label: 'Internal names', href: resolve('/(app)/settings/names') },
		{ label: 'Audit log', href: resolve('/(app)/settings/audit') },
		{ label: 'Danger zone', href: resolve('/(app)/settings/danger-zone') }
	];
</script>

<div class="flex flex-wrap items-start gap-x-10 gap-y-6">
	<div class="flex min-w-0 flex-[1_1_200px] flex-col gap-3 md:max-w-56">
		<div class="flex flex-col px-3">
			<span class="font-display text-[1.4rem] font-bold">Settings</span>
			<span class="text-sm text-muted-foreground">For the whole team</span>
		</div>
		<SubNav label="Settings" {items} vertical />
	</div>
	<div class="min-w-0 flex-[999_1_560px]">
		{@render children()}
	</div>
</div>
