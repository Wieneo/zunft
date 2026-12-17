<script lang="ts">
	import { createQuery, useQueryClient } from '@tanstack/svelte-query';
	import { toast } from 'svelte-sonner';
	import * as Card from '#lib/components/ui/card/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { api, unwrap } from '#lib/api/client.js';
	import { githubAppQuery } from '#lib/queries.js';
	import { timeAgo } from '#lib/format.js';
	import { cn } from '#lib/utils.js';

	// The GitHub App (D33, D128): what Settings shows about it. Where the App is installed on a
	// GitHub organisation's repositories, Zunft lists them through the App and the organisation's
	// source needs no token; the outbox still opens pull requests and posts reviews with it.
	const qc = useQueryClient();
	const app = createQuery(() => githubAppQuery());
	let busy = $state(false);

	async function listNow() {
		busy = true;
		try {
			await unwrap(api.POST('/api/sources/app/sync'));
			toast.success('Listing the App’s installations.');
			setTimeout(() => void qc.invalidateQueries({ queryKey: ['github-app'] }), 3000);
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		} finally {
			busy = false;
		}
	}

	const server = (u: string) => {
		try {
			return new URL(u).host;
		} catch {
			return u;
		}
	};
	// The Sources guide, for setting the App up (like the capacity page's settings' reference).
	const sourcesDocs = 'https://zunft-org.github.io/zunft/guides/sources/';
</script>

<Card.Root>
	<Card.Header class="flex flex-row flex-wrap items-start justify-between gap-3">
		<div class="flex min-w-0 flex-col gap-1.5">
			<Card.Title>GitHub App</Card.Title>
			<Card.Description>
				Zunft's credentials for pull requests, reviews, CI — and, where the App is installed on an
				organisation, it lists that organisation's repositories, so its source needs no token.
			</Card.Description>
		</div>
		{#if app.data?.configured}
			<Button size="sm" variant="outline" onclick={listNow} disabled={busy}>List now</Button>
		{/if}
	</Card.Header>
	{#if app.isPending}
		<Card.Content>
			<span class="text-sm text-muted-foreground">Loading…</span>
		</Card.Content>
	{:else if !app.data?.configured}
		<Card.Content>
			<p class="text-sm text-muted-foreground">
				No GitHub App yet. With one, Zunft opens pull requests and posts reviews, and lists a GitHub
				organisation's repositories through the App instead of a token. Set the App's ID and key
				(see <a href={sourcesDocs} class="underline" target="_blank" rel="noreferrer">Sources</a>)
				to switch it on.
			</p>
		</Card.Content>
	{:else}
		<Card.Content>
			<div class="flex flex-col gap-2">
				<span class={cn('text-xs', app.data.error ? 'text-destructive' : 'text-muted-foreground')}>
					{#if app.data.error}
						Listing failed: {app.data.error}
					{:else if app.data.syncedAt}
						{app.data.server ? `${server(app.data.server)} · ` : ''}listed {timeAgo(
							app.data.syncedAt
						)}
					{:else}
						Listing…
					{/if}
				</span>
				{#if app.data.installations.length}
					<ul class="flex flex-col divide-y rounded-lg border">
						{#each app.data.installations as i (i.org)}
							<li class="flex flex-wrap items-center justify-between gap-x-4 gap-y-1 px-3 py-2">
								<div class="flex min-w-0 flex-col gap-0.5">
									<span class="font-mono font-medium">
										{#if i.htmlURL}
											<a
												href={i.htmlURL}
												class="underline"
												target="_blank"
												rel="external noopener noreferrer"
											>
												{i.org}
											</a>
										{:else}
											{i.org}
										{/if}
									</span>
									<span class="text-xs text-muted-foreground">
										{i.kind === 'Organization' ? 'organisation' : 'person'} · {i.selection === 'all'
											? 'all'
											: 'selected'} repositories
									</span>
								</div>
								<span class="text-sm">
									{#if i.error}
										<span class="text-destructive" title={i.error}>Listing failed</span>
									{:else}
										{i.repos} {i.repos === 1 ? 'repository' : 'repositories'}
									{/if}
								</span>
							</li>
						{/each}
					</ul>
				{:else}
					<p class="text-sm text-muted-foreground">
						The App isn't installed anywhere yet. Install it on an organisation — with
						<i>all repositories</i> so new ones are discovered — and Zunft will list them here.
					</p>
				{/if}
			</div>
		</Card.Content>
	{/if}
</Card.Root>
