<script lang="ts">
	import { page } from '$app/state';
	import type { ResolvedPathname } from '$app/types';
	import { cn } from '#lib/utils.js';

	// The pages of one area (Knowledge, Guild), as a row under the top bar with a line across the
	// window; `vertical` lists them beside the page instead (Settings).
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

<nav
	aria-label={label}
	class={cn('flex', vertical ? 'flex-col gap-1' : 'bleed-x -mt-7 mb-6 flex-wrap gap-x-6 border-b')}
>
	{#each items as i (i.href)}
		<a
			href={i.href}
			aria-current={isActive(i) ? 'page' : undefined}
			class={cn(
				'transition-colors',
				vertical
					? 'rounded-[0.65rem] px-3 py-2 text-[15px]'
					: '-mb-px flex h-11 items-center gap-1.5 border-b-2 text-sm',
				isActive(i)
					? vertical
						? 'bg-secondary font-semibold text-secondary-foreground'
						: 'border-foreground font-semibold'
					: vertical
						? 'text-foreground/75 hover:bg-muted hover:text-foreground'
						: 'border-transparent font-medium text-muted-foreground hover:text-foreground'
			)}
		>
			{i.label}
			{#if i.count}
				<span
					class="rounded-full bg-attention px-1.5 text-xs leading-[18px] font-semibold text-attention-foreground tabular-nums"
				>
					{i.count}<span class="sr-only"> waiting</span>
				</span>
			{/if}
		</a>
	{/each}
</nav>
