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
	import { openNewTask } from '#lib/new-task.svelte.js';
	import { cn } from '#lib/utils.js';

	let { me }: { me: User } = $props();

	const qc = useQueryClient();
	const count = navCounts();

	// Work holds every case and what waits for people in it; Knowledge what agents know, with the
	// memories and catalog guesses to review; the Guild the agents themselves (D101).
	const items = $derived([
		{ label: 'Work', href: resolve('/(app)/work'), count: count.decisions },
		{ label: 'Knowledge', href: resolve('/(app)/knowledge'), count: count.review },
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
	<div class="flex flex-wrap items-center gap-x-7 gap-y-2 px-[max(2.5vw,16px)] py-3">
		<a href={resolve('/(app)/work')} class="flex items-center gap-2.5">
			<Logo class="size-8" />
			<span class="font-display text-[1.35rem] font-bold tracking-tight">Zunft</span>
		</a>
		<nav
			aria-label="Main"
			class="flex gap-1 max-lg:order-last max-lg:-mx-1 max-lg:basis-full max-lg:overflow-x-auto"
		>
			{#each items as item (item.label)}
				<a
					href={item.href}
					aria-current={isActive(item.href) ? 'page' : undefined}
					class={cn(
						'flex shrink-0 items-center gap-2 rounded-full px-3.5 py-2 text-[15px] transition-colors',
						isActive(item.href)
							? 'bg-secondary font-semibold text-primary'
							: 'text-foreground/80 hover:bg-muted hover:text-foreground'
					)}
				>
					{item.label}
					{#if item.count}
						<span
							class={cn(
								'rounded-full px-1.5 text-xs font-semibold tabular-nums',
								item.label === 'Work'
									? 'bg-attention text-attention-foreground'
									: 'bg-muted text-muted-foreground'
							)}
						>
							{item.count}
							<span class="sr-only">
								{item.label === 'Work' ? 'decisions waiting' : 'to review'}
							</span>
						</span>
					{/if}
				</a>
			{/each}
		</nav>
		<div class="flex-1"></div>
		<Button onclick={() => openNewTask()} class="h-10 rounded-xl px-4 max-sm:px-3">
			<Plus strokeWidth={2.4} /> <span class="max-sm:sr-only">New case</span>
		</Button>
		<!-- The team's settings: they apply to everyone, so they aren't under the avatar. -->
		<a
			href={resolve('/(app)/settings/sources')}
			aria-current={isActive(resolve('/(app)/settings')) ? 'page' : undefined}
			class={cn(
				'flex h-10 items-center gap-2 rounded-xl px-3 text-[15px] transition-colors',
				isActive(resolve('/(app)/settings'))
					? 'bg-secondary font-semibold text-primary'
					: 'text-foreground/80 hover:bg-muted hover:text-foreground'
			)}
		>
			<Settings class="size-[1.15rem]" /> <span class="max-md:sr-only">Settings</span>
		</a>
		<DropdownMenu.Root>
			<DropdownMenu.Trigger
				aria-label="Your account"
				class={cn(
					'grid size-10 place-items-center rounded-full bg-foreground text-sm font-semibold text-background',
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
