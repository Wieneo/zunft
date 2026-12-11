<script lang="ts">
	import { page } from '$app/state';
	import Logo from '#lib/components/Logo.svelte';
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import { Button } from '#lib/components/ui/button/index.js';
	import { agents } from '#lib/agents.js';

	const error = $derived(page.url.searchParams.get('error'));
</script>

<svelte:head><title>Log in · Zunft</title></svelte:head>

<div class="grid min-h-svh place-items-center bg-muted p-4">
	<div
		class="flex w-full max-w-md flex-col items-center gap-6 rounded-3xl border bg-card px-8 py-10 text-center shadow-[0_24px_60px_rgba(22,19,58,0.08)]"
	>
		<Logo class="size-16" />
		<div class="flex flex-col gap-1.5">
			<h1 class="text-[2.5rem] leading-none font-bold">Zunft</h1>
			<p class="text-muted-foreground">The team's AI hub. Log in with your company account.</p>
		</div>
		<div class="flex gap-2" aria-hidden="true">
			{#each agents as a (a.role)}<AgentBadge role={a.role} />{/each}
		</div>
		{#if error}
			<p
				role="alert"
				class="w-full rounded-lg bg-attention-soft px-3 py-2 text-sm text-destructive"
			>
				{error}
			</p>
		{/if}
		<Button
			href="/auth/oidc/login"
			data-sveltekit-reload
			size="lg"
			class="h-12 w-full rounded-xl text-base"
		>
			Log in with single sign-on
		</Button>
	</div>
</div>
