<script lang="ts">
	import { useQueryClient } from '@tanstack/svelte-query';
	import { toast } from 'svelte-sonner';
	import { Button } from '#lib/components/ui/button/index.js';
	import { api, unwrap, type ServiceFact } from '#lib/api/client.js';
	import DecisionBar from '#lib/components/DecisionBar.svelte';
	import Ago from '#lib/components/Ago.svelte';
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

<div class="flex flex-1 flex-col gap-5 px-(--pad,0px) pt-6 text-sm">
	<p class="text-[13px] leading-5 text-muted-foreground">
		<span class="font-medium text-foreground">A guess of the catalog</span> about
		<span class="font-mono">{fact.service}</span>, <Ago at={fact.createdAt} />
	</p>
	<p class="border-l-2 border-primary/40 pl-4 text-lg leading-8 font-medium">
		{factSentence(fact)}
	</p>
	<p class="leading-6">{why[fact.rule] ?? `Found by the ${fact.rule} rule.`}</p>
	{#if fact.repo}
		<p class="font-mono text-xs text-muted-foreground">
			{fact.repo}{fact.path ? `:${fact.path}` : ''}{fact.commit
				? ` @ ${fact.commit.slice(0, 8)}`
				: ''}
		</p>
	{/if}

	<DecisionBar>
		{#snippet note()}
			Confirmed, it counts in briefings and checks. Rejected, discovery won’t propose it again.
		{/snippet}
		<Button variant="outline" disabled={busy} onclick={() => decide(false)}>Reject</Button>
		<Button disabled={busy} onclick={() => decide(true)}>Confirm</Button>
	</DecisionBar>
</div>
