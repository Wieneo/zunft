<script lang="ts">
	import { page } from '$app/state';
	import type { ResolvedPathname } from '$app/types';
	import { cn } from '#lib/utils.js';

	// The pages of one area (Knowledge, Guild), as a row of links above the page.
	let {
		label,
		items,
		vertical = false
	}: {
		label: string;
		items: { label: string; href: ResolvedPathname; exact?: boolean; count?: number }[];
		vertical?: boolean;
	} = $props();

	const isActive = (i: { href: string; exact?: boolean }) =>
		i.exact ? page.url.pathname === i.href : page.url.pathname.startsWith(i.href);
</script>

<nav aria-label={label} class={cn('flex gap-1', vertical ? 'flex-col' : 'mb-6 flex-wrap')}>
	{#each items as i (i.href)}
		<a
			href={i.href}
			aria-current={isActive(i) ? 'page' : undefined}
			class={cn(
				'rounded-[0.65rem] px-3 py-1.5 text-sm transition-colors',
				vertical && 'px-3 py-2 text-[15px]',
				isActive(i)
					? 'bg-secondary font-semibold text-primary'
					: 'text-foreground/75 hover:bg-muted hover:text-foreground'
			)}
		>
			{i.label}
			{#if i.count}
				<span
					class="ml-1 rounded-full bg-attention px-1.5 text-xs font-semibold text-attention-foreground tabular-nums"
				>
					{i.count}<span class="sr-only"> waiting</span>
				</span>
			{/if}
		</a>
	{/each}
</nav>
