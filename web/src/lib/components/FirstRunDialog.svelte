<script lang="ts">
	import { createQuery } from '@tanstack/svelte-query';
	import { resolve } from '$app/paths';
	import type { ResolvedPathname } from '$app/types';
	import * as Dialog from '#lib/components/ui/dialog/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import GitBranch from '@lucide/svelte/icons/git-branch';
	import { reposQuery, sourcesQuery, githubAppQuery } from '#lib/queries.js';

	// The first run: no git server and no repository yet, so no case can start and nothing can
	// move on Work. A dialog over the pages shows where to begin instead of leaving the empty
	// pipeline unexplained. It greets once per session, and never at all once something exists;
	// dismissing it silences it for the rest of the session.
	const sources = createQuery(() => sourcesQuery());
	const repos = createQuery(() => reposQuery());
	const app = createQuery(() => githubAppQuery());
	const coldStart = $derived(
		!!sources.data && !!repos.data && sources.data.length === 0 && repos.data.length === 0
	);
	let dismissed = $state(false);
	// The GitHub App, when it's configured: item 1 says what it means for GitHub sources.
	const hasApp = $derived(!!app.data?.configured);

	// The two ways to begin, both on Settings: a git server that is listed and kept in step, or a
	// single repository by hand. `add=1` opens the server dialog; `#add-repo` scrolls to the form.
	const addServerHref = `${resolve('/(app)/settings/sources')}?add=1` as ResolvedPathname;
	const addRepoHref = `${resolve('/(app)/settings/sources')}#add-repo` as ResolvedPathname;
</script>

<Dialog.Root open={coldStart && !dismissed} onOpenChange={(o) => (dismissed = !o)}>
	<Dialog.Content class="py-5">
		<Dialog.Header class="flex-row items-start gap-3">
			<span
				class="grid size-11 shrink-0 place-items-center rounded-full bg-secondary text-secondary-foreground"
			>
				<GitBranch class="size-5" />
			</span>
			<div class="flex flex-col gap-1">
				<Dialog.Title class="font-display text-xl leading-8 font-bold tracking-tight">
					Welcome to Zunft
				</Dialog.Title>
				<Dialog.Description>
					Agents read each repository, summarise it and build cases from its code. Connect a git
					server or add a repository by hand to begin.
				</Dialog.Description>
			</div>
		</Dialog.Header>
		<div class="flex flex-col gap-2">
			<Button href={addServerHref} class="w-full" onclick={() => (dismissed = true)}>
				Add a git server
			</Button>
			<Button
				href={addRepoHref}
				variant="outline"
				class="w-full"
				onclick={() => (dismissed = true)}
			>
				Add a repository by hand
			</Button>
		</div>
		<ul class="flex flex-col gap-1.5 text-[13px] leading-[18px] text-muted-foreground">
			<li>
				<b class="font-semibold text-foreground">1&thinsp;·</b> The repositories of a GitHub
				organisation or a GitLab group are listed once and kept in step{#if hasApp}
					— for GitHub, through your GitHub App{/if}.
			</li>
			<li>
				<b class="font-semibold text-foreground">2&thinsp;·</b> The Indexer reads each one, so the Map
				and Knowledge fill in.
			</li>
			<li>
				<b class="font-semibold text-foreground">3&thinsp;·</b> Cases can be opened on the code, and the
				pipeline starts to move.
			</li>
		</ul>
	</Dialog.Content>
</Dialog.Root>
