<script lang="ts">
	import { useQueryClient } from '@tanstack/svelte-query';
	import { toast } from 'svelte-sonner';
	import { Button } from '#lib/components/ui/button/index.js';
	import { api, unwrap, type ServiceFact } from '#lib/api/client.js';
	import { timeAgo } from '#lib/format.js';
	import { factSentence } from '#lib/catalog.js';

	// A guess of the catalog discovery, waiting for someone to confirm or reject it.
	let { fact }: { fact: ServiceFact } = $props();
	const qc = useQueryClient();
	let busy = $state(false);

	const why: Record<string, string> = {
		'go-main': 'The repository has a Go program under cmd/, and programs often are services.',
		'repo-name': 'Nothing in the repository names a service, so its name is the guess.',
		'env-url':
			'A manifest passes this service an address of the other one, which usually means it calls it.',
		'image-name': 'The image name matches this repository.',
		'found-in-repo': 'The service was found in this repository, but only from guesses so far.',
		codeowners: 'CODEOWNERS names the owners of this repository, and with it of this service.'
	};

	async function decide(confirm: boolean) {
		busy = true;
		try {
			await unwrap(
				api.POST('/api/service-facts/{id}/decide', {
					params: { path: { id: fact.id } },
					body: { confirm }
				})
			);
			toast.success(confirm ? 'Confirmed.' : 'Rejected; discovery won’t propose it again.');
			void qc.invalidateQueries({ queryKey: ['service-facts'] });
			void qc.invalidateQueries({ queryKey: ['services'] });
			void qc.invalidateQueries({ queryKey: ['approvals-summary'] });
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		} finally {
			busy = false;
		}
	}
</script>

<header class="sticky top-0 z-10 border-b bg-card/95 px-6 py-4 backdrop-blur">
	<div class="flex flex-wrap items-start justify-between gap-3">
		<p class="min-w-0 text-sm text-muted-foreground">
			Catalog guess for <span class="font-mono">{fact.service}</span>, {timeAgo(fact.createdAt)}
		</p>
		<div class="flex shrink-0 gap-2">
			<Button variant="outline" disabled={busy} onclick={() => decide(false)}>Reject</Button>
			<Button disabled={busy} onclick={() => decide(true)}>Confirm</Button>
		</div>
	</div>
</header>
<div class="flex flex-col gap-4 px-6 py-5 text-sm">
	<p class="text-lg leading-relaxed">{factSentence(fact)}</p>
	<p>{why[fact.rule] ?? `Found by the ${fact.rule} rule.`}</p>
	{#if fact.repo}
		<p class="font-mono text-xs text-muted-foreground">
			{fact.repo}{fact.path ? `:${fact.path}` : ''}{fact.commit
				? ` @ ${fact.commit.slice(0, 8)}`
				: ''}
		</p>
	{/if}
	<p class="text-muted-foreground">
		Confirmed, it counts in briefings and checks. Rejected, discovery won’t propose it again.
	</p>
</div>
