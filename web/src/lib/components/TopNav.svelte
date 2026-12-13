<script lang="ts">
	import { page } from '$app/state';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { useQueryClient } from '@tanstack/svelte-query';
	import * as DropdownMenu from '#lib/components/ui/dropdown-menu/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import Plus from '@lucide/svelte/icons/plus';
	import Settings from '@lucide/svelte/icons/settings';
	import KeyRound from '@lucide/svelte/icons/key-round';
	import LogOut from '@lucide/svelte/icons/log-out';
	import Logo from '#lib/components/Logo.svelte';
	import { api, type User } from '#lib/api/client.js';
	import { navCounts } from '#lib/counts.svelte.js';
	import { openNewCase } from '#lib/new-case.svelte.js';
	import { cn } from '#lib/utils.js';

	let { me }: { me: User } = $props();

	const qc = useQueryClient();
	const count = navCounts();

	// Work holds every case and what waits for people in it; Chat is where a person asks the
	// model, with what Zunft knows in its reach (D117); Knowledge is what agents know; the Guild
	// the agents themselves (D101). Only Work carries a count here: what waits in Knowledge shows
	// once, on its own row of pages.
	const items = $derived([
		{ label: 'Work', href: resolve('/(app)/work'), count: count.decisions },
		{ label: 'Chat', href: resolve('/(app)/chat'), count: 0 },
		{ label: 'Knowledge', href: resolve('/(app)/knowledge'), count: 0 },
		{ label: 'Guild', href: resolve('/(app)/guild'), count: 0 }
	]);
	const isActive = (href: string) => page.url.pathname.startsWith(href);

	const initials = $derived(
		me.displayName
			.split(/\s+/)
			.map((w) => w[0])
			.join('')
			.slice(0, 2)
			.toUpperCase()
	);

	async function logout() {
		await api.POST('/api/auth/logout');
		qc.clear();
		void goto(resolve('/login'));
	}
</script>

<header class="sticky top-0 z-30 border-b bg-background/95 backdrop-blur">
	<div class="flex min-h-(--bar) flex-wrap items-center gap-x-5 gap-y-2 px-(--gx) max-sm:py-2">
		<a href={resolve('/(app)/work')} class="flex items-center gap-2">
			<Logo class="size-7" />
			<span class="font-display text-[19px] font-bold tracking-tight">Zunft</span>
		</a>
		<nav aria-label="Main" class="flex gap-0.5 max-sm:order-last max-sm:basis-full">
			{#each items as item (item.label)}
				<a
					href={item.href}
					aria-current={isActive(item.href) ? 'page' : undefined}
					class={cn(
						'flex h-8 shrink-0 items-center gap-2 rounded-lg px-3 text-sm transition-colors',
						isActive(item.href)
							? 'bg-secondary font-semibold text-secondary-foreground'
							: 'hover:bg-muted'
					)}
				>
					{item.label}
					{#if item.count}
						<span
							class="rounded-full bg-attention px-1.5 text-xs leading-[18px] font-semibold text-attention-foreground tabular-nums"
						>
							{item.count}
							<span class="sr-only">decisions waiting</span>
						</span>
					{/if}
				</a>
			{/each}
		</nav>
		<div class="flex-1"></div>
		<Button onclick={() => openNewCase()} class="h-[34px] rounded-[9px] px-3 text-[13px]">
			<Plus strokeWidth={2.4} /> <span class="max-sm:sr-only">New case</span>
		</Button>
		<!-- The team's settings: they apply to everyone, so they aren't under the avatar. -->
		<a
			href={resolve('/(app)/settings/sources')}
			aria-current={isActive(resolve('/(app)/settings')) ? 'page' : undefined}
			aria-label="Settings for the team"
			title="Settings for the team"
			class={cn(
				'grid size-[34px] place-items-center rounded-[9px] transition-colors',
				isActive(resolve('/(app)/settings'))
					? 'bg-secondary text-secondary-foreground'
					: 'text-muted-foreground hover:bg-muted hover:text-foreground'
			)}
		>
			<Settings class="size-[18px]" />
		</a>
		<DropdownMenu.Root>
			<DropdownMenu.Trigger
				aria-label="Your account"
				class={cn(
					'grid size-[34px] place-items-center rounded-full bg-foreground text-xs font-semibold text-background',
					isActive(resolve('/(app)/tokens')) && 'ring-4 ring-secondary'
				)}
			>
				{initials}
			</DropdownMenu.Trigger>
			<DropdownMenu.Content align="end" class="w-60">
				<DropdownMenu.Label class="flex flex-col font-normal">
					<span class="font-medium">{me.displayName}</span>
					<span class="truncate text-xs text-muted-foreground">{me.email}</span>
				</DropdownMenu.Label>
				<DropdownMenu.Separator />
				<DropdownMenu.Item onclick={() => goto(resolve('/(app)/tokens'))}>
					<KeyRound /> Your tokens
				</DropdownMenu.Item>
				<DropdownMenu.Separator />
				<DropdownMenu.Item onclick={logout}><LogOut /> Log out</DropdownMenu.Item>
			</DropdownMenu.Content>
		</DropdownMenu.Root>
	</div>
</header>
